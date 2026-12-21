package ai

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/EfraHdz-git/tradingbud/internal/tracing"
	"io"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"
)

// Security screening of every model call (spec §11): the untrusted part of
// the input (market snapshot, news, user notes) is screened before it is
// sent, and the model's output after, for every provider. In block mode a
// match, or screening being unavailable, stops the call; existing broker
// protection is unaffected.

// ErrSecurity means Model Armor flagged the call or could not screen it.
var ErrSecurity = errors.New("ai: blocked by security screening")

// Screen is a content screen (Model Armor).
type Screen interface {
	Prompt(ctx context.Context, text string) (ScreenResult, error)
	Response(ctx context.Context, text string) (ScreenResult, error)
	Version() string
}

type ScreenResult struct {
	Match   bool
	Filters []string // filters that matched
}

// SecurityEvent is one screening verdict, for the record.
type SecurityEvent struct {
	Agent, Trace string
	Route        Route
	Direction    string // input or output
	Verdict      string // PASS, MATCH or ERROR
	Filters      []string
	Template     string
	Mode         string // block or inspect
	Blocked      bool
	LatencyMs    int64
	Chars        int
	EstCostUSD   float64
	Error        string
	At           time.Time
}

// Model Armor list price after the free tier: US$0.10 per million tokens
// (estimated at 4 characters per token). The first 2M tokens a month are free.
const ArmorPricePerMTok = 0.10

// Armor calls Google Cloud Model Armor with the Cloud Run service account.
type Armor struct {
	Template string // projects/P/locations/L/templates/T
	Endpoint string
	HTTP     *http.Client
	TokenFn  func(ctx context.Context) (string, time.Duration, error)

	mu    sync.Mutex
	token string
	exp   time.Time
}

func NewArmor(template string) *Armor {
	a := &Armor{Template: template, HTTP: &http.Client{Timeout: 20 * time.Second}}
	if parts := strings.Split(template, "/"); len(parts) == 6 {
		a.Endpoint = "https://modelarmor." + parts[3] + ".rep.googleapis.com/v1/" + template
	}
	g := &Gemini{HTTP: a.HTTP}
	a.TokenFn = g.metadataToken
	return a
}

func (a *Armor) Version() string {
	if i := strings.LastIndex(a.Template, "/"); i >= 0 {
		return a.Template[i+1:]
	}
	return a.Template
}

func (a *Armor) bearer(ctx context.Context) (string, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.token != "" && time.Now().Before(a.exp) {
		return a.token, nil
	}
	tok, ttl, err := a.TokenFn(ctx)
	if err != nil {
		return "", err
	}
	a.token, a.exp = tok, time.Now().Add(ttl-time.Minute)
	return tok, nil
}

func (a *Armor) Prompt(ctx context.Context, text string) (ScreenResult, error) {
	return a.sanitize(ctx, ":sanitizeUserPrompt", map[string]any{"userPromptData": map[string]string{"text": text}})
}

func (a *Armor) Response(ctx context.Context, text string) (ScreenResult, error) {
	return a.sanitize(ctx, ":sanitizeModelResponse", map[string]any{"modelResponseData": map[string]string{"text": text}})
}

func (a *Armor) sanitize(ctx context.Context, method string, body any) (ScreenResult, error) {
	var res ScreenResult
	if a.Endpoint == "" {
		return res, errors.New("model armor template is not configured")
	}
	tok, err := a.bearer(ctx)
	if err != nil {
		return res, err
	}
	b, _ := json.Marshal(body)
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, a.Endpoint+method, bytes.NewReader(b))
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("Content-Type", "application/json")
	resp, err := a.HTTP.Do(req)
	if err != nil {
		return res, err
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode != http.StatusOK {
		return res, fmt.Errorf("model armor: HTTP %d: %s", resp.StatusCode, clip(string(data), 200))
	}
	var r struct {
		SanitizationResult struct {
			FilterMatchState string                     `json:"filterMatchState"`
			FilterResults    map[string]json.RawMessage `json:"filterResults"`
		} `json:"sanitizationResult"`
	}
	if err := json.Unmarshal(data, &r); err != nil {
		return res, err
	}
	switch r.SanitizationResult.FilterMatchState {
	case "NO_MATCH_FOUND":
		return res, nil
	case "MATCH_FOUND":
		res.Match = true
		for name, raw := range r.SanitizationResult.FilterResults {
			if strings.Contains(string(raw), `"MATCH_FOUND"`) {
				res.Filters = append(res.Filters, name)
			}
		}
		sort.Strings(res.Filters)
		return res, nil
	}
	return res, fmt.Errorf("model armor: unexpected result %q", r.SanitizationResult.FilterMatchState)
}

// screen runs one screening and reports it; it returns ErrSecurity when the
// call must stop (block mode only).
func (g *Gateway) screen(ctx context.Context, r Route, req Request, direction, text string) (string, error) {
	if g.Guard == nil || text == "" {
		return "", nil
	}
	ev := SecurityEvent{Agent: req.Agent, Trace: req.Trace, Route: r, Direction: direction, Template: g.Guard.Version(),
		Mode: g.GuardMode, Chars: len(text), EstCostUSD: float64(len(text)) / 4 * ArmorPricePerMTok / 1e6, At: time.Now().UTC()}
	t0 := time.Now()
	ctx, span := tracing.Start(ctx, "armor.screen", tracing.S("direction", direction), tracing.S("template", ev.Template))
	var res ScreenResult
	var err error
	defer func() { span.SetAttributes(tracing.S("verdict", ev.Verdict)); tracing.End(span, nil) }()
	if direction == "input" {
		res, err = g.Guard.Prompt(ctx, text)
	} else {
		res, err = g.Guard.Response(ctx, text)
	}
	ev.LatencyMs = time.Since(t0).Milliseconds()
	switch {
	case err != nil:
		ev.Verdict, ev.Error = "ERROR", clip(err.Error(), 300)
	case res.Match:
		ev.Verdict, ev.Filters = "MATCH", res.Filters
	default:
		ev.Verdict = "PASS"
	}
	ev.Blocked = ev.Verdict != "PASS" && g.GuardMode != "inspect"
	if g.OnSecurity != nil {
		g.OnSecurity(ctx, ev)
	}
	if ev.Blocked {
		if err != nil {
			return ev.Verdict, fmt.Errorf("%w: screening unavailable (%s)", ErrSecurity, ev.Error)
		}
		return ev.Verdict, fmt.Errorf("%w: %s flagged %s", ErrSecurity, direction, strings.Join(res.Filters, ", "))
	}
	return ev.Verdict, nil
}
