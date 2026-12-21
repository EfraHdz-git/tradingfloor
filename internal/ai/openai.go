package ai

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
)

// OpenAI calls the OpenAI Responses API (POST /v1/responses) with a strict
// JSON-schema output. Azure OpenAI can be used by pointing BaseURL at the
// resource's /openai/v1 endpoint and setting AzureKey instead of the bearer.
type OpenAI struct {
	BaseURL  string // default https://api.openai.com/v1
	APIKey   string
	AzureKey bool // send the key as "api-key" (Azure) instead of Bearer
	HTTP     *http.Client
}

func NewOpenAI(apiKey string) *OpenAI {
	return &OpenAI{BaseURL: "https://api.openai.com/v1", APIKey: apiKey, HTTP: &http.Client{}}
}

func (o *OpenAI) Name() string { return "openai" }

func (o *OpenAI) Generate(ctx context.Context, model, effort string, req Request) (json.RawMessage, Usage, error) {
	body := map[string]any{
		"model":             model,
		"instructions":      req.System,
		"input":             req.Prompt,
		"max_output_tokens": req.MaxTokens,
		"store":             false,
		"text": map[string]any{"format": map[string]any{
			"type": "json_schema", "name": "answer", "schema": req.Schema, "strict": true,
		}},
	}
	if effort != "" {
		body["reasoning"] = map[string]any{"effort": effort}
	}
	b, _ := json.Marshal(body)
	hreq, _ := http.NewRequestWithContext(ctx, http.MethodPost, o.BaseURL+"/responses", bytes.NewReader(b))
	hreq.Header.Set("Content-Type", "application/json")
	if o.AzureKey {
		hreq.Header.Set("api-key", o.APIKey)
	} else {
		hreq.Header.Set("Authorization", "Bearer "+o.APIKey)
	}
	resp, err := o.HTTP.Do(hreq)
	if err != nil {
		return nil, Usage{}, err
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if resp.StatusCode != http.StatusOK {
		return nil, Usage{}, fmt.Errorf("openai: HTTP %d: %s", resp.StatusCode, clip(string(data), 300))
	}
	var r struct {
		Status            string `json:"status"`
		IncompleteDetails *struct {
			Reason string `json:"reason"`
		} `json:"incomplete_details"`
		Output []struct {
			Type    string `json:"type"`
			Content []struct {
				Type    string `json:"type"`
				Text    string `json:"text"`
				Refusal string `json:"refusal"`
			} `json:"content"`
		} `json:"output"`
		Usage struct {
			Input        int `json:"input_tokens"`
			Output       int `json:"output_tokens"`
			InputDetails struct {
				Cached int `json:"cached_tokens"`
			} `json:"input_tokens_details"`
			OutputDetails struct {
				Reasoning int `json:"reasoning_tokens"`
			} `json:"output_tokens_details"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(data, &r); err != nil {
		return nil, Usage{}, err
	}
	u := Usage{In: r.Usage.Input, CachedIn: r.Usage.InputDetails.Cached, Out: r.Usage.Output,
		Reasoning: r.Usage.OutputDetails.Reasoning}
	if r.Status != "" && r.Status != "completed" {
		reason := r.Status
		if r.IncompleteDetails != nil {
			reason += ": " + r.IncompleteDetails.Reason
		}
		return nil, u, fmt.Errorf("openai: %s", reason)
	}
	var text string
	for _, item := range r.Output {
		if item.Type != "message" {
			continue
		}
		for _, c := range item.Content {
			switch c.Type {
			case "output_text":
				text += c.Text
			case "refusal":
				return nil, u, fmt.Errorf("openai declined: %s", clip(c.Refusal, 200))
			}
		}
	}
	return json.RawMessage(text), u, nil
}
