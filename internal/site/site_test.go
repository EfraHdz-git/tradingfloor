package site

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestLandingAndAssets(t *testing.T) {
	mux := http.NewServeMux()
	Routes(mux, "https://tb.example")
	ts := httptest.NewServer(mux)
	defer ts.Close()
	r, _ := http.Get(ts.URL + "/")
	b, _ := io.ReadAll(r.Body)
	if r.StatusCode != 200 || !strings.Contains(string(b), "https://tb.example/mcp") || strings.Contains(string(b), "{{") {
		t.Fatalf("landing %d", r.StatusCode)
	}
	if r, _ := http.Get(ts.URL + "/assets/logo.svg"); r.StatusCode != 200 {
		t.Fatal("logo missing")
	}
	if r, _ := http.Get(ts.URL + "/nope"); r.StatusCode != 404 {
		t.Fatal("catch-all served")
	}
}
