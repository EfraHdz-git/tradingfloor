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
	if r.StatusCode != 200 || !strings.Contains(r.Header.Get("Content-Security-Policy"), "script-src 'self'") || len(b) == 0 {
		t.Fatalf("landing %d", r.StatusCode)
	}
	if r, _ := http.Get(ts.URL + "/assets/logo.svg"); r.StatusCode != 200 {
		t.Fatal("logo missing")
	}
	if r, _ := http.Get(ts.URL + "/nope"); r.StatusCode != 404 {
		t.Fatal("catch-all served")
	}
}

func TestAppRoutes(t *testing.T) {
	mux := http.NewServeMux()
	Routes(mux, "https://tb.example")
	ts := httptest.NewServer(mux)
	defer ts.Close()
	for _, p := range []string{"/app", "/app/", "/app/leaderboard", "/app/floor"} {
		r, err := http.Get(ts.URL + p)
		if err != nil || r.StatusCode != 200 || !strings.Contains(r.Header.Get("Content-Security-Policy"), "script-src 'self'") {
			t.Fatalf("%s: %v %v", p, err, r)
		}
	}
	if r, _ := http.Get(ts.URL + "/app/assets/missing.js"); r.StatusCode != 404 {
		t.Fatalf("a missing asset must 404, got %d", r.StatusCode)
	}
}
