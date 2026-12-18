package events

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/auth"

	"github.com/EfraHdz-git/tradingbud/internal/sealer"
	"github.com/EfraHdz-git/tradingbud/internal/store"
)

func setup(t *testing.T) (*Hub, *store.Store, string) {
	t.Helper()
	ctx := context.Background()
	st, err := store.Open(ctx, ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	code, _ := st.CreateInvite(ctx, "", "owner", "", time.Hour, 1)
	u, _ := st.RedeemInvite(ctx, code, "", "Owner")
	sl, _ := sealer.New(sealer.NewMasterKey())
	return New(st, sl, slog.New(slog.NewTextHandler(io.Discard, nil)), true), st, u.ID
}

func rpc(t *testing.T, h http.Handler, userID, method string, params any) map[string]any {
	t.Helper()
	b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": method, "params": params})
	req := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(string(b)))
	req.Header.Set("Authorization", "Bearer u:"+userID)
	rec := httptest.NewRecorder()
	verify := func(_ context.Context, tok string, _ *http.Request) (*auth.TokenInfo, error) {
		return &auth.TokenInfo{UserID: strings.TrimPrefix(tok, "u:"), Expiration: time.Now().Add(time.Hour)}, nil
	}
	auth.RequireBearerToken(verify, nil)(h).ServeHTTP(rec, req)
	out := map[string]any{}
	json.Unmarshal(rec.Body.Bytes(), &out)
	return out
}

func TestSubscribeVerifyAndDeliverSigned(t *testing.T) {
	hub, _, uid := setup(t)
	secret := "whsec_" + base64.StdEncoding.EncodeToString([]byte("0123456789abcdef0123456789abcdef"))
	var got []map[string]any
	receiver := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		want := Sign([]string{secret}, r.Header.Get("webhook-id"), r.Header.Get("webhook-timestamp"), body)
		if r.Header.Get("webhook-signature") != want {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		var m map[string]any
		json.Unmarshal(body, &m)
		if m["type"] == "verification" {
			json.NewEncoder(w).Encode(map[string]any{"challenge": m["challenge"]})
			return
		}
		got = append(got, m)
	}))
	defer receiver.Close()

	inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":{"capabilities":{"tools":{}}}}`))
	})
	h := hub.Wrap(inner)
	init := rpc(t, h, uid, "initialize", map[string]any{})
	if caps := init["result"].(map[string]any)["capabilities"].(map[string]any); caps["events"] == nil || caps["tools"] == nil {
		t.Fatalf("capabilities %v", caps)
	}
	list := rpc(t, h, uid, "events/list", nil)
	if !strings.Contains(mustJSON(list), EventName) {
		t.Fatal(list)
	}
	sub := rpc(t, h, uid, "events/subscribe", map[string]any{"name": EventName,
		"delivery": map[string]any{"mode": "webhook", "url": receiver.URL, "secret": secret}})
	if sub["error"] != nil {
		t.Fatalf("subscribe: %v", sub)
	}
	pnl := 12.5
	if n := hub.Publish(context.Background(), uid, Update{Kind: "position_closed", Title: "Closed", Text: "NG closed", PnL: &pnl}); n != 1 {
		t.Fatalf("delivered %d", n)
	}
	if len(got) != 1 || got[0]["name"] != EventName || got[0]["data"].(map[string]any)["text"] != "NG closed" {
		t.Fatalf("got %v", got)
	}
	if us, _ := hub.store.Updates(context.Background(), uid, time.Now().Add(-time.Hour), 10); len(us) != 1 || us[0].Delivered != 1 ||
		!strings.Contains(string(us[0].Data), "NG closed") {
		t.Fatalf("stored %+v", us)
	}
	// Another user's updates don't go to this subscription.
	if n := hub.Publish(context.Background(), "someone-else", Update{Text: "x"}); n != 0 {
		t.Fatal("cross-user delivery")
	}
	rpc(t, h, uid, "events/unsubscribe", map[string]any{"name": EventName,
		"delivery": map[string]any{"mode": "webhook", "url": receiver.URL}})
	if n := hub.Publish(context.Background(), uid, Update{Text: "y"}); n != 0 {
		t.Fatal("delivered after unsubscribe")
	}
}

func TestSubscribeRejectsBadCallbacks(t *testing.T) {
	hub, _, uid := setup(t)
	hub2 := New(hub.store, hub.sealer, hub.log, false) // production rules
	h := hub2.Wrap(http.NotFoundHandler())
	secret := "whsec_" + base64.StdEncoding.EncodeToString([]byte("0123456789abcdef0123456789abcdef"))
	for _, u := range []string{"http://example.com/hook", "https://127.0.0.1/hook", "https://10.0.0.5/x"} {
		res := rpc(t, h, uid, "events/subscribe", map[string]any{"name": EventName,
			"delivery": map[string]any{"mode": "webhook", "url": u, "secret": secret}})
		if res["error"] == nil {
			t.Errorf("%s accepted", u)
		}
	}
	if res := rpc(t, h, "", "events/list", nil); res["error"] == nil {
		t.Error("unauthenticated events call accepted")
	}
}

func TestClaudeRoutineSealedAndFired(t *testing.T) {
	hub, st, uid := setup(t)
	var auth, text string
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth = r.Header.Get("Authorization")
		var m map[string]string
		json.NewDecoder(r.Body).Decode(&m)
		text = m["text"]
		if !strings.HasSuffix(r.URL.Path, "/routines/trig_123/fire") {
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer api.Close()
	hub.ClaudeAPI = api.URL
	if err := hub.SetRoutine(context.Background(), uid, "trig_123", "sk-ant-routine-token"); err != nil {
		t.Fatal(err)
	}
	var raw map[string]string
	st.Setting(context.Background(), uid, "claude_routine", &raw)
	if strings.Contains(mustJSON(raw), "sk-ant-routine-token") {
		t.Fatal("token stored in clear")
	}
	if n := hub.Publish(context.Background(), uid, Update{Title: "Alert: NATURALGAS", Text: "price 3.0"}); n != 1 {
		t.Fatalf("delivered %d", n)
	}
	if auth != "Bearer sk-ant-routine-token" || !strings.Contains(text, "price 3.0") {
		t.Fatalf("%q %q", auth, text)
	}
}

func mustJSON(v any) string { b, _ := json.Marshal(v); return string(b) }
