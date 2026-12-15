package httpserver

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestHealthzIgnoresDependencies(t *testing.T) {
	mux := NewMux("api", map[string]ReadyCheck{
		"db": func(context.Context) error { return errors.New("down") },
	})
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("healthz = %d, want 200 even when a dependency is down", rec.Code)
	}
}

func TestReadyzReportsFailingDependency(t *testing.T) {
	mux := NewMux("api", map[string]ReadyCheck{
		"db":    func(context.Context) error { return errors.New("down") },
		"cache": func(context.Context) error { return nil },
	})
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("readyz = %d, want 503", rec.Code)
	}
}
