// Package auth signs people in with passkeys (no passwords) and runs the OAuth
// 2.1 authorization server that MCP clients (Claude, ChatGPT) connect through.
// People join only with an expiring invite code. Adapted from Owlid's hub.
package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/go-webauthn/webauthn/protocol"
	"github.com/go-webauthn/webauthn/webauthn"
	mcpauth "github.com/modelcontextprotocol/go-sdk/auth"

	"github.com/EfraHdz-git/tradingbud/internal/store"
)

const (
	Scope       = "tradingbud"
	cookieName  = "tb_session"
	sessionTTL  = 12 * time.Hour
	ceremonyTTL = 5 * time.Minute
	codeTTL     = 10 * time.Minute
	accessTTL   = time.Hour
	refreshTTL  = 30 * 24 * time.Hour
)

type Auth struct {
	store  *store.Store
	was    map[string]*webauthn.WebAuthn // passkeys per accepted host (a passkey belongs to one address)
	bases  map[string]string             // accepted host -> its base URL
	url    string                        // the main public base URL, used for links
	moveTo string                        // where new passkeys are made while the address moves (add-device links)
	secure bool
	log    *slog.Logger
	cer    *ceremonies
	limit  *limiter
	exec   Executor

	passkeyAdded    func(ctx context.Context, userID, device string)
	accessRequested func(ctx context.Context, r store.AccessRequest)
}

// New sets up sign-in for publicURL (the main address) and any other
// addresses it should also answer on (while the site moves to a new name).
// moveTo, when set, is where add-device links send new passkeys.
func New(st *store.Store, publicURL string, log *slog.Logger, also []string, moveTo string) (*Auth, error) {
	a := &Auth{store: st, was: map[string]*webauthn.WebAuthn{}, bases: map[string]string{}, log: log,
		cer: &ceremonies{m: map[string]*ceremony{}}, limit: &limiter{hits: map[string]*window{}}}
	for i, raw := range append([]string{publicURL}, also...) {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
		}
		u, err := url.Parse(strings.TrimRight(raw, "/"))
		if err != nil || u.Host == "" {
			return nil, fmt.Errorf("%q must be an absolute URL", raw)
		}
		base := u.Scheme + "://" + u.Host
		wa, err := webauthn.New(&webauthn.Config{RPID: u.Hostname(), RPDisplayName: "TradingFloor", RPOrigins: []string{base}})
		if err != nil {
			return nil, err
		}
		host := strings.ToLower(u.Host)
		a.was[host], a.bases[host] = wa, base
		if i == 0 {
			a.url, a.secure = base, u.Scheme == "https"
		}
	}
	if a.url == "" {
		return nil, errors.New("PUBLIC_URL must be an absolute URL")
	}
	if moveTo = strings.TrimRight(strings.TrimSpace(moveTo), "/"); moveTo != "" {
		a.moveTo = moveTo
	}
	return a, nil
}

// waFor is the passkey setup for the address the request came in on.
func (a *Auth) waFor(r *http.Request) *webauthn.WebAuthn {
	if wa, ok := a.was[strings.ToLower(r.Host)]; ok {
		return wa
	}
	return a.was[strings.ToLower(strings.TrimPrefix(strings.TrimPrefix(a.url, "https://"), "http://"))]
}

// baseFor is the base URL of the address the request came in on (if it is
// one this site answers on), else the main one.
func (a *Auth) baseFor(r *http.Request) string {
	if b, ok := a.bases[strings.ToLower(r.Host)]; ok {
		return b
	}
	return a.url
}

// Routes registers the sign-in pages, their API and the OAuth endpoints.
func (a *Auth) Routes(mux *http.ServeMux) {
	mux.HandleFunc("GET /join", a.page)
	mux.HandleFunc("GET /signin", a.page)
	mux.HandleFunc("GET /oauth/authorize", a.page)
	mux.HandleFunc("GET /connect", a.page)
	mux.HandleFunc("POST /api/join/begin", a.sameOrigin(a.joinBegin))
	mux.HandleFunc("POST /api/join/finish", a.sameOrigin(a.joinFinish))
	mux.HandleFunc("POST /api/signin/begin", a.sameOrigin(a.signinBegin))
	mux.HandleFunc("POST /api/signin/finish", a.sameOrigin(a.signinFinish))
	mux.HandleFunc("POST /api/signout", a.sameOrigin(a.signout))
	mux.HandleFunc("GET /api/me", a.me)
	mux.HandleFunc("GET /api/oauth/client", a.clientInfo)
	mux.HandleFunc("POST /api/oauth/consent", a.sameOrigin(a.consent))
	mux.HandleFunc("GET /.well-known/oauth-authorization-server", a.asMetadata)
	mux.HandleFunc("GET /.well-known/oauth-protected-resource", a.resourceMetadata)
	mux.HandleFunc("GET /.well-known/oauth-protected-resource/mcp", a.resourceMetadata)
	mux.HandleFunc("POST /oauth/register", a.register)
	mux.HandleFunc("POST /oauth/token", a.token)
	a.approvalRoutes(mux)
	a.deviceRoutes(mux)
	a.accessRoutes(mux)
}

// RequireBearer protects the MCP endpoint with OAuth access tokens.
func (a *Auth) RequireBearer(next http.Handler) http.Handler {
	verify := func(ctx context.Context, token string, _ *http.Request) (*mcpauth.TokenInfo, error) {
		uid, exp, err := a.store.AccessUser(ctx, token)
		if err != nil {
			return nil, mcpauth.ErrInvalidToken
		}
		return &mcpauth.TokenInfo{UserID: uid, Scopes: []string{Scope}, Expiration: exp}, nil
	}
	// one guard per address, each pointing at its own resource metadata
	guards := map[string]http.Handler{}
	for host, base := range a.bases {
		guards[host] = mcpauth.RequireBearerToken(verify, &mcpauth.RequireBearerTokenOptions{
			ResourceMetadataURL: base + "/.well-known/oauth-protected-resource", Scopes: []string{Scope},
		})(next)
	}
	main := guards[strings.ToLower(strings.TrimPrefix(strings.TrimPrefix(a.url, "https://"), "http://"))]
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if g, ok := guards[strings.ToLower(r.Host)]; ok {
			g.ServeHTTP(w, r)
			return
		}
		main.ServeHTTP(w, r)
	})
}

// --- passkey ceremonies (begin -> finish), kept in memory: one instance ---

type ceremony struct {
	session webauthn.SessionData
	purpose string
	userID  string
	name    string
	invite  string
	expires time.Time
}

type ceremonies struct {
	mu sync.Mutex
	m  map[string]*ceremony
}

func (c *ceremonies) put(cer *ceremony) string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	id := hex.EncodeToString(b)
	cer.expires = time.Now().Add(ceremonyTTL)
	c.mu.Lock()
	defer c.mu.Unlock()
	for k, v := range c.m {
		if time.Now().After(v.expires) {
			delete(c.m, k)
		}
	}
	c.m[id] = cer
	return id
}

func (c *ceremonies) take(id, purpose string) (*ceremony, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	cer, ok := c.m[id]
	delete(c.m, id)
	if !ok || time.Now().After(cer.expires) || cer.purpose != purpose {
		return nil, false
	}
	return cer, true
}

func (a *Auth) joinBegin(w http.ResponseWriter, r *http.Request) {
	if !a.limit.allow("join:"+clientIP(r), 20) {
		fail(w, http.StatusTooManyRequests, "too many attempts; wait a minute")
		return
	}
	var in struct{ Invite, Name string }
	if json.NewDecoder(r.Body).Decode(&in) != nil || strings.TrimSpace(in.Invite) == "" {
		fail(w, http.StatusBadRequest, "an invite code is required")
		return
	}
	name := strings.TrimSpace(in.Name)
	if name == "" || len(name) > 60 {
		fail(w, http.StatusBadRequest, "enter your name (up to 60 characters)")
		return
	}
	if _, err := a.store.InviteRole(r.Context(), in.Invite); err != nil {
		fail(w, http.StatusNotFound, "this invite code is invalid, expired or already used")
		return
	}
	u := store.NewWAUser(store.NewID("usr"), name)
	creation, session, err := a.waFor(r).BeginRegistration(u,
		webauthn.WithResidentKeyRequirement(protocol.ResidentKeyRequirementRequired),
		webauthn.WithAuthenticatorSelection(protocol.AuthenticatorSelection{
			ResidentKey: protocol.ResidentKeyRequirementRequired, UserVerification: protocol.VerificationRequired}))
	if err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	id := a.cer.put(&ceremony{session: *session, purpose: "join", userID: u.ID, name: name, invite: in.Invite})
	writeJSON(w, map[string]any{"ceremony": id, "options": creation})
}

func (a *Auth) joinFinish(w http.ResponseWriter, r *http.Request) {
	cer, ok := a.cer.take(r.URL.Query().Get("ceremony"), "join")
	if !ok {
		fail(w, http.StatusBadRequest, "this registration expired; reload the page and try again")
		return
	}
	cred, err := a.waFor(r).FinishRegistration(store.NewWAUser(cer.userID, cer.name), cer.session, r)
	if err != nil {
		fail(w, http.StatusBadRequest, "the passkey could not be verified")
		return
	}
	ctx := r.Context()
	u, err := a.store.RedeemInvite(ctx, cer.invite, cer.userID, cer.name)
	if err != nil {
		fail(w, http.StatusNotFound, "this invite code is invalid, expired or already used")
		return
	}
	if err := a.store.SaveCredential(ctx, u.ID, cred); err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	_ = a.store.Audit(ctx, u.ID, "user:"+u.ID, "joined", map[string]string{"role": u.Role})
	if err := a.startSession(ctx, w, u.ID); err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, map[string]string{"name": u.DisplayName})
}

func (a *Auth) signinBegin(w http.ResponseWriter, r *http.Request) {
	if !a.limit.allow("signin:"+clientIP(r), 30) {
		fail(w, http.StatusTooManyRequests, "too many attempts; wait a minute")
		return
	}
	assertion, session, err := a.waFor(r).BeginDiscoverableLogin(webauthn.WithUserVerification(protocol.VerificationRequired))
	if err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, map[string]any{"ceremony": a.cer.put(&ceremony{session: *session, purpose: "signin"}), "options": assertion})
}

func (a *Auth) signinFinish(w http.ResponseWriter, r *http.Request) {
	cer, ok := a.cer.take(r.URL.Query().Get("ceremony"), "signin")
	if !ok {
		fail(w, http.StatusBadRequest, "this sign-in expired; try again")
		return
	}
	var found *store.WAUser
	handler := func(_, userHandle []byte) (webauthn.User, error) {
		u, err := a.store.WAUser(r.Context(), string(userHandle))
		found = u
		return u, err
	}
	_, cred, err := a.waFor(r).FinishPasskeyLogin(handler, cer.session, r)
	if err != nil || found == nil {
		fail(w, http.StatusUnauthorized, "that passkey is not registered here")
		return
	}
	_ = a.store.SaveCredential(r.Context(), found.ID, cred) // sign counter
	if err := a.startSession(r.Context(), w, found.ID); err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, map[string]string{"name": found.DisplayName})
}

func (a *Auth) startSession(ctx context.Context, w http.ResponseWriter, userID string) error {
	tok, err := a.store.NewSession(ctx, userID, sessionTTL)
	if err != nil {
		return err
	}
	http.SetCookie(w, &http.Cookie{Name: cookieName, Value: tok, Path: "/", HttpOnly: true, Secure: a.secure,
		SameSite: http.SameSiteLaxMode, MaxAge: int(sessionTTL.Seconds())})
	return nil
}

func (a *Auth) signout(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(cookieName); err == nil {
		_ = a.store.EndSession(r.Context(), c.Value)
	}
	http.SetCookie(w, &http.Cookie{Name: cookieName, Path: "/", MaxAge: -1, HttpOnly: true, Secure: a.secure})
	writeJSON(w, map[string]bool{"ok": true})
}

// SessionUser returns the signed-in user of a browser request.
func (a *Auth) SessionUser(r *http.Request) (*store.User, error) {
	c, err := r.Cookie(cookieName)
	if err != nil {
		return nil, store.ErrNotFound
	}
	return a.store.SessionUser(r.Context(), c.Value)
}

func (a *Auth) me(w http.ResponseWriter, r *http.Request) {
	u, err := a.SessionUser(r)
	if err != nil {
		fail(w, http.StatusUnauthorized, "not signed in")
		return
	}
	writeJSON(w, map[string]string{"name": u.DisplayName, "role": u.Role})
}

// --- OAuth 2.1: metadata, registration, consent, token ---

func (a *Auth) asMetadata(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Access-Control-Allow-Origin", "*")
	base := a.baseFor(r)
	writeJSON(w, map[string]any{
		"issuer": base, "authorization_endpoint": base + "/oauth/authorize", "token_endpoint": base + "/oauth/token",
		"registration_endpoint": base + "/oauth/register", "scopes_supported": []string{Scope},
		"response_types_supported": []string{"code"}, "grant_types_supported": []string{"authorization_code", "refresh_token"},
		"code_challenge_methods_supported": []string{"S256"}, "token_endpoint_auth_methods_supported": []string{"none"},
	})
}

func (a *Auth) resourceMetadata(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Access-Control-Allow-Origin", "*")
	base := a.baseFor(r)
	writeJSON(w, map[string]any{"resource": base + "/mcp", "authorization_servers": []string{base},
		"scopes_supported": []string{Scope}, "bearer_methods_supported": []string{"header"}, "resource_name": "TradingFloor"})
}

func validRedirect(u string) bool {
	p, err := url.Parse(u)
	if err != nil || p.Fragment != "" || p.Host == "" {
		return false
	}
	h := p.Hostname()
	return p.Scheme == "https" || (p.Scheme == "http" && (h == "localhost" || h == "127.0.0.1"))
}

func (a *Auth) register(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Access-Control-Allow-Origin", "*")
	if !a.limit.allow("dcr:"+clientIP(r), 10) {
		oauthError(w, http.StatusTooManyRequests, "slow_down", "too many registrations; wait a minute")
		return
	}
	var in store.OAuthClient
	if json.NewDecoder(r.Body).Decode(&in) != nil || len(in.RedirectURIs) == 0 || len(in.RedirectURIs) > 10 {
		oauthError(w, http.StatusBadRequest, "invalid_redirect_uri", "redirect_uris is required")
		return
	}
	for _, u := range in.RedirectURIs {
		if !validRedirect(u) {
			oauthError(w, http.StatusBadRequest, "invalid_redirect_uri", "redirect URIs must be https (or http on localhost)")
			return
		}
	}
	name := strings.TrimSpace(in.Name)
	if name == "" || len(name) > 80 {
		name = "MCP client"
	}
	c, err := a.store.RegisterClient(r.Context(), name, in.RedirectURIs)
	if err != nil {
		oauthError(w, http.StatusInternalServerError, "server_error", err.Error())
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	_ = json.NewEncoder(w).Encode(map[string]any{"client_id": c.ID, "client_name": c.Name, "redirect_uris": c.RedirectURIs,
		"token_endpoint_auth_method": "none", "grant_types": []string{"authorization_code", "refresh_token"}, "response_types": []string{"code"}})
}

type authzParams struct {
	ClientID    string `json:"client_id"`
	RedirectURI string `json:"redirect_uri"`
	Challenge   string `json:"code_challenge"`
	Method      string `json:"code_challenge_method"`
	State       string `json:"state"`
	Type        string `json:"response_type"`
}

func (a *Auth) checkAuthz(ctx context.Context, p authzParams) (*store.OAuthClient, error) {
	c, err := a.store.Client(ctx, p.ClientID)
	switch {
	case err != nil:
		return nil, errors.New("unknown client; connect it again from the app")
	case !slices.Contains(c.RedirectURIs, p.RedirectURI):
		return nil, errors.New("the redirect address does not match the client's registration")
	case p.Type != "code":
		return nil, errors.New("only response_type=code is supported")
	case p.Method != "S256" || len(p.Challenge) < 43:
		return nil, errors.New("PKCE with S256 is required")
	}
	return c, nil
}

func (a *Auth) clientInfo(w http.ResponseWriter, r *http.Request) {
	if _, err := a.SessionUser(r); err != nil {
		fail(w, http.StatusUnauthorized, "sign in with your passkey")
		return
	}
	q := r.URL.Query()
	c, err := a.checkAuthz(r.Context(), authzParams{ClientID: q.Get("client_id"), RedirectURI: q.Get("redirect_uri"),
		Challenge: q.Get("code_challenge"), Method: q.Get("code_challenge_method"), Type: q.Get("response_type")})
	if err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	// Show where the code will go: any app can register under any name.
	p, _ := url.Parse(q.Get("redirect_uri"))
	writeJSON(w, map[string]string{"name": c.Name, "redirect_host": p.Hostname()})
}

func (a *Auth) consent(w http.ResponseWriter, r *http.Request) {
	u, err := a.SessionUser(r)
	if err != nil {
		fail(w, http.StatusUnauthorized, "sign in with your passkey")
		return
	}
	var p authzParams
	if json.NewDecoder(r.Body).Decode(&p) != nil {
		fail(w, http.StatusBadRequest, "bad request")
		return
	}
	if _, err := a.checkAuthz(r.Context(), p); err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	code, err := a.store.SaveCode(r.Context(), p.ClientID, u.ID, p.RedirectURI, p.Challenge, codeTTL)
	if err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	_ = a.store.Audit(r.Context(), u.ID, "user:"+u.ID, "oauth_consent", map[string]string{"client_id": p.ClientID})
	dst, _ := url.Parse(p.RedirectURI)
	q := dst.Query()
	q.Set("code", code)
	if p.State != "" {
		q.Set("state", p.State)
	}
	q.Set("iss", a.baseFor(r))
	dst.RawQuery = q.Encode()
	writeJSON(w, map[string]string{"redirect": dst.String()})
}

func (a *Auth) token(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Access-Control-Allow-Origin", "*")
	if err := r.ParseForm(); err != nil {
		oauthError(w, http.StatusBadRequest, "invalid_request", "form body expected")
		return
	}
	ctx := r.Context()
	clientID := r.PostForm.Get("client_id")
	var userID, family string
	switch r.PostForm.Get("grant_type") {
	case "authorization_code":
		uid, redirect, challenge, err := a.store.TakeCode(ctx, r.PostForm.Get("code"), clientID)
		sum := sha256.Sum256([]byte(r.PostForm.Get("code_verifier")))
		switch {
		case err != nil:
			oauthError(w, http.StatusBadRequest, "invalid_grant", "the code is invalid or expired")
			return
		case redirect != r.PostForm.Get("redirect_uri"):
			oauthError(w, http.StatusBadRequest, "invalid_grant", "redirect_uri mismatch")
			return
		case base64.RawURLEncoding.EncodeToString(sum[:]) != challenge:
			oauthError(w, http.StatusBadRequest, "invalid_grant", "PKCE verification failed")
			return
		}
		userID = uid
	case "refresh_token":
		uid, cid, fam, err := a.store.UseRefresh(ctx, r.PostForm.Get("refresh_token"))
		if errors.Is(err, store.ErrRefreshReused) {
			a.log.Warn("refresh token reused: connection revoked", "user", uid, "client", cid)
			_ = a.store.Audit(ctx, uid, "auth", "refresh_token_reused", map[string]string{"client_id": cid})
		}
		if err != nil || (clientID != "" && cid != clientID) {
			oauthError(w, http.StatusBadRequest, "invalid_grant", "the refresh token is invalid or expired")
			return
		}
		userID, clientID, family = uid, cid, fam
	default:
		oauthError(w, http.StatusBadRequest, "unsupported_grant_type", "use authorization_code or refresh_token")
		return
	}
	access, refresh, err := a.store.IssueTokens(ctx, clientID, userID, family, accessTTL, refreshTTL)
	if err != nil {
		oauthError(w, http.StatusInternalServerError, "server_error", err.Error())
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, map[string]any{"access_token": access, "token_type": "Bearer", "expires_in": int(accessTTL.Seconds()),
		"refresh_token": refresh, "scope": Scope})
}

// --- helpers ---

// SameOrigin rejects cross-site POSTs to the session-cookie API.
func (a *Auth) SameOrigin(h http.HandlerFunc) http.HandlerFunc { return a.sameOrigin(h) }

func (a *Auth) sameOrigin(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if o := r.Header.Get("Origin"); o != "" && o != a.baseFor(r) {
			fail(w, http.StatusForbidden, "cross-site request refused")
			return
		}
		if !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
			fail(w, http.StatusUnsupportedMediaType, "JSON expected")
			return
		}
		h(w, r)
	}
}

type window struct {
	start time.Time
	n     int
}

type limiter struct {
	mu   sync.Mutex
	hits map[string]*window
}

// allow is a fixed-window limit of n requests per minute per key.
func (l *limiter) allow(key string, n int) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := time.Now()
	w := l.hits[key]
	if w == nil || now.Sub(w.start) > time.Minute {
		l.hits[key] = &window{start: now, n: 1}
		return true
	}
	w.n++
	return w.n <= n
}

func clientIP(r *http.Request) string {
	if f := r.Header.Get("X-Forwarded-For"); f != "" { // Cloud Run sets it
		return strings.TrimSpace(strings.Split(f, ",")[0])
	}
	host, _, _ := strings.Cut(r.RemoteAddr, ":")
	return host
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func fail(w http.ResponseWriter, code int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": msg})
}

func oauthError(w http.ResponseWriter, code int, kind, desc string) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": kind, "error_description": desc})
}
