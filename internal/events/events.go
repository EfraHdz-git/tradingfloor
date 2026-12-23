// Package events tells the user's AI assistant when something happens to
// their trading (a position closed, a take-profit placed, an alert fired):
//
//   - MCP Events (io.modelcontextprotocol/events, as ChatGPT implements it):
//     the client subscribes on /mcp with a webhook URL and secret; updates are
//     delivered as signed webhooks (Standard Webhooks).
//   - Claude routines (claude.ai/code/routines, API trigger): the user stores a
//     routine id and token on the /claude page; updates fire the routine.
//
// Adapted from Owlid's hub. Delivery is synchronous with short timeouts:
// on Cloud Run, work after the response is not guaranteed CPU.
package events

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/modelcontextprotocol/go-sdk/auth"

	"github.com/EfraHdz-git/tradingbud/internal/health"
	"github.com/EfraHdz-git/tradingbud/internal/sealer"
	"github.com/EfraHdz-git/tradingbud/internal/store"
)

// EventName is the one event TradingFloor publishes.
const EventName = "trading.update"

const (
	subscriptionTTL = 7 * 24 * time.Hour
	maxBody         = 256 << 10
	routinePurpose  = "claude-routine:"
	// DefaultClaudeAPI is the Anthropic API base.
	DefaultClaudeAPI = "https://api.anthropic.com"
)

// Update is one thing to tell the user.
type Update struct {
	Kind   string   `json:"kind"` // position_closed, take_profit_set, alert_fired, auto_close
	Title  string   `json:"title"`
	Text   string   `json:"text"`
	DealID string   `json:"deal_id,omitempty"`
	Epic   string   `json:"epic,omitempty"`
	PnL    *float64 `json:"pnl,omitempty"`
	Link   string   `json:"link,omitempty"`
}

type Hub struct {
	store        *store.Store
	sealer       *sealer.Sealer
	log          *slog.Logger
	hooks        *http.Client
	allowPrivate bool
	ClaudeAPI    string
}

// New builds the hub; allowPrivate permits http and private callback
// addresses (tests only).
func New(st *store.Store, s *sealer.Sealer, log *slog.Logger, allowPrivate bool) *Hub {
	return &Hub{store: st, sealer: s, log: log, hooks: webhookClient(allowPrivate), allowPrivate: allowPrivate,
		ClaudeAPI: DefaultClaudeAPI}
}

// --- JSON-RPC layer in front of the MCP SDK ---

type rpcReq struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    any    `json:"data,omitempty"`
}

func rpcReply(w http.ResponseWriter, id json.RawMessage, result any, rerr *rpcError) {
	w.Header().Set("Content-Type", "application/json")
	out := map[string]any{"jsonrpc": "2.0", "id": id}
	if rerr != nil {
		out["error"] = rerr
	} else {
		out["result"] = result
	}
	_ = json.NewEncoder(w).Encode(out)
}

// Wrap answers events/* and adds "events": {} to the initialize
// capabilities; everything else goes to next. Use inside the bearer check.
func (h *Hub) Wrap(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			next.ServeHTTP(w, r)
			return
		}
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
		if err != nil {
			http.Error(w, "request too large", http.StatusRequestEntityTooLarge)
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(body))
		var req rpcReq
		_ = json.Unmarshal(body, &req) // batches and others pass through
		if strings.HasPrefix(req.Method, "events/") || req.Method == "initialize" || req.Method == "server/discover" {
			h.log.Info("mcp call", "method", req.Method, "client", r.UserAgent())
		}
		switch {
		case strings.HasPrefix(req.Method, "events/"):
			h.handle(w, r, req)
		case req.Method == "initialize", req.Method == "server/discover":
			h.initialize(w, r, next)
		default:
			next.ServeHTTP(w, r)
		}
	})
}

type captured struct {
	header http.Header
	code   int
	body   bytes.Buffer
}

func (c *captured) Header() http.Header         { return c.header }
func (c *captured) Write(b []byte) (int, error) { return c.body.Write(b) }
func (c *captured) WriteHeader(code int)        { c.code = code }

func (h *Hub) initialize(w http.ResponseWriter, r *http.Request, next http.Handler) {
	rec := &captured{header: http.Header{}, code: http.StatusOK}
	next.ServeHTTP(rec, r)
	var msg map[string]any
	if json.Unmarshal(rec.body.Bytes(), &msg) == nil {
		if res, ok := msg["result"].(map[string]any); ok {
			caps, _ := res["capabilities"].(map[string]any)
			if caps == nil {
				caps = map[string]any{}
			}
			caps["events"] = map[string]any{}
			res["capabilities"] = caps
			if b, err := json.Marshal(msg); err == nil {
				rec.body.Reset()
				rec.body.Write(b)
			}
		}
	}
	for k, v := range rec.header {
		w.Header()[k] = v
	}
	w.Header().Del("Content-Length")
	w.WriteHeader(rec.code)
	_, _ = w.Write(rec.body.Bytes())
}

func catalog() map[string]any {
	str := map[string]any{"type": "string"}
	return map[string]any{"resultType": "complete", "events": []map[string]any{{
		"name": EventName,
		"description": "Something happened to the user's trading: a position closed (take-profit, stop or manual, with the result), " +
			"an automatic take-profit was placed or executed, or one of their alerts fired. Tell the user the text. " +
			"Do not place, close or change trades because of an update unless the user asks.",
		"delivery":    []string{"webhook"},
		"inputSchema": map[string]any{"type": "object", "additionalProperties": false, "properties": map[string]any{}},
		"payloadSchema": map[string]any{"type": "object", "properties": map[string]any{
			"kind": str, "title": str, "text": str, "deal_id": str, "epic": str, "pnl": map[string]any{"type": "number"}, "link": str}},
	}}}
}

func subscriptionID(userID, url, name string, args map[string]any) string {
	canon, _ := json.Marshal(args)
	sum := sha256.Sum256([]byte(userID + "\x00" + url + "\x00" + name + "\x00" + string(canon)))
	return "sub_" + hex.EncodeToString(sum[:12])
}

func (h *Hub) handle(w http.ResponseWriter, r *http.Request, req rpcReq) {
	ti := auth.TokenInfoFromContext(r.Context())
	if ti == nil || ti.UserID == "" {
		rpcReply(w, req.ID, nil, &rpcError{Code: -32001, Message: "not signed in"})
		return
	}
	var p struct {
		Name      string         `json:"name"`
		Arguments map[string]any `json:"arguments"`
		Delivery  struct {
			Mode, URL, Secret string
		} `json:"delivery"`
		TTLMs *int64 `json:"ttlMs"`
	}
	_ = json.Unmarshal(req.Params, &p)
	bad := func(msg string) { rpcReply(w, req.ID, nil, &rpcError{Code: -32602, Message: msg}) }
	switch req.Method {
	case "events/list":
		rpcReply(w, req.ID, catalog(), nil)
		return
	case "events/subscribe", "events/unsubscribe":
	default:
		rpcReply(w, req.ID, nil, &rpcError{Code: -32601, Message: "unknown method " + req.Method})
		return
	}
	if p.Name != EventName {
		bad("unknown event " + p.Name)
		return
	}
	if len(p.Arguments) > 0 {
		bad("this event takes no arguments")
		return
	}
	p.Arguments = map[string]any{}
	if p.Delivery.Mode != "webhook" {
		bad("only webhook delivery is supported")
		return
	}
	if err := validCallback(p.Delivery.URL, h.allowPrivate); err != nil {
		bad(err.Error())
		return
	}
	id := subscriptionID(ti.UserID, p.Delivery.URL, p.Name, p.Arguments)
	if req.Method == "events/unsubscribe" {
		_ = h.store.DeleteSubscription(r.Context(), id)
		rpcReply(w, req.ID, map[string]any{}, nil)
		return
	}
	if _, err := decodeSecret(p.Delivery.Secret); err != nil {
		bad("delivery.secret: " + err.Error())
		return
	}
	sub, err := h.store.Subscription(r.Context(), id)
	if errors.Is(err, store.ErrNotFound) {
		sub = &store.Subscription{ID: id, UserID: ti.UserID, Name: p.Name, URL: p.Delivery.URL, Args: p.Arguments}
		if reason, err := h.verifyCallback(r.Context(), id, p.Delivery.URL, p.Delivery.Secret); err != nil {
			h.log.Warn("event callback verification failed", "reason", reason, "err", err)
			rpcReply(w, req.ID, nil, &rpcError{Code: -32015, Message: "callback verification failed", Data: map[string]string{"reason": reason}})
			return
		}
	} else if err != nil {
		rpcReply(w, req.ID, nil, &rpcError{Code: -32603, Message: err.Error()})
		return
	}
	if sub.Secret != "" && sub.Secret != p.Delivery.Secret {
		sub.OldSecret = sub.Secret // rotation: sign with both for a while
	}
	sub.Secret = p.Delivery.Secret
	ttl := subscriptionTTL
	if p.TTLMs != nil && *p.TTLMs > 0 && time.Duration(*p.TTLMs)*time.Millisecond < ttl {
		ttl = time.Duration(*p.TTLMs) * time.Millisecond
	}
	sub.ExpiresAt = time.Now().Add(ttl).UTC().Truncate(time.Second)
	if err := h.store.SaveSubscription(r.Context(), sub); err != nil {
		rpcReply(w, req.ID, nil, &rpcError{Code: -32603, Message: err.Error()})
		return
	}
	h.log.Info("event subscription", "id", id, "expires", sub.ExpiresAt)
	rpcReply(w, req.ID, map[string]any{"id": id, "refreshBefore": sub.ExpiresAt.Add(-time.Hour).Format(time.RFC3339),
		"cursor": nil, "truncated": false}, nil)
}

func (h *Hub) verifyCallback(ctx context.Context, subID, url, secret string) (string, error) {
	b := make([]byte, 24)
	_, _ = rand.Read(b)
	challenge := hex.EncodeToString(b)
	body, _ := json.Marshal(map[string]string{"type": "verification", "challenge": challenge})
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	status, resp, err := h.postSigned(ctx, url, subID, "msg_verify_"+challenge[:16], []string{secret}, body)
	if err != nil {
		return "unreachable", err
	}
	if status < 200 || status >= 300 {
		return "challenge_failed", fmt.Errorf("status %d", status)
	}
	var echo struct {
		Challenge string `json:"challenge"`
	}
	if json.Unmarshal(resp, &echo) != nil || subtle.ConstantTimeCompare([]byte(echo.Challenge), []byte(challenge)) != 1 {
		return "challenge_failed", errors.New("challenge not echoed")
	}
	return "", nil
}

// Publish delivers an update to the user's subscriptions and Claude routine.
// It returns how many destinations accepted it.
func (h *Hub) Publish(ctx context.Context, userID string, u Update) int {
	delivered := 0
	subs, err := h.store.Subscriptions(ctx, userID)
	if err != nil {
		h.log.Error("subscriptions", "err", err)
	}
	rnd := make([]byte, 8)
	_, _ = rand.Read(rnd)
	for _, sub := range subs {
		if sub.Name != EventName {
			continue
		}
		eventID := "evt_" + hex.EncodeToString(rnd) + "_" + sub.ID[4:12]
		body, _ := json.Marshal(map[string]any{"eventId": eventID, "name": EventName,
			"timestamp": time.Now().UTC().Format(time.RFC3339), "cursor": nil, "data": u})
		if len(body) > maxBody {
			continue
		}
		if h.deliver(ctx, sub, body, eventID) {
			delivered++
		}
	}
	if err := h.FireRoutine(ctx, userID, u.Title+"\n"+u.Text); err == nil {
		delivered++
	} else if !errors.Is(err, ErrNoRoutine) {
		h.log.Warn("claude routine", "err", err)
	}
	// Keep it, so a chat that polls (get_updates) sees it too.
	if err := h.store.SaveUpdate(ctx, userID, u.Kind, u, delivered); err != nil {
		h.log.Error("save update", "err", err)
	}
	return delivered
}

func (h *Hub) deliver(ctx context.Context, sub *store.Subscription, body []byte, eventID string) bool {
	secrets := []string{sub.Secret}
	if sub.OldSecret != "" {
		secrets = append(secrets, sub.OldSecret)
	}
	for attempt := 1; attempt <= 2; attempt++ {
		status, _, err := h.postSigned(ctx, sub.URL, sub.ID, eventID, secrets, body)
		switch {
		case err == nil && status >= 200 && status < 300:
			h.log.Info("event delivered", "subscription", sub.ID, "event", eventID)
			health.Default.Event(true)
			return true
		case status == http.StatusGone:
			_ = h.store.DeleteSubscription(ctx, sub.ID)
			return false
		case status >= 400 && status < 500 && status != http.StatusTooManyRequests:
			h.log.Warn("event refused", "subscription", sub.ID, "status", status)
			health.Default.Event(false)
			return false
		}
		h.log.Warn("event delivery failed", "subscription", sub.ID, "attempt", attempt, "status", status, "err", err)
		select {
		case <-ctx.Done():
			health.Default.Event(false)
			return false
		case <-time.After(time.Second):
		}
	}
	h.log.Warn("event delivery gave up", "subscription", sub.ID, "event", eventID)
	health.Default.Event(false)
	return false
}

func decodeSecret(s string) ([]byte, error) {
	raw, ok := strings.CutPrefix(s, "whsec_")
	if !ok {
		return nil, errors.New("secret must start with whsec_")
	}
	key, err := base64.StdEncoding.DecodeString(raw)
	if err != nil {
		return nil, errors.New("secret is not base64")
	}
	if len(key) < 24 || len(key) > 64 {
		return nil, errors.New("secret must decode to 24-64 bytes")
	}
	return key, nil
}

// Sign returns the webhook-signature header value (exported for tests).
func Sign(secrets []string, id, ts string, body []byte) string {
	var sigs []string
	for _, s := range secrets {
		key, err := decodeSecret(s)
		if err != nil {
			continue
		}
		m := hmac.New(sha256.New, key)
		m.Write([]byte(id + "." + ts + "."))
		m.Write(body)
		sigs = append(sigs, "v1,"+base64.StdEncoding.EncodeToString(m.Sum(nil)))
	}
	return strings.Join(sigs, " ")
}

func (h *Hub) postSigned(ctx context.Context, url, subID, msgID string, secrets []string, body []byte) (int, []byte, error) {
	ts := strconv.FormatInt(time.Now().Unix(), 10)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("webhook-id", msgID)
	req.Header.Set("webhook-timestamp", ts)
	req.Header.Set("webhook-signature", Sign(secrets, msgID, ts, body))
	if subID != "" {
		req.Header.Set("X-MCP-Subscription-Id", subID)
	}
	res, err := h.hooks.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer res.Body.Close()
	buf := new(bytes.Buffer)
	_, _ = buf.ReadFrom(io.LimitReader(res.Body, 64<<10))
	return res.StatusCode, buf.Bytes(), nil
}

// publicOnly refuses connections to non-public addresses (checked on the
// resolved IP at dial time, so DNS rebinding cannot slip past).
func publicOnly(_, address string, _ syscall.RawConn) error {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return err
	}
	ip := net.ParseIP(host)
	if ip == nil || ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() ||
		ip.IsUnspecified() || ip.IsMulticast() || ip.IsInterfaceLocalMulticast() || inReserved(ip) {
		return fmt.Errorf("callback address %s is not public", host)
	}
	return nil
}

var reserved = func() []*net.IPNet {
	var out []*net.IPNet
	for _, c := range []string{"100.64.0.0/10", "198.18.0.0/15", "192.0.0.0/24", "64:ff9b::/96", "64:ff9b:1::/48"} {
		_, n, _ := net.ParseCIDR(c)
		out = append(out, n)
	}
	return out
}()

func inReserved(ip net.IP) bool {
	for _, n := range reserved {
		if n.Contains(ip) {
			return true
		}
	}
	return false
}

func webhookClient(allowPrivate bool) *http.Client {
	d := &net.Dialer{Timeout: 5 * time.Second}
	if !allowPrivate {
		d.Control = publicOnly
	}
	return &http.Client{
		Timeout:       10 * time.Second,
		Transport:     &http.Transport{DialContext: d.DialContext, TLSHandshakeTimeout: 5 * time.Second, Proxy: nil},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

func validCallback(raw string, allowHTTP bool) error {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.User != nil || u.Fragment != "" {
		return errors.New("delivery.url is not a valid URL")
	}
	if u.Scheme != "https" && (!allowHTTP || u.Scheme != "http") {
		return errors.New("delivery.url must be https")
	}
	return nil
}
