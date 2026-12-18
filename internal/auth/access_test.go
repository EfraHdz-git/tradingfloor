package auth

import (
	"context"
	"net/http"
	"testing"

	"github.com/EfraHdz-git/tradingbud/internal/store"
)

func TestRequestAccessCreatesPendingAccount(t *testing.T) {
	f := setup(t)
	var got store.AccessRequest
	f.auth.OnAccessRequested(func(_ context.Context, r store.AccessRequest) { got = r })

	if resp, _ := f.postJSON(t, "/api/access/begin", map[string]any{"name": "Ana", "email": "not-an-email"}, nil, f.base); resp.StatusCode != http.StatusBadRequest {
		t.Fatal("bad email accepted")
	}
	if resp, _ := f.postJSON(t, "/api/access/begin", map[string]any{"name": "Bot", "email": "b@x.io", "website": "spam"}, nil, f.base); resp.StatusCode != http.StatusBadRequest {
		t.Fatal("honeypot ignored")
	}
	_, begin := f.postJSON(t, "/api/access/begin", map[string]any{"name": "Ana", "email": "ana@example.com", "note": "friend"}, nil, f.base)
	resp, out := f.postRaw(t, "/api/access/finish?ceremony="+begin["ceremony"].(string), register(t, f, begin, []byte("ana-cred")))
	if resp.StatusCode != 200 || out["status"] != "pending" {
		t.Fatalf("%d %v", resp.StatusCode, out)
	}
	if got.Name != "Ana" || got.Email != "ana@example.com" || got.Status != "pending" {
		t.Fatalf("owner not told: %+v", got)
	}
	st, _ := f.store.AccessStatus(context.Background(), got.UserID)
	if st != "pending" {
		t.Fatalf("status %s", st)
	}
	// A pending account can't connect a broker.
	tok, _ := f.store.NewSession(context.Background(), got.UserID, 3600e9)
	req, _ := http.NewRequest(http.MethodGet, f.base+"/api/me", nil)
	req.AddCookie(&http.Cookie{Name: cookieName, Value: tok})
	if _, err := f.auth.MemberOnly(req); err == nil {
		t.Fatal("pending account treated as member")
	}
	if owner, _ := f.store.AccessStatus(context.Background(), f.user.ID); owner != "member" {
		t.Fatal("invited owner not a member")
	}
}
