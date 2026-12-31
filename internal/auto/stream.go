package auto

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/EfraHdz-git/tradingbud/internal/brokers"
	"github.com/coder/websocket"
)

// The live price stream (2026-12-31): Capital.com's WebSocket pushes quotes as
// they happen, without using the REST request limit the trading shares. One
// connection, opened while a chart is watching a market and closed a while
// after the last one stops; only the watched markets are subscribed. If it
// fails, the charts keep their 20-second refresh.

// Tick is one live quote.
type Tick struct {
	Epic string    `json:"epic"`
	Bid  float64   `json:"bid"`
	Ofr  float64   `json:"ofr"`
	T    time.Time `json:"t"`
}

// StreamSource gives the stream the account's session (the broker registry).
type StreamSource interface {
	Streamer(ctx context.Context, userID string) (brokers.Streamer, error)
}

type priceStream struct {
	mu      sync.Mutex
	subs    map[string]map[chan Tick]struct{} // market -> listeners
	running bool
	changed chan struct{}
}

const (
	streamPing   = 2 * time.Minute // Capital closes a connection idle for 5 minutes
	streamLinger = 2 * time.Minute // kept open this long after the last listener
	streamMax    = 40              // markets per subscription (Capital's limit)
)

// WatchPrices streams a market's live quotes until cancel is called.
func (e *Engine) WatchPrices(uid, epic string) (<-chan Tick, func(), error) {
	src, ok := e.Brokers.(StreamSource)
	if !ok {
		return nil, nil, errors.New("live prices aren't available")
	}
	ps := &e.prices
	ch := make(chan Tick, 16)
	ps.mu.Lock()
	if ps.subs == nil {
		ps.subs = map[string]map[chan Tick]struct{}{}
		ps.changed = make(chan struct{}, 1)
	}
	if ps.subs[epic] == nil {
		ps.subs[epic] = map[chan Tick]struct{}{}
	}
	ps.subs[epic][ch] = struct{}{}
	start := !ps.running
	ps.running = true
	ps.mu.Unlock()
	ps.poke()
	if start {
		go e.runStream(src, uid)
	}
	cancel := func() {
		ps.mu.Lock()
		delete(ps.subs[epic], ch)
		if len(ps.subs[epic]) == 0 {
			delete(ps.subs, epic)
		}
		ps.mu.Unlock()
		ps.poke()
	}
	return ch, cancel, nil
}

func (ps *priceStream) poke() {
	select {
	case ps.changed <- struct{}{}:
	default:
	}
}

func (ps *priceStream) wanted() []string {
	ps.mu.Lock()
	defer ps.mu.Unlock()
	var out []string
	for k := range ps.subs {
		out = append(out, k)
	}
	return out
}

func (ps *priceStream) send(t Tick) {
	ps.mu.Lock()
	defer ps.mu.Unlock()
	for ch := range ps.subs[t.Epic] {
		select {
		case ch <- t:
		default: // a slow listener misses a tick, never blocks the stream
		}
	}
}

// runStream keeps the connection up while anyone listens, reconnecting with
// a growing pause, and renewing the session when Capital revokes it.
func (e *Engine) runStream(src StreamSource, uid string) {
	ps := &e.prices
	backoff := 2 * time.Second
	idleSince := time.Time{}
	for {
		if len(ps.wanted()) == 0 {
			if idleSince.IsZero() {
				idleSince = time.Now()
			}
			if time.Since(idleSince) > streamLinger {
				ps.mu.Lock()
				if len(ps.subs) == 0 {
					ps.running = false
					ps.mu.Unlock()
					return
				}
				ps.mu.Unlock()
			}
			time.Sleep(2 * time.Second)
			continue
		}
		idleSince = time.Time{}
		err := e.streamOnce(src, uid)
		if e.Log != nil && err != nil {
			e.Log.Warn("price stream", "err", err)
		}
		time.Sleep(backoff)
		if backoff < 30*time.Second {
			backoff *= 2
		}
		if err == nil {
			backoff = 2 * time.Second
		}
	}
}

// streamOnce runs one connection until it ends or nobody listens any more.
func (e *Engine) streamOnce(src StreamSource, uid string) error {
	ps := &e.prices
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s, err := src.Streamer(ctx, uid)
	if err != nil {
		return err
	}
	cst, sec, err := s.StreamSession(ctx)
	if err != nil {
		return err
	}
	dctx, dcancel := context.WithTimeout(ctx, 15*time.Second)
	conn, _, err := websocket.Dial(dctx, s.StreamURL(), nil)
	dcancel()
	if err != nil {
		return err
	}
	defer conn.CloseNow()
	conn.SetReadLimit(1 << 20)
	seq := 0
	write := func(dest string, payload any) error {
		seq++
		m := map[string]any{"destination": dest, "correlationId": fmt.Sprint(seq), "cst": cst, "securityToken": sec}
		if payload != nil {
			m["payload"] = payload
		}
		b, _ := json.Marshal(m)
		wctx, wc := context.WithTimeout(ctx, 10*time.Second)
		defer wc()
		return conn.Write(wctx, websocket.MessageText, b)
	}
	subscribed := map[string]bool{}
	sync := func() error {
		want := ps.wanted()
		if len(want) > streamMax {
			want = want[:streamMax]
		}
		on := map[string]bool{}
		var add, drop []string
		for _, w := range want {
			on[w] = true
			if !subscribed[w] {
				add = append(add, w)
			}
		}
		for w := range subscribed {
			if !on[w] {
				drop = append(drop, w)
			}
		}
		if len(add) > 0 {
			if err := write("marketData.subscribe", map[string]any{"epics": add}); err != nil {
				return err
			}
		}
		if len(drop) > 0 {
			if err := write("marketData.unsubscribe", map[string]any{"epics": drop}); err != nil {
				return err
			}
		}
		subscribed = on
		return nil
	}
	if err := sync(); err != nil {
		return err
	}
	readErr := make(chan error, 1)
	go func() {
		for {
			_, b, err := conn.Read(ctx)
			if err != nil {
				readErr <- err
				return
			}
			var m struct {
				Destination string `json:"destination"`
				Payload     struct {
					Epic      string  `json:"epic"`
					Bid       float64 `json:"bid"`
					Ofr       float64 `json:"ofr"`
					Timestamp int64   `json:"timestamp"`
				} `json:"payload"`
			}
			if json.Unmarshal(b, &m) != nil || m.Destination != "quote" || m.Payload.Epic == "" {
				continue
			}
			ps.send(Tick{Epic: m.Payload.Epic, Bid: m.Payload.Bid, Ofr: m.Payload.Ofr, T: time.UnixMilli(m.Payload.Timestamp).UTC()})
		}
	}()
	ping := time.NewTicker(streamPing)
	defer ping.Stop()
	for {
		select {
		case err := <-readErr:
			if websocket.CloseStatus(err) == websocket.StatusPolicyViolation { // 1008: session revoked
				rctx, rc := context.WithTimeout(context.Background(), 20*time.Second)
				_ = s.RenewStreamSession(rctx)
				rc()
			}
			return err
		case <-ping.C:
			if err := write("ping", nil); err != nil {
				return err
			}
		case <-ps.changed:
			if len(ps.wanted()) == 0 {
				// Linger: keep the connection for a quick return to a chart.
				t := time.NewTimer(streamLinger)
				select {
				case <-t.C:
					if len(ps.wanted()) == 0 {
						conn.Close(websocket.StatusNormalClosure, "no listeners")
						return nil
					}
				case <-ps.changed:
					t.Stop()
				case err := <-readErr:
					t.Stop()
					return err
				}
			}
			if err := sync(); err != nil {
				return err
			}
		}
	}
}
