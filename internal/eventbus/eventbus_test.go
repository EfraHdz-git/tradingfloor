package eventbus

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/EfraHdz-git/tradingbud/internal/store"
	"github.com/EfraHdz-git/tradingbud/internal/store/storetest"
)

func TestOutboxPublishAndIdempotentConsumer(t *testing.T) {
	ctx := context.Background()
	st := storetest.Open(t)
	// A real writer emits its event in the same transaction.
	if err := st.SaveDecision(ctx, &store.AgentDecision{UserID: "u", Agent: "gemini:discovery", Team: "gemini",
		Role: "discovery", Provider: "google", Model: "gemini-3.5-flash", Status: "ok"}); err != nil {
		t.Fatal(err)
	}
	_ = st.Emit(ctx, store.EvSecurityViolation, "sec_1", "u", map[string]any{"filters": []string{"pi_and_jailbreak"}})

	var published []map[string]any
	pubsub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/v1/projects/p/topics/tradingbud-events:publish") {
			t.Errorf("path %s", r.URL.Path)
		}
		var b struct{ Messages []map[string]any }
		_ = json.NewDecoder(r.Body).Decode(&b)
		published = append(published, b.Messages...)
		w.Write([]byte(`{"messageIds":["1"]}`))
	}))
	defer pubsub.Close()
	p := &Publisher{Store: st, Topic: "projects/p/topics/tradingbud-events", BaseURL: pubsub.URL, HTTP: pubsub.Client()}
	n, err := p.Flush(ctx)
	if err != nil || n != 2 || len(published) != 2 {
		t.Fatalf("flush: %v n=%d published=%d", err, n, len(published))
	}
	if n, _ := p.Flush(ctx); n != 0 {
		t.Fatal("published events are not sent again")
	}

	// Push delivery: handled once, redelivery ignored, failure retried.
	calls := 0
	fail := false
	c := &Consumer{Store: st, Token: "secret", Handlers: map[string]Handler{store.EvSecurityViolation: func(ctx context.Context, e store.OutboxEvent) error {
		calls++
		if fail {
			return errors.New("boom")
		}
		return nil
	}}}
	var sec map[string]any
	for _, m := range published {
		if m["attributes"].(map[string]any)["type"] == store.EvSecurityViolation {
			sec = m
		}
	}
	push := func(token string) int {
		body, _ := json.Marshal(map[string]any{"message": map[string]any{"data": sec["data"], "attributes": sec["attributes"],
			"messageId": "m1"}})
		rec := httptest.NewRecorder()
		c.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/internal/events?token="+token, bytes.NewReader(body)))
		return rec.Code
	}
	if code := push("wrong"); code != http.StatusUnauthorized {
		t.Fatalf("bad token: %d", code)
	}
	fail = true
	if code := push("secret"); code != http.StatusInternalServerError || calls != 1 {
		t.Fatalf("failed handler must ask for a retry: %d", code)
	}
	fail = false
	if code := push("secret"); code != http.StatusNoContent || calls != 2 {
		t.Fatalf("retry: %d calls=%d", code, calls)
	}
	if code := push("secret"); code != http.StatusNoContent || calls != 2 {
		t.Fatalf("redelivery must not run the handler again: calls=%d", calls)
	}
	_ = base64.StdEncoding
}
