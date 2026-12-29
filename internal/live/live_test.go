package live

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/EfraHdz-git/tradingbud/internal/capital"
	"github.com/EfraHdz-git/tradingbud/internal/store"
)

func TestHubPublicAndOwner(t *testing.T) {
	h := NewHub()
	pub, cancelPub := h.Subscribe(false)
	defer cancelPub()
	own, cancelOwn := h.Subscribe(true)
	defer cancelOwn()
	h.Publish(Event{Type: "account", Data: 1})
	h.Publish(Event{Type: "round.started", Public: true, Data: 2})
	if e := <-own; e.Type != "account" {
		t.Fatalf("owner first event %s", e.Type)
	}
	if e := <-own; e.Type != "round.started" {
		t.Fatalf("owner second event %s", e.Type)
	}
	if e := <-pub; e.Type != "round.started" {
		t.Fatalf("public saw %s (money must stay private)", e.Type)
	}
	select {
	case e := <-pub:
		t.Fatalf("public got an extra event %s", e.Type)
	default:
	}
	// A new owner page starts from the last account state; a public one doesn't get it.
	late, c := h.Subscribe(true)
	defer c()
	if e := <-late; e.Type != "account" {
		t.Fatalf("late owner didn't get the current account: %s", e.Type)
	}
	latePub, c2 := h.Subscribe(false)
	defer c2()
	select {
	case e := <-latePub:
		t.Fatalf("late public page got %s", e.Type)
	default:
	}
}

func TestAccountCacheCoalescesAndKeepsLastGood(t *testing.T) {
	var calls atomic.Int32
	fail := atomic.Bool{}
	h := NewHub()
	ch, cancel := h.Subscribe(true)
	defer cancel()
	c := &AccountCache{Hub: h, Fast: time.Hour, Slow: time.Hour, MinGap: 50 * time.Millisecond,
		Fetch: func(context.Context) (capital.Account, []capital.Position, error) {
			calls.Add(1)
			if fail.Load() {
				return capital.Account{}, nil, errors.New("broker down")
			}
			// as Capital.com reports it: balance = deposit + open profit/loss
			return capital.Account{Currency: "MXN", Balance: 1625.5, Deposit: 1600, ProfitLoss: 25.5, Available: 1200},
				[]capital.Position{{DealID: "d1", Epic: "GOLD", UPL: 25.5}}, nil
		}}
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	go c.Run(ctx)
	e := <-ch
	a := e.Data.(Account)
	// The account value is Capital.com's balance (not balance plus open P&L again); the cash balance is the deposit.
	if a.Equity != 1625.5 || a.Balance != 1600 || a.Margin != 425.5 || a.Positions[0].PnLCurrency != "MXN" {
		t.Fatalf("snapshot %+v", a)
	}
	// Many invalidations in a burst cause at most a couple of reads.
	for i := 0; i < 20; i++ {
		c.Invalidate()
	}
	time.Sleep(200 * time.Millisecond)
	if n := calls.Load(); n > 3 {
		t.Fatalf("invalidations were not coalesced: %d reads", n)
	}
	// A failed read keeps the last good numbers and flags them.
	fail.Store(true)
	c.Invalidate()
	time.Sleep(150 * time.Millisecond)
	if g := c.Get(); g.Balance != 1600 || g.Error == "" {
		t.Fatalf("after a failure: %+v", g)
	}
}

func TestFromStoreKeepsMoneyPrivate(t *testing.T) {
	ev := store.OutboxEvent{Type: store.EvPositionOpened, AggregateID: "r1",
		Payload: []byte(`{"epic":"GOLD","team":"gemini","size":1,"entry":2650,"risk_pct":3}`)}
	out, refresh := FromStore(ev)
	if !refresh || len(out) != 1 || !out[0].Public {
		t.Fatalf("opened: %+v %v", out, refresh)
	}
	d := out[0].Data.(map[string]any)
	if _, ok := d["size"]; ok || d["epic"] != "GOLD" || d["team"] != "gemini" {
		t.Fatalf("public position event leaks money: %v", d)
	}
	closed, _ := FromStore(store.OutboxEvent{Type: store.EvPositionClosed, Payload: []byte(`{"epic":"GOLD","team":"gemini","pnl":-120,"r":-1}`)})
	if c := closed[0].Data.(map[string]any); c["outcome"] != "loss" || c["pnl"] != nil {
		t.Fatalf("closed: %v", c)
	}
	exec, refresh := FromStore(store.OutboxEvent{Type: store.EvExecutionCompleted, Payload: []byte(`{"size":1}`)})
	if !refresh || len(exec) != 1 || exec[0].Public {
		t.Fatalf("execution events are owner-only: %+v", exec)
	}
}
