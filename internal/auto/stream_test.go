package auto

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/EfraHdz-git/tradingbud/internal/brokers"
	"github.com/coder/websocket"
)

type fakeStreamer struct{ url string }

func (f fakeStreamer) StreamSession(context.Context) (string, string, error) {
	return "cst", "sec", nil
}
func (f fakeStreamer) RenewStreamSession(context.Context) error { return nil }
func (f fakeStreamer) StreamURL() string                        { return f.url }

type streamBrokers struct{ s fakeStreamer }

func (b streamBrokers) For(context.Context, string) (brokers.Client, error) { return nil, nil }
func (b streamBrokers) Streamer(context.Context, string) (brokers.Streamer, error) {
	return b.s, nil
}

// A watched market is subscribed on Capital's stream (with the session's
// tokens in the message) and its quotes reach the listener.
func TestPriceStream(t *testing.T) {
	got := make(chan map[string]any, 4)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer c.CloseNow()
		ctx := r.Context()
		for {
			_, b, err := c.Read(ctx)
			if err != nil {
				return
			}
			var m map[string]any
			_ = json.Unmarshal(b, &m)
			got <- m
			if m["destination"] == "marketData.subscribe" {
				q := `{"status":"OK","destination":"quote","payload":{"epic":"GOLD","product":"CFD","bid":2000.5,"bidQty":1,"ofr":2001.5,"ofrQty":1,"timestamp":1798700000000}}`
				_ = c.Write(ctx, websocket.MessageText, []byte(q))
			}
		}
	}))
	defer srv.Close()
	e := &Engine{Brokers: streamBrokers{fakeStreamer{url: "ws" + strings.TrimPrefix(srv.URL, "http")}}}
	ch, cancel, err := e.WatchPrices("u1", "GOLD")
	if err != nil {
		t.Fatal(err)
	}
	defer cancel()
	select {
	case m := <-got:
		p, _ := m["payload"].(map[string]any)
		if m["destination"] != "marketData.subscribe" || m["cst"] != "cst" || m["securityToken"] != "sec" || p == nil {
			t.Fatalf("subscribe message %v", m)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no subscribe")
	}
	select {
	case tk := <-ch:
		if tk.Epic != "GOLD" || tk.Bid != 2000.5 || tk.Ofr != 2001.5 || tk.T.IsZero() {
			t.Fatalf("tick %+v", tk)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no tick")
	}
}
