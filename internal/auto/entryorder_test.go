package auto

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/EfraHdz-git/tradingbud/internal/ai"
	"github.com/EfraHdz-git/tradingbud/internal/capital"
	"github.com/EfraHdz-git/tradingbud/internal/store"
)

// A candle_close entry order waits for a completed candle (never the forming
// one) that closed beyond its level after the order was placed, and still
// needs the price inside its entry range; a price order is unchanged.
func TestEntryOrderCandleCloseTrigger(t *testing.T) {
	ctx := context.Background()
	x, eb := newExec(t)
	st := x.Store
	code, _ := st.CreateInvite(ctx, "", "owner", "", time.Hour, 1)
	user, _ := st.RedeemInvite(ctx, code, "", "Owner")
	b := &seasonBroker{execBroker: *eb, byRes: map[string][]capital.Candle{}}
	e := &Engine{Store: st, Brokers: oneBroker{b}, AI: ai.NewGateway(), Exec: x, Pub: &pubs{}}
	base := time.Date(2026, 12, 29, 15, 2, 0, 0, time.UTC) // broker hours
	now := base
	e.Now = func() time.Time { return now }
	st.SetClock(func() time.Time { return now }) // the order's creation time on the same clock
	l := DefaultLineup()
	l.Structure = 2
	_ = st.PutSetting(ctx, user.ID, "autopilot_lineup", l)
	_ = st.PutSetting(ctx, user.ID, "autopilot_state", State{Mode: ModeLive})
	_ = st.PutSetting(ctx, user.ID, "autopilot_policy", testPolicy())
	_ = st.PutSetting(ctx, user.ID, "autopilot_season", Season{Number: 2, StartedAt: base.Add(-time.Hour)})

	if _, err := e.ProposeTrade(ctx, user.ID, ProposalInput{Epic: "GOLD", Direction: "BUY", EntryMin: 2640, EntryMax: 2652,
		Stop: 2630, Target: 2680, Rationale: "breakout", Size: 0.3,
		Trigger: &store.EntryTrigger{Kind: "candle_close", Timeframe: "3m", Level: 2650}}); err == nil {
		t.Fatal("a 3m timeframe must be refused")
	}
	c, err := e.ProposeTrade(ctx, user.ID, ProposalInput{Epic: "GOLD", Direction: "BUY", EntryMin: 2640, EntryMax: 2652,
		Stop: 2630, Target: 2680, Rationale: "breakout", Size: 0.3,
		Trigger: &store.EntryTrigger{Kind: "candle_close", Timeframe: "15m", Level: 2650}})
	if err != nil {
		t.Fatal(err)
	}
	c, _ = st.Candidate(ctx, c.ID)
	if c.Trigger == nil || c.Trigger.Side != "above" || !strings.Contains(c.LastReason, "15m candle to close above 2650") {
		t.Fatalf("stored trigger %+v note %q", c.Trigger, c.LastReason)
	}
	// The price is in range; the 15:00 candle is still forming with a close above 2650: no order.
	b.markets["GOLD"].Bid, b.markets["GOLD"].Offer = 2651, 2651.3
	b.quotes["GOLD"].Bid, b.quotes["GOLD"].Offer = 2651, 2651.3
	b.byRes["MINUTE_15"] = []capital.Candle{
		{Time: base.Add(-17 * time.Minute), Close: 2645},
		{Time: base.Add(-2 * time.Minute), Close: 2651}, // forming (ends 15:15)
	}
	now = base.Add(time.Minute)
	if rep := e.ProcessCandidates(ctx); rep.Executed != 0 || b.opens != 0 {
		t.Fatalf("fired on the forming candle: %+v opens %d", rep, b.opens)
	}
	// 15:16: that candle completed with a close above 2650, but the price has left the range.
	now = base.Add(14 * time.Minute)
	b.markets["GOLD"].Bid, b.markets["GOLD"].Offer = 2655, 2655.3
	if rep := e.ProcessCandidates(ctx); rep.Executed != 0 || b.opens != 0 {
		t.Fatalf("fired out of the entry range: %+v opens %d", rep, b.opens)
	}
	// Back in range: the order goes out at ChatGPT's size.
	now = base.Add(15 * time.Minute)
	b.markets["GOLD"].Bid, b.markets["GOLD"].Offer = 2651.5, 2651.8
	b.quotes["GOLD"].Bid, b.quotes["GOLD"].Offer = 2651.5, 2651.8
	if rep := e.ProcessCandidates(ctx); rep.Executed != 1 || b.opens != 1 || b.lastOrder.Size != 0.3 {
		t.Fatalf("candle-confirmed order: %+v opens %d size %v", rep, b.opens, b.lastOrder.Size)
	}
	c, _ = st.Candidate(ctx, c.ID)
	if c.Status != CandOpen {
		t.Fatalf("candidate %s %q", c.Status, c.LastReason)
	}
}

// A completed candle that closed beyond the level before the order existed
// does not trigger it.
func TestEntryOrderIgnoresCandlesBeforeTheOrder(t *testing.T) {
	ctx := context.Background()
	b := &seasonBroker{byRes: map[string][]capital.Candle{}}
	now := time.Date(2026, 12, 29, 15, 20, 0, 0, time.UTC)
	e := &Engine{Now: func() time.Time { return now }}
	c := &store.Candidate{Epic: "GOLD", CreatedAt: now.Add(-time.Minute),
		Trigger: &store.EntryTrigger{Kind: "candle_close", Timeframe: "15m", Side: "above", Level: 2650}}
	b.byRes["MINUTE_15"] = []capital.Candle{{Time: now.Add(-20 * time.Minute), Close: 2660}, {Time: now.Add(-5 * time.Minute), Close: 2661}}
	if ok, err := e.triggerFired(ctx, b, c, now); err != nil || ok {
		t.Fatalf("an old candle fired the order: %v %v", ok, err)
	}
	c.Trigger = nil
	if ok, _ := e.triggerFired(ctx, b, c, now); !ok {
		t.Fatal("a price order needs no candle")
	}
}
