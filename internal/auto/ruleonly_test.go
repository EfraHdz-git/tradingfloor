package auto

import (
	"context"
	"testing"
	"time"

	"github.com/EfraHdz-git/tradingbud/internal/ai"
	"github.com/EfraHdz-git/tradingbud/internal/store"
)

// With no risk-per-trade limit the owner's size is used as it is, even
// when its loss at the stop is large; the daily limit never shrinks it and
// only stops new trades once today's realized loss reaches it.
func TestOwnerSizesAsTheyAre(t *testing.T) {
	b := newRiskBroker()
	b.acct.Balance, b.acct.Available = 6000, 6000
	pol := DefaultPolicy()
	pol.MaxRiskPerTradePct, pol.MaxMarginPct, pol.MaxAggregateRiskPct, pol.MaxCorrelatedRiskPct = 0, 0, 0, 0
	pol.InstrumentSizes = map[string]float64{"GOLD": 2}
	// A 40-point stop: 2 units risk 1440 MXN (24% of the balance), over the 5% daily limit: still size 2.
	v := eval(t, b, pol, Proposal{Epic: "GOLD", Direction: "BUY", Entry: 2650, Stop: 2610, Target: 2730}, 0)
	if !v.Allowed || v.Size != 2 || v.SizedForDay {
		t.Fatalf("want the owner's size 2, got %v %v %v", v.Size, v.Reasons, v.ExceptionMsg)
	}
	// Today's realized loss is past 5% of 6000: no new trade, no passkey request.
	v = eval(t, b, pol, Proposal{Epic: "GOLD", Direction: "BUY", Entry: 2650, Stop: 2640, Target: 2670}, -301)
	if v.Allowed || len(v.Exceptions) != 0 {
		t.Fatalf("the daily limit stops new trades for the day: %+v", v)
	}
	pol.InstrumentSizes = map[string]float64{}
	if v = eval(t, b, pol, Proposal{Epic: "GOLD", Direction: "BUY", Entry: 2650, Stop: 2640, Target: 2670}, 0); v.Allowed {
		t.Fatal("no size set: no trade")
	}
}

// Rule-only mode: no AI team runs, the rule's idea goes live at the owner's
// size, and the shadow manager gets a paper copy of it.
func TestRuleOnlyRoundTradesTheRuleAtTheOwnersSize(t *testing.T) {
	ctx := context.Background()
	x, eb := newExec(t)
	st := x.Store
	code, _ := st.CreateInvite(ctx, "", "owner", "", time.Hour, 1)
	user, _ := st.RedeemInvite(ctx, code, "", "Owner")
	b := &seasonBroker{execBroker: *eb}
	e := &Engine{Store: st, Brokers: oneBroker{b}, Pub: &pubs{},
		AI: ai.NewGateway(&scripted{name: "google"}, &scripted{name: "openai"}, &scripted{name: "anthropic"}), Exec: x}
	l := DefaultLineup()
	l.Structure = 3
	_ = st.PutSetting(ctx, user.ID, "autopilot_lineup", l)
	pol := testPolicy()
	pol.MaxRiskPerTradePct = 0
	pol.InstrumentSizes = map[string]float64{"GOLD": 0.3}
	season := Season{Number: 2, StartedAt: time.Now().Add(-time.Hour)}
	r, err := e.RunRound(ctx, user.ID, b, pol, State{Mode: ModeLive}, l, season,
		Hit{Epic: "GOLD", Reason: "broke the hourly high", Trigger: "screener", Direction: "BUY"})
	if err != nil {
		t.Fatal(err)
	}
	if r.WinnerTeam != BaselineRule || r.LiveStatus != "open" || b.lastOrder.Size != 0.3 {
		t.Fatalf("rule live at the owner's size: winner %q live %s %q size %v", r.WinnerTeam, r.LiveStatus, r.LiveNote, b.lastOrder.Size)
	}
	if decs, _ := st.Decisions(ctx, user.ID, time.Time{}, 100); len(decs) != 0 {
		t.Fatalf("rule-only rounds make no AI call, got %d", len(decs))
	}
	copies, _ := st.Proposals(ctx, store.ProposalFilter{RoundID: r.ID, Kind: store.KindRuleManaged})
	if len(copies) != 1 || copies[0].Team != BaselineRule {
		t.Fatalf("the shadow manager's copy: %+v", copies)
	}
	sc, err := e.ShadowManager(ctx, user.ID)
	if err != nil || sc.Pairs != 0 || len(sc.Actions) != 6 {
		t.Fatalf("shadow score %+v %v", sc, err)
	}
}

// The passkey approval switches the lineup to rule-only, removes the
// risk-per-trade limit and opens trading to all market hours.
func TestApproveRuleOnly(t *testing.T) {
	ctx := context.Background()
	x, _ := newExec(t)
	st := x.Store
	code, _ := st.CreateInvite(ctx, "", "owner", "", time.Hour, 1)
	user, _ := st.RedeemInvite(ctx, code, "", "Owner")
	e := &Engine{Store: st, Pub: &pubs{}}
	if _, err := e.ApproveRuleOnly(ctx, user.ID, nil); err != nil {
		t.Fatal(err)
	}
	pol, _ := loadPolicy(ctx, st, user.ID)
	if !loadLineup(ctx, st, user.ID).RuleOnly() || pol.MaxRiskPerTradePct != 0 || pol.EntryWindowStart != "" || pol.EntryWindowEnd != "" {
		t.Fatalf("after approval: rule-only %v, policy %+v", loadLineup(ctx, st, user.ID).RuleOnly(), pol)
	}
	monday := time.Date(2026, 12, 28, 16, 0, 0, 0, time.UTC)    // 10:00 Mexico City
	afternoon := time.Date(2026, 12, 28, 21, 0, 0, 0, time.UTC) // 15:00 Mexico City, outside the old 22:00-11:00 window
	if !pol.InEntryWindow(monday) || !pol.InEntryWindow(afternoon) {
		t.Fatal("all broker hours are open")
	}
}

// The rule opens at most one live trade per market and direction per day;
// a second signal in the same direction stays on paper, the other direction trades.
func TestRuleTradesAMarketOncePerDay(t *testing.T) {
	ctx := context.Background()
	x, eb := newExec(t)
	st := x.Store
	code, _ := st.CreateInvite(ctx, "", "owner", "", time.Hour, 1)
	user, _ := st.RedeemInvite(ctx, code, "", "Owner")
	b := &seasonBroker{execBroker: *eb}
	e := &Engine{Store: st, Brokers: oneBroker{b}, Pub: &pubs{}, AI: ai.NewGateway(), Exec: x}
	l := DefaultLineup()
	l.Structure = 3
	_ = st.PutSetting(ctx, user.ID, "autopilot_lineup", l)
	pol := testPolicy()
	pol.MaxRiskPerTradePct, pol.OneRuleTradePerMarketDay = 0, true
	pol.MaxAggregateRiskPct, pol.MaxCorrelatedRiskPct, pol.MaxMarginPct = 0, 0, 0
	pol.InstrumentSizes = map[string]float64{"GOLD": 0.3}
	season := Season{Number: 2, StartedAt: time.Now().Add(-time.Hour)}
	hit := Hit{Epic: "GOLD", Reason: "broke the hourly high", Trigger: "screener", Direction: "BUY"}
	r1, err := e.RunRound(ctx, user.ID, b, pol, State{Mode: ModeLive}, l, season, hit)
	if err != nil || r1.LiveStatus != "open" {
		t.Fatalf("first GOLD trade: %v %s %q", err, r1.LiveStatus, r1.LiveNote)
	}
	r2, err := e.RunRound(ctx, user.ID, b, pol, State{Mode: ModeLive}, l, season, hit)
	if err != nil || r2.LiveStatus != "skipped" || b.opens != 1 {
		t.Fatalf("a second GOLD buy the same day must stay on paper: %v %s %q opens %d", err, r2.LiveStatus, r2.LiveNote, b.opens)
	}
	hit.Direction = "SELL"
	if r3, err := e.RunRound(ctx, user.ID, b, pol, State{Mode: ModeLive}, l, season, hit); err != nil || r3.LiveStatus != "open" || b.opens != 2 {
		t.Fatalf("the other direction is allowed: %v %s %q opens %d", err, r3.LiveStatus, r3.LiveNote, b.opens)
	}
	props, _ := st.Proposals(ctx, store.ProposalFilter{RoundID: r2.ID, Kind: store.KindRule})
	if len(props) != 1 || props[0].PaperStatus == "none" {
		t.Fatalf("its paper trade still runs: %+v", props)
	}
}

// The screener names the setup that chose the direction.
func TestScreenNamesTheSetup(t *testing.T) {
	base := marketView{Epic: "GOLD", ATR15: 2, ATRH: 10, SwingHi: 2660, SwingLo: 2640, LastRange: 1, LastDir: 1}
	cases := map[string]struct {
		bid        float64
		dir, setup string
	}{
		"broke the high": {2662, "BUY", SetupBreakoutUp},
		"broke the low":  {2638, "SELL", SetupBreakoutDown},
		"near the high":  {2658, "SELL", SetupBounceHigh},
		"near the low":   {2642, "BUY", SetupBounceLow},
	}
	for name, c := range cases {
		v := base
		v.Bid, v.Offer = c.bid, c.bid+0.2
		h, ok := screen(&v)
		if !ok || h.Direction != c.dir || h.Setup != c.setup {
			t.Errorf("%s: %+v", name, h)
		}
	}
	v := base
	v.Bid, v.Offer, v.LastRange, v.LastDir = 2650, 2650.2, 4, -1
	if h, ok := screen(&v); !ok || h.Setup != SetupExpansion || h.Direction != "SELL" {
		t.Errorf("expansion: %+v", h)
	}
}

// A paper-only setup (a bounce off the swing low) stays on paper; its record
// names the setup.
func TestPaperOnlySetupStaysOnPaper(t *testing.T) {
	ctx := context.Background()
	x, eb := newExec(t)
	st := x.Store
	code, _ := st.CreateInvite(ctx, "", "owner", "", time.Hour, 1)
	user, _ := st.RedeemInvite(ctx, code, "", "Owner")
	b := &seasonBroker{execBroker: *eb}
	e := &Engine{Store: st, Brokers: oneBroker{b}, Pub: &pubs{}, AI: ai.NewGateway(), Exec: x}
	l := DefaultLineup()
	l.Structure = 3
	_ = st.PutSetting(ctx, user.ID, "autopilot_lineup", l)
	pol := testPolicy()
	pol.MaxRiskPerTradePct, pol.MaxAggregateRiskPct, pol.MaxCorrelatedRiskPct, pol.MaxMarginPct = 0, 0, 0, 0
	pol.InstrumentSizes = map[string]float64{"GOLD": 0.3}
	pol.RulePaperOnlySetups = []string{SetupBounceLow, SetupExpansion}
	season := Season{Number: 2, StartedAt: time.Now().Add(-time.Hour)}
	r, err := e.RunRound(ctx, user.ID, b, pol, State{Mode: ModeLive}, l, season,
		Hit{Epic: "GOLD", Reason: "testing the hourly swing low 2640", Trigger: "screener", Direction: "BUY", Setup: SetupBounceLow})
	if err != nil || r.LiveStatus != "skipped" || b.opens != 0 {
		t.Fatalf("paper-only setup: %v %s %q opens %d", err, r.LiveStatus, r.LiveNote, b.opens)
	}
	props, _ := st.Proposals(ctx, store.ProposalFilter{RoundID: r.ID, Kind: store.KindRule})
	if len(props) != 1 || props[0].PaperStatus == "none" || props[0].Thesis != "Bounce off the hourly swing low: testing the hourly swing low 2640" {
		t.Fatalf("rule record: %+v", props)
	}
	r2, err := e.RunRound(ctx, user.ID, b, pol, State{Mode: ModeLive}, l, season,
		Hit{Epic: "GOLD", Reason: "broke the hourly swing high 2660", Trigger: "screener", Direction: "BUY", Setup: SetupBreakoutUp})
	if err != nil || r2.LiveStatus != "open" {
		t.Fatalf("a breakout trades live: %v %s %q", err, r2.LiveStatus, r2.LiveNote)
	}
}
