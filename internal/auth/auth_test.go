package auth

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	mcpauth "github.com/modelcontextprotocol/go-sdk/auth"

	"github.com/EfraHdz-git/tradingbud/internal/store"
	"github.com/EfraHdz-git/tradingbud/internal/store/storetest"
)

var testLogOut io.Writer = io.Discard

type fixture struct {
	base  string // the server under a domain name: passkeys refuse IP addresses
	srv   *httptest.Server
	auth  *Auth
	store *store.Store
	user  *store.User
}

func setup(t *testing.T) *fixture {
	t.Helper()
	ctx := context.Background()
	st := storetest.Open(t)
	t.Cleanup(func() { st.Close() })
	code, _ := st.CreateInvite(ctx, "", "owner", "", time.Hour, 1)
	u, _ := st.RedeemInvite(ctx, code, "", "Owner")

	f := &fixture{store: st, user: u}
	mux := http.NewServeMux()
	f.srv = httptest.NewServer(mux)
	t.Cleanup(f.srv.Close)
	f.base = strings.Replace(f.srv.URL, "127.0.0.1", "localhost", 1)
	a, err := New(st, f.base, slog.New(slog.NewTextHandler(testLogOut, nil)), nil, "")
	if err != nil {
		t.Fatal(err)
	}
	f.auth = a
	a.Routes(mux)
	mux.Handle("/mcp", a.RequireBearer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ti := mcpauth.TokenInfoFromContext(r.Context())
		w.Write([]byte("user=" + ti.UserID))
	})))
	return f
}

// signedIn returns a cookie for the owner, as if the passkey sign-in succeeded.
func (f *fixture) signedIn(t *testing.T) *http.Cookie {
	tok, err := f.store.NewSession(context.Background(), f.user.ID, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	return &http.Cookie{Name: cookieName, Value: tok}
}

func (f *fixture) postJSON(t *testing.T, path string, body any, c *http.Cookie, origin string) (*http.Response, map[string]any) {
	t.Helper()
	b, _ := json.Marshal(body)
	req, _ := http.NewRequest(http.MethodPost, f.base+path, strings.NewReader(string(b)))
	req.Header.Set("Content-Type", "application/json")
	if origin != "" {
		req.Header.Set("Origin", origin)
	}
	if c != nil {
		req.AddCookie(c)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	out := map[string]any{}
	json.NewDecoder(resp.Body).Decode(&out)
	return resp, out
}

func pkce() (verifier, challenge string) {
	verifier = "a-very-long-random-code-verifier-string-0123456789-abcdefghijklmnop"
	sum := sha256.Sum256([]byte(verifier))
	return verifier, base64.RawURLEncoding.EncodeToString(sum[:])
}

func TestFullOAuthFlowAndProtectedMCP(t *testing.T) {
	f := setup(t)
	redirect := "https://claude.ai/api/mcp/auth_callback"

	// MCP without a token: 401 pointing at the resource metadata.
	resp, _ := http.Get(f.base + "/mcp")
	if resp.StatusCode != http.StatusUnauthorized || !strings.Contains(resp.Header.Get("WWW-Authenticate"), "oauth-protected-resource") {
		t.Fatalf("unauthenticated /mcp: %d %q", resp.StatusCode, resp.Header.Get("WWW-Authenticate"))
	}

	// Dynamic client registration.
	resp, reg := f.postJSON(t, "/oauth/register", map[string]any{"client_name": "Claude", "redirect_uris": []string{redirect}}, nil, "")
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("register: %d %v", resp.StatusCode, reg)
	}
	clientID := reg["client_id"].(string)

	// Consent needs a signed-in user; cross-site requests are refused.
	verifier, challenge := pkce()
	params := map[string]string{"client_id": clientID, "redirect_uri": redirect, "code_challenge": challenge,
		"code_challenge_method": "S256", "state": "xyz", "response_type": "code"}
	if r, _ := f.postJSON(t, "/api/oauth/consent", params, nil, f.base); r.StatusCode != http.StatusUnauthorized {
		t.Fatalf("consent without session: %d", r.StatusCode)
	}
	cookie := f.signedIn(t)
	if r, _ := f.postJSON(t, "/api/oauth/consent", params, cookie, "https://evil.example"); r.StatusCode != http.StatusForbidden {
		t.Fatalf("cross-site consent: %d", r.StatusCode)
	}
	resp, out := f.postJSON(t, "/api/oauth/consent", params, cookie, f.base)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("consent: %d %v", resp.StatusCode, out)
	}
	dst, _ := url.Parse(out["redirect"].(string))
	code := dst.Query().Get("code")
	if dst.Query().Get("state") != "xyz" || code == "" {
		t.Fatalf("redirect: %s", dst)
	}

	token := func(form url.Values) (int, map[string]any) {
		r, err := http.PostForm(f.base+"/oauth/token", form)
		if err != nil {
			t.Fatal(err)
		}
		defer r.Body.Close()
		m := map[string]any{}
		json.NewDecoder(r.Body).Decode(&m)
		return r.StatusCode, m
	}
	// Wrong PKCE verifier fails, and the code is then spent.
	if st, _ := token(url.Values{"grant_type": {"authorization_code"}, "code": {code}, "client_id": {clientID},
		"redirect_uri": {redirect}, "code_verifier": {"wrong"}}); st != http.StatusBadRequest {
		t.Fatalf("bad verifier: %d", st)
	}
	// A fresh consent and the right verifier succeed.
	_, out = f.postJSON(t, "/api/oauth/consent", params, cookie, f.base)
	dst, _ = url.Parse(out["redirect"].(string))
	st, tok := token(url.Values{"grant_type": {"authorization_code"}, "code": {dst.Query().Get("code")}, "client_id": {clientID},
		"redirect_uri": {redirect}, "code_verifier": {verifier}})
	if st != http.StatusOK {
		t.Fatalf("token: %d %v", st, tok)
	}

	// The access token opens /mcp and identifies the user.
	req, _ := http.NewRequest(http.MethodGet, f.base+"/mcp", nil)
	req.Header.Set("Authorization", "Bearer "+tok["access_token"].(string))
	resp, _ = http.DefaultClient.Do(req)
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK || string(body) != "user="+f.user.ID {
		t.Fatalf("/mcp with token: %d %s", resp.StatusCode, body)
	}

	// Refresh rotates; reusing the old refresh token is refused.
	refresh := tok["refresh_token"].(string)
	if st, _ := token(url.Values{"grant_type": {"refresh_token"}, "refresh_token": {refresh}, "client_id": {clientID}}); st != http.StatusOK {
		t.Fatalf("refresh: %d", st)
	}
	if st, _ := token(url.Values{"grant_type": {"refresh_token"}, "refresh_token": {refresh}, "client_id": {clientID}}); st != http.StatusBadRequest {
		t.Fatalf("refresh reuse accepted: %d", st)
	}
}

func TestMetadataAndRedirectValidation(t *testing.T) {
	f := setup(t)
	resp, _ := http.Get(f.base + "/.well-known/oauth-authorization-server")
	var m map[string]any
	json.NewDecoder(resp.Body).Decode(&m)
	if m["token_endpoint"] != f.base+"/oauth/token" {
		t.Fatalf("metadata: %v", m)
	}
	r, _ := f.postJSON(t, "/oauth/register", map[string]any{"redirect_uris": []string{"http://evil.example/cb"}}, nil, "")
	if r.StatusCode != http.StatusBadRequest {
		t.Fatalf("plain-http redirect accepted: %d", r.StatusCode)
	}
}

func TestJoinRejectsBadInvite(t *testing.T) {
	f := setup(t)
	r, out := f.postJSON(t, "/api/join/begin", map[string]string{"invite": "NOPE", "name": "X"}, nil, f.base)
	if r.StatusCode != http.StatusNotFound {
		t.Fatalf("bad invite: %d %v", r.StatusCode, out)
	}
	code, _ := f.store.CreateInvite(context.Background(), f.user.ID, "member", "", time.Hour, 1)
	r, out = f.postJSON(t, "/api/join/begin", map[string]string{"invite": code, "name": "Friend"}, nil, f.base)
	if r.StatusCode != http.StatusOK || out["ceremony"] == nil || out["options"] == nil {
		t.Fatalf("join begin: %d %v", r.StatusCode, out)
	}
}
