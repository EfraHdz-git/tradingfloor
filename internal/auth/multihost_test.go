package auth

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/EfraHdz-git/tradingbud/internal/store/storetest"
)

func TestTwoAddressesWhileTheSiteMoves(t *testing.T) {
	st := storetest.Open(t)
	a, err := New(st, "https://old.example.com", slog.New(slog.NewTextHandler(io.Discard, nil)),
		[]string{"https://new.example.com"}, "https://new.example.com")
	if err != nil {
		t.Fatal(err)
	}
	req := func(host, path string) *http.Request {
		r := httptest.NewRequest(http.MethodGet, path, nil)
		r.Host = host
		return r
	}
	// OAuth metadata answers for the address it is asked on.
	w := httptest.NewRecorder()
	a.asMetadata(w, req("new.example.com", "/.well-known/oauth-authorization-server"))
	if !strings.Contains(w.Body.String(), `"issuer":"https://new.example.com"`) {
		t.Fatalf("metadata on the new address: %s", w.Body.String())
	}
	w = httptest.NewRecorder()
	a.resourceMetadata(w, req("old.example.com", "/.well-known/oauth-protected-resource"))
	if !strings.Contains(w.Body.String(), `"resource":"https://old.example.com/mcp"`) {
		t.Fatalf("resource metadata on the old address: %s", w.Body.String())
	}
	// Each address has its own passkey relying party.
	if a.waFor(req("new.example.com", "/")).Config.RPID != "new.example.com" || a.waFor(req("old.example.com", "/")).Config.RPID != "old.example.com" {
		t.Fatal("wrong relying party per address")
	}
	if a.waFor(req("elsewhere.example.com", "/")).Config.RPID != "old.example.com" {
		t.Fatal("an unknown host must use the main address")
	}
	// Same-origin: each address accepts its own origin and refuses others.
	ok := false
	h := a.sameOrigin(func(http.ResponseWriter, *http.Request) { ok = true })
	r := req("new.example.com", "/api/signin/begin")
	r.Method = http.MethodPost
	r.Header.Set("Origin", "https://new.example.com")
	r.Header.Set("Content-Type", "application/json")
	h(httptest.NewRecorder(), r)
	if !ok {
		t.Fatal("the new address was refused as cross-site")
	}
	ok = false
	r.Header.Set("Origin", "https://evil.example.org")
	h(httptest.NewRecorder(), r)
	if ok {
		t.Fatal("a foreign origin was accepted")
	}
	if a.moveTo != "https://new.example.com" || a.url != "https://old.example.com" {
		t.Fatalf("main %s, passkeys move to %s", a.url, a.moveTo)
	}
}
