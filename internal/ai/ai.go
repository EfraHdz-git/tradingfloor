// Package ai is the model gateway: one way to ask any provider (Vertex
// Gemini, Anthropic, OpenAI) for JSON that matches a schema, with the
// reasoning effort chosen per task, and with tokens, cost and latency
// measured the same way for every call so teams can be compared.
//
// Schemas are plain JSON Schema in strict form (every property required,
// additionalProperties false); all three providers accept that form.
package ai

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"
)

// Efforts, from cheapest to deepest. Each provider maps them to its own knob.
const (
	EffortLow    = "low"
	EffortMedium = "medium"
	EffortHigh   = "high"
)

// Route says which model answers a task and how hard it thinks.
type Route struct {
	Provider string `json:"provider"` // google, anthropic, openai
	Model    string `json:"model"`
	Effort   string `json:"effort"`
}

func (r Route) String() string { return r.Provider + "/" + r.Model + "@" + r.Effort }

// Request is one structured call.
type Request struct {
	System    string
	Prompt    string
	Schema    map[string]any
	MaxTokens int           // output cap, thinking included; 0 = 8192
	Timeout   time.Duration // 0 = 120 s
	Agent     string        // who is calling (team:role), for the record
	Trace     string        // correlation id (round id)
}

// Usage counts tokens; Out includes reasoning tokens (billed as output).
type Usage struct {
	In, CachedIn, Out int
	Reasoning         int // part of Out spent on reasoning, when the provider reports it
}

// Result is a provider's answer plus what it cost.
type Result struct {
	JSON    json.RawMessage
	Usage   Usage
	CostUSD float64
	Latency time.Duration // model inference only
	Route   Route
	// Security screening of this call.
	ArmorInMs, ArmorOutMs int64
	ArmorCostUSD          float64
	Security              string // PASS, MATCH, ERROR, or empty when not screened
}

// Provider is one model vendor.
type Provider interface {
	Name() string
	Generate(ctx context.Context, model, effort string, req Request) (json.RawMessage, Usage, error)
}

// Price is USD per million tokens.
type Price struct{ In, CachedIn, Out float64 }

// Prices are standard list prices (short context), checked 2026-12-21.
var Prices = map[string]Price{
	"gemini-3.5-flash":  {In: 1.50, CachedIn: 0.15, Out: 9.00},
	"claude-opus-5-5":   {In: 4.00, CachedIn: 0.20, Out: 20.00},
	"claude-sonnet-5-5": {In: 2.00, CachedIn: 0.10, Out: 10.00},
	"claude-haiku-5-5":  {In: 0.10, CachedIn: 0.01, Out: 0.50},
	"gpt-6.3-astra":     {In: 8.00, CachedIn: 0.40, Out: 40.00},
	"gpt-6.2-sol":       {In: 2.00, CachedIn: 0.10, Out: 10.00},
	"gpt-6-luna":        {In: 0.10, CachedIn: 0.01, Out: 0.50},
}

// Cost prices a call. Unknown models cost 0 and are reported by Known.
func Cost(model string, u Usage) float64 {
	p := Prices[model]
	fresh := u.In - u.CachedIn
	if fresh < 0 {
		fresh = 0
	}
	return (float64(fresh)*p.In + float64(u.CachedIn)*p.CachedIn + float64(u.Out)*p.Out) / 1e6
}

// ErrBudget means the provider's monthly budget is spent.
var ErrBudget = errors.New("ai: monthly budget for this provider is spent")

// ErrNoProvider means the provider is not configured (no key).
var ErrNoProvider = errors.New("ai: provider not configured")

// SpendFunc returns what a provider has spent since a time (from the store).
type SpendFunc func(ctx context.Context, provider string, since time.Time) (float64, error)

// Gateway routes calls and guards the per-provider monthly budget.
type Gateway struct {
	mu        sync.RWMutex
	providers map[string]Provider
	Budgets   map[string]float64 // USD per calendar month; 0 or missing = no cap
	Spend     SpendFunc
	Now       func() time.Time
	// Guard screens inputs and outputs (Model Armor); GuardMode is block
	// (default) or inspect (record only).
	Guard      Screen
	GuardMode  string
	OnSecurity func(ctx context.Context, ev SecurityEvent)
}

func NewGateway(ps ...Provider) *Gateway {
	g := &Gateway{providers: map[string]Provider{}, Budgets: map[string]float64{}, Now: time.Now}
	for _, p := range ps {
		if p != nil {
			g.providers[p.Name()] = p
		}
	}
	return g
}

// SetBudget sets a provider's monthly cap (0 = none).
func (g *Gateway) SetBudget(provider string, usd float64) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.Budgets[provider] = usd
}

// Has reports whether a provider is configured.
func (g *Gateway) Has(name string) bool {
	g.mu.RLock()
	defer g.mu.RUnlock()
	_, ok := g.providers[name]
	return ok
}

// MonthStart is the first instant of the UTC month containing t.
func MonthStart(t time.Time) time.Time {
	t = t.UTC()
	return time.Date(t.Year(), t.Month(), 1, 0, 0, 0, 0, time.UTC)
}

// Call runs one request on a route. The returned Result carries usage and
// latency even when the call fails after reaching the provider.
func (g *Gateway) Call(ctx context.Context, r Route, req Request) (*Result, error) {
	g.mu.RLock()
	p, ok := g.providers[r.Provider]
	g.mu.RUnlock()
	res := &Result{Route: r}
	if !ok {
		return res, fmt.Errorf("%w: %s", ErrNoProvider, r.Provider)
	}
	if _, known := Prices[r.Model]; !known {
		return res, fmt.Errorf("ai: no price for model %q; add it to ai.Prices first", r.Model)
	}
	g.mu.RLock()
	b := g.Budgets[r.Provider]
	g.mu.RUnlock()
	if b > 0 && g.Spend != nil {
		spent, err := g.Spend(ctx, r.Provider, MonthStart(g.Now()))
		if err != nil {
			return res, fmt.Errorf("ai: budget check: %w", err)
		}
		if spent >= b {
			return res, fmt.Errorf("%w (%s: $%.2f of $%.2f)", ErrBudget, r.Provider, spent, b)
		}
	}
	if req.MaxTokens == 0 {
		req.MaxTokens = 8192
	}
	if req.Timeout == 0 {
		req.Timeout = 120 * time.Second
	}
	cctx, cancel := context.WithTimeout(ctx, req.Timeout)
	defer cancel()
	// The untrusted part of the input is the prompt (snapshot, news, notes);
	// system instructions are ours.
	t0 := time.Now()
	if err := g.screenInto(cctx, res, r, req, "input", req.Prompt); err != nil {
		res.ArmorInMs = time.Since(t0).Milliseconds()
		return res, err
	}
	res.ArmorInMs = time.Since(t0).Milliseconds()
	start := time.Now()
	raw, u, err := p.Generate(cctx, r.Model, r.Effort, req)
	res.Latency = time.Since(start)
	res.Usage = u
	res.CostUSD = Cost(r.Model, u)
	if err != nil {
		return res, err
	}
	if !json.Valid(raw) {
		return res, fmt.Errorf("ai: %s answered with invalid JSON", r)
	}
	t1 := time.Now()
	err = g.screenInto(cctx, res, r, req, "output", string(raw))
	res.ArmorOutMs = time.Since(t1).Milliseconds()
	if err != nil {
		return res, err
	}
	res.JSON = raw
	return res, nil
}

// screenInto screens and folds the verdict and its cost into the result.
func (g *Gateway) screenInto(ctx context.Context, res *Result, r Route, req Request, direction, text string) error {
	if g.Guard == nil {
		return nil
	}
	verdict, err := g.screen(ctx, r, req, direction, text)
	res.ArmorCostUSD += float64(len(text)) / 4 * ArmorPricePerMTok / 1e6
	rank := map[string]int{"": 0, "PASS": 1, "MATCH": 2, "ERROR": 3}
	if rank[verdict] > rank[res.Security] {
		res.Security = verdict
	}
	return err
}
