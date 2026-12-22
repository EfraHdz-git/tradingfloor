package ai

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestVertexEvalPointwise(t *testing.T) {
	var got map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/projects/p/locations/global:evaluateInstances") || r.Header.Get("Authorization") != "Bearer tok" {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		_ = json.NewDecoder(r.Body).Decode(&got)
		_, _ = w.Write([]byte(`{"pointwiseMetricResult":{"score":4,"explanation":"well grounded"}}`))
	}))
	defer srv.Close()
	g := &Gemini{Project: "p", Endpoint: srv.URL, HTTP: srv.Client(),
		TokenFn: func(context.Context) (string, time.Duration, error) { return "tok", time.Hour, nil }}
	score, expl, err := NewVertexEval(g).Pointwise(context.Background(), "Rate {response} for {prompt}", map[string]string{"prompt": "p1", "response": "r1"})
	if err != nil || score != 4 || expl != "well grounded" {
		t.Fatalf("got %v %q %v", score, expl, err)
	}
	in := got["pointwiseMetricInput"].(map[string]any)
	if in["metricSpec"].(map[string]any)["metricPromptTemplate"] != "Rate {response} for {prompt}" ||
		!strings.Contains(in["instance"].(map[string]any)["jsonInstance"].(string), `"response":"r1"`) {
		t.Fatalf("request: %v", got)
	}
}
