package ai

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
)

// VertexEval calls Vertex AI's managed Gen AI Evaluation Service
// (evaluateInstances, global location) with a custom pointwise metric. Its
// judge model is Google's, run by the service; it is billed to the project.
type VertexEval struct{ g *Gemini }

// NewVertexEval uses the Gemini provider's project and credentials.
func NewVertexEval(g *Gemini) *VertexEval { return &VertexEval{g: g} }

// Pointwise scores one instance against a metric prompt template whose
// {placeholders} name the instance's fields.
func (v *VertexEval) Pointwise(ctx context.Context, template string, instance map[string]string) (float64, string, error) {
	tok, err := v.g.bearer(ctx)
	if err != nil {
		return 0, "", err
	}
	inst, _ := json.Marshal(instance)
	body, _ := json.Marshal(map[string]any{"pointwiseMetricInput": map[string]any{
		"metricSpec": map[string]any{"metricPromptTemplate": template},
		"instance":   map[string]any{"jsonInstance": string(inst)},
	}})
	url := fmt.Sprintf("%s/v1/projects/%s/locations/global:evaluateInstances", v.g.Endpoint, v.g.Project)
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("Content-Type", "application/json")
	resp, err := v.g.HTTP.Do(req)
	if err != nil {
		return 0, "", err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode != http.StatusOK {
		return 0, "", fmt.Errorf("vertex evaluation: HTTP %d: %.300s", resp.StatusCode, raw)
	}
	var out struct {
		Result struct {
			Score       float64 `json:"score"`
			Explanation string  `json:"explanation"`
		} `json:"pointwiseMetricResult"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return 0, "", fmt.Errorf("vertex evaluation: %w", err)
	}
	return out.Result.Score, out.Result.Explanation, nil
}
