package shadow

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sync"
	"time"
)

// Prices of Gemini 3.5 Flash on Vertex AI (USD per million tokens; thinking
// tokens are billed as output). Used only to report and cap the test's cost.
const (
	PriceInPerM  = 1.50
	PriceOutPerM = 9.00
)

// Decider returns the model's decision for one market's context.
type Decider interface {
	Decide(ctx context.Context, system, prompt string) (*Decision, Usage, error)
}

type Usage struct{ In, Out int }

// CostUSD is what a call cost.
func (u Usage) CostUSD() float64 {
	return float64(u.In)*PriceInPerM/1e6 + float64(u.Out)*PriceOutPerM/1e6
}

// Decision is the model's answer (JSON schema below).
type Decision struct {
	Action         string  `json:"action"` // BUY, SELL or NONE
	Stop           float64 `json:"stop"`
	Target         float64 `json:"target"`
	MaxHoldMinutes int     `json:"max_hold_minutes"`
	Confidence     float64 `json:"confidence"`
	Reasoning      string  `json:"reasoning"`
}

var responseSchema = map[string]any{
	"type": "OBJECT",
	"properties": map[string]any{
		"action":           map[string]any{"type": "STRING", "enum": []string{"BUY", "SELL", "NONE"}},
		"stop":             map[string]any{"type": "NUMBER", "description": "stop-loss price (0 when NONE)"},
		"target":           map[string]any{"type": "NUMBER", "description": "take-profit price (0 when NONE)"},
		"max_hold_minutes": map[string]any{"type": "INTEGER", "description": "15 to 240"},
		"confidence":       map[string]any{"type": "NUMBER", "description": "0 to 1"},
		"reasoning":        map[string]any{"type": "STRING", "description": "why, in at most 600 characters"},
	},
	"required": []string{"action", "stop", "target", "max_hold_minutes", "confidence", "reasoning"},
}

// Gemini calls Gemini on Vertex AI with the Cloud Run service account.
type Gemini struct {
	Project, Model string
	http           *http.Client
	mu             sync.Mutex
	token          string
	exp            time.Time
	tokenFn        func(ctx context.Context) (string, time.Duration, error)
	endpoint       string
}

func NewGemini(project, model string) *Gemini {
	g := &Gemini{Project: project, Model: model, http: &http.Client{Timeout: 90 * time.Second}}
	g.endpoint = fmt.Sprintf("https://aiplatform.googleapis.com/v1/projects/%s/locations/global/publishers/google/models/%s:generateContent",
		project, model)
	g.tokenFn = g.metadataToken
	return g
}

func (g *Gemini) metadataToken(ctx context.Context) (string, time.Duration, error) {
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet,
		"http://metadata.google.internal/computeMetadata/v1/instance/service-accounts/default/token", nil)
	req.Header.Set("Metadata-Flavor", "Google")
	resp, err := g.http.Do(req)
	if err != nil {
		return "", 0, err
	}
	defer resp.Body.Close()
	var t struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int    `json:"expires_in"`
	}
	if resp.StatusCode != http.StatusOK || json.NewDecoder(resp.Body).Decode(&t) != nil || t.AccessToken == "" {
		return "", 0, fmt.Errorf("metadata token: HTTP %d", resp.StatusCode)
	}
	return t.AccessToken, time.Duration(t.ExpiresIn) * time.Second, nil
}

func (g *Gemini) bearer(ctx context.Context) (string, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.token != "" && time.Now().Before(g.exp) {
		return g.token, nil
	}
	tok, ttl, err := g.tokenFn(ctx)
	if err != nil {
		return "", err
	}
	g.token, g.exp = tok, time.Now().Add(ttl-time.Minute)
	return tok, nil
}

// GenerateJSON asks for JSON matching schema and returns the raw answer.
func (g *Gemini) GenerateJSON(ctx context.Context, system, prompt string, schema map[string]any) (json.RawMessage, Usage, error) {
	tok, err := g.bearer(ctx)
	if err != nil {
		return nil, Usage{}, err
	}
	body, _ := json.Marshal(map[string]any{
		"systemInstruction": map[string]any{"parts": []map[string]string{{"text": system}}},
		"contents":          []map[string]any{{"role": "user", "parts": []map[string]string{{"text": prompt}}}},
		"generationConfig": map[string]any{"responseMimeType": "application/json", "responseSchema": schema,
			"maxOutputTokens": 8192},
	})
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, g.endpoint, bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("Content-Type", "application/json")
	resp, err := g.http.Do(req)
	if err != nil {
		return nil, Usage{}, err
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if resp.StatusCode != http.StatusOK {
		msg := string(data)
		if len(msg) > 300 {
			msg = msg[:300]
		}
		return nil, Usage{}, fmt.Errorf("gemini: HTTP %d: %s", resp.StatusCode, msg)
	}
	var r struct {
		Candidates []struct {
			Content struct {
				Parts []struct {
					Text    string `json:"text"`
					Thought bool   `json:"thought"`
				} `json:"parts"`
			} `json:"content"`
		} `json:"candidates"`
		UsageMetadata struct {
			Prompt   int `json:"promptTokenCount"`
			Output   int `json:"candidatesTokenCount"`
			Thoughts int `json:"thoughtsTokenCount"`
		} `json:"usageMetadata"`
	}
	if err := json.Unmarshal(data, &r); err != nil {
		return nil, Usage{}, err
	}
	u := Usage{In: r.UsageMetadata.Prompt, Out: r.UsageMetadata.Output + r.UsageMetadata.Thoughts}
	if len(r.Candidates) == 0 {
		return nil, u, fmt.Errorf("gemini: no answer")
	}
	var text string
	for _, p := range r.Candidates[0].Content.Parts {
		if !p.Thought {
			text += p.Text
		}
	}
	return json.RawMessage(text), u, nil
}

func (g *Gemini) Decide(ctx context.Context, system, prompt string) (*Decision, Usage, error) {
	raw, u, err := g.GenerateJSON(ctx, system, prompt, responseSchema)
	if err != nil {
		return nil, u, err
	}
	var d Decision
	if err := json.Unmarshal(raw, &d); err != nil {
		return nil, u, fmt.Errorf("gemini: answer is not the expected JSON: %w", err)
	}
	return &d, u, nil
}
