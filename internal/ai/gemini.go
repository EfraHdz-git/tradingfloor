package ai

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

// Gemini calls Gemini on Vertex AI with the Cloud Run service account
// (global endpoint; billed to the project, so it uses the Google credit).
type Gemini struct {
	Project  string
	Endpoint string // base URL, overridable in tests
	HTTP     *http.Client
	TokenFn  func(ctx context.Context) (string, time.Duration, error)

	mu    sync.Mutex
	token string
	exp   time.Time
}

func NewGemini(project string) *Gemini {
	g := &Gemini{Project: project, Endpoint: "https://aiplatform.googleapis.com", HTTP: &http.Client{}}
	g.TokenFn = g.metadataToken
	return g
}

func (g *Gemini) Name() string { return "google" }

func (g *Gemini) metadataToken(ctx context.Context) (string, time.Duration, error) {
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet,
		"http://metadata.google.internal/computeMetadata/v1/instance/service-accounts/default/token", nil)
	req.Header.Set("Metadata-Flavor", "Google")
	resp, err := g.HTTP.Do(req)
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
	tok, ttl, err := g.TokenFn(ctx)
	if err != nil {
		return "", err
	}
	g.token, g.exp = tok, time.Now().Add(ttl-time.Minute)
	return tok, nil
}

func (g *Gemini) Generate(ctx context.Context, model, effort string, req Request) (json.RawMessage, Usage, error) {
	tok, err := g.bearer(ctx)
	if err != nil {
		return nil, Usage{}, err
	}
	gen := map[string]any{
		"responseMimeType":   "application/json",
		"responseJsonSchema": req.Schema,
		"maxOutputTokens":    req.MaxTokens,
	}
	if effort != "" {
		gen["thinkingConfig"] = map[string]any{"thinkingLevel": effort}
	}
	body, _ := json.Marshal(map[string]any{
		"systemInstruction": map[string]any{"parts": []map[string]string{{"text": req.System}}},
		"contents":          []map[string]any{{"role": "user", "parts": []map[string]string{{"text": req.Prompt}}}},
		"generationConfig":  gen,
	})
	url := fmt.Sprintf("%s/v1/projects/%s/locations/global/publishers/google/models/%s:generateContent",
		g.Endpoint, g.Project, model)
	hreq, _ := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	hreq.Header.Set("Authorization", "Bearer "+tok)
	hreq.Header.Set("Content-Type", "application/json")
	resp, err := g.HTTP.Do(hreq)
	if err != nil {
		return nil, Usage{}, err
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if resp.StatusCode != http.StatusOK {
		return nil, Usage{}, fmt.Errorf("gemini: HTTP %d: %s", resp.StatusCode, clip(string(data), 300))
	}
	var r struct {
		Candidates []struct {
			FinishReason string `json:"finishReason"`
			Content      struct {
				Parts []struct {
					Text    string `json:"text"`
					Thought bool   `json:"thought"`
				} `json:"parts"`
			} `json:"content"`
		} `json:"candidates"`
		UsageMetadata struct {
			Prompt   int `json:"promptTokenCount"`
			Cached   int `json:"cachedContentTokenCount"`
			Output   int `json:"candidatesTokenCount"`
			Thoughts int `json:"thoughtsTokenCount"`
		} `json:"usageMetadata"`
	}
	if err := json.Unmarshal(data, &r); err != nil {
		return nil, Usage{}, err
	}
	m := r.UsageMetadata
	u := Usage{In: m.Prompt, CachedIn: m.Cached, Out: m.Output + m.Thoughts, Reasoning: m.Thoughts}
	if len(r.Candidates) == 0 {
		return nil, u, fmt.Errorf("gemini: no answer")
	}
	c := r.Candidates[0]
	if c.FinishReason != "" && c.FinishReason != "STOP" {
		return nil, u, fmt.Errorf("gemini: stopped early (%s)", c.FinishReason)
	}
	var text string
	for _, p := range c.Content.Parts {
		if !p.Thought {
			text += p.Text
		}
	}
	return json.RawMessage(text), u, nil
}

func clip(s string, n int) string {
	if len(s) > n {
		return s[:n]
	}
	return s
}
