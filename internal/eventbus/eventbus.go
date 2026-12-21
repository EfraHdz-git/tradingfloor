// Package eventbus publishes the outbox to Pub/Sub and consumes events pushed
// back (spec §17). Pub/Sub's BigQuery subscription archives every event; the
// push subscription feeds Consume, which is idempotent (a redelivery does
// nothing) and whose failures go to the dead-letter topic after 5 attempts.
package eventbus

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"time"

	"golang.org/x/oauth2"
	"golang.org/x/oauth2/google"

	"github.com/EfraHdz-git/tradingbud/internal/store"
)

type Publisher struct {
	Store   *store.Store
	Topic   string // projects/P/topics/T
	BaseURL string // https://pubsub.googleapis.com, overridable in tests
	HTTP    *http.Client
}

func NewPublisher(ctx context.Context, st *store.Store, topic string) (*Publisher, error) {
	ts, err := google.DefaultTokenSource(ctx, "https://www.googleapis.com/auth/pubsub")
	if err != nil {
		return nil, err
	}
	hc := oauth2.NewClient(ctx, ts)
	hc.Timeout = 30 * time.Second
	return &Publisher{Store: st, Topic: topic, BaseURL: "https://pubsub.googleapis.com", HTTP: hc}, nil
}

// Flush publishes up to 500 pending events (called every minute).
func (p *Publisher) Flush(ctx context.Context) (int, error) {
	if p == nil {
		return 0, nil
	}
	sent := 0
	for i := 0; i < 5; i++ {
		evs, err := p.Store.PendingEvents(ctx, 100)
		if err != nil || len(evs) == 0 {
			return sent, err
		}
		type msg struct {
			Data       string            `json:"data"`
			Attributes map[string]string `json:"attributes"`
		}
		var body struct {
			Messages []msg `json:"messages"`
		}
		ids := make([]string, len(evs))
		for i, e := range evs {
			b, _ := json.Marshal(e)
			body.Messages = append(body.Messages, msg{Data: base64.StdEncoding.EncodeToString(b),
				Attributes: map[string]string{"type": e.Type, "event_id": e.ID, "aggregate_id": e.AggregateID}})
			ids[i] = e.ID
		}
		raw, _ := json.Marshal(body)
		req, _ := http.NewRequestWithContext(ctx, http.MethodPost, p.BaseURL+"/v1/"+p.Topic+":publish", bytes.NewReader(raw))
		req.Header.Set("Content-Type", "application/json")
		resp, err := p.HTTP.Do(req)
		if err != nil {
			_ = p.Store.MarkPublished(ctx, ids, err.Error())
			return sent, err
		}
		data, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<16))
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			e := fmt.Errorf("pubsub publish: HTTP %d: %s", resp.StatusCode, data)
			_ = p.Store.MarkPublished(ctx, ids, e.Error())
			return sent, e
		}
		if err := p.Store.MarkPublished(ctx, ids, ""); err != nil {
			return sent, err
		}
		sent += len(ids)
	}
	return sent, nil
}

// Handler is one event type's consumer.
type Handler func(ctx context.Context, e store.OutboxEvent) error

// Consumer receives Pub/Sub push deliveries (authenticated by a token in the
// push URL) and runs each type's handler once per event.
type Consumer struct {
	Store    *store.Store
	Token    string
	Handlers map[string]Handler
	Log      *slog.Logger
}

func (c *Consumer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if c.Token == "" || subtle.ConstantTimeCompare([]byte(r.URL.Query().Get("token")), []byte(c.Token)) != 1 {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	var push struct {
		Message struct {
			Data       string            `json:"data"`
			Attributes map[string]string `json:"attributes"`
			MessageID  string            `json:"messageId"`
		} `json:"message"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&push); err != nil {
		http.Error(w, "bad push", http.StatusBadRequest)
		return
	}
	raw, err := base64.StdEncoding.DecodeString(push.Message.Data)
	var e store.OutboxEvent
	if err != nil || json.Unmarshal(raw, &e) != nil || e.ID == "" {
		w.WriteHeader(http.StatusNoContent) // unreadable: acknowledge, nothing to do
		return
	}
	h, ok := c.Handlers[e.Type]
	if !ok {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	first, err := c.Store.FirstDelivery(r.Context(), "push", e.ID)
	if err != nil {
		http.Error(w, "retry", http.StatusServiceUnavailable)
		return
	}
	if !first {
		w.WriteHeader(http.StatusNoContent) // redelivery: already handled
		return
	}
	if err := h(r.Context(), e); err != nil {
		// Undo the record so Pub/Sub's retry runs the handler again; after 5
		// failed attempts the event goes to the dead-letter topic.
		_, _ = c.Store.ExecSQL(r.Context(), `DELETE FROM processed_events WHERE event_id = ?`, "push:"+e.ID)
		if c.Log != nil {
			c.Log.Warn("event consumer", "type", e.Type, "event", e.ID, "err", err)
		}
		http.Error(w, "retry", http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
