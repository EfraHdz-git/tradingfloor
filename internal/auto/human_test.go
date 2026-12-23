package auto

import (
	"context"
	"testing"
	"time"

	"github.com/EfraHdz-git/tradingbud/internal/capital"
	"github.com/EfraHdz-git/tradingbud/internal/store"
)

type humanBroker struct {
	riskBroker
	acts []capital.Activity
	txs  []capital.Transaction
}

func (b *humanBroker) Activity(ctx context.Context, from, to time.Time) ([]capital.Activity, error) {
	var out []capital.Activity
	for _, a := range b.acts {
		t := parseUTC(a.DateUTC, time.Time{})
		if !t.Before(from) && t.Before(to) {
			out = append(out, a)
		}
	}
	return out, nil
}
func (b *humanBroker) Transactions(ctx context.Context, from, to time.Time) ([]capital.Transaction, error) {
	var out []capital.Transaction
	for _, t := range b.txs {
		at := parseUTC(t.Date, time.Time{})
		if !at.Before(from) && at.Before(to) {
			out = append(out, t)
		}
	}
	return out, nil
}

func fp(v float64) *float64 { return &v }

func TestReconcileHuman(t *testing.T) {
	ctx := context.Background()
	x, _ := newExec(t)
	st := x.Store
	code, _ := st.CreateInvite(ctx, "", "owner", "", time.Hour, 1)
	user, err := st.RedeemInvite(ctx, code, "", "Owner")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	at := func(h int) string { return now.Add(time.Duration(-h) * time.Hour).Format("2006-01-02T15:04:05.000") }
	b := &humanBroker{riskBroker: *newRiskBroker()}
	closing := map[string]any{"details": map[string]any{"openPrice": 1.0}}
	// As Capital.com sent today's trades: POSITION entries for the opening and
	// the close (the close carries openPrice), stop/target edits, working orders.
	b.acts = []capital.Activity{
		{DateUTC: at(10), Epic: "NATURALGAS", DealID: "ng1", Source: "USER", Type: "POSITION", Status: "ACCEPTED",
			Direction: "SELL", Size: 1000, Level: 3.163},
		{DateUTC: at(10), Epic: "NATURALGAS", DealID: "ng1o", Source: "USER", Type: "WORKING_ORDER", Status: "EXECUTED",
			Direction: "SELL", Size: 1000},
		{DateUTC: at(9), Epic: "NATURALGAS", DealID: "ng1", Source: "USER", Type: "EDIT_STOP_AND_LIMIT", Status: "ACCEPTED",
			Direction: "SELL", Size: 1000, Level: 3.163, Stop: fp(3.1855)},
		{DateUTC: at(8), Epic: "NATURALGAS", DealID: "ng1", Source: "USER", Type: "POSITION", Status: "ACCEPTED",
			Direction: "BUY", Size: 1000, Level: 3.154, Stop: fp(3.1855), Raw: closing},
		// USD/JPY with no stop, closed by its target.
		{DateUTC: at(7), Epic: "USDJPY", DealID: "uj1", Source: "USER", Type: "POSITION", Status: "ACCEPTED",
			Direction: "BUY", Size: 5000, Level: 161.686},
		{DateUTC: at(6), Epic: "USDJPY", DealID: "uj1", Source: "TP", Type: "POSITION", Status: "ACCEPTED",
			Direction: "SELL", Size: 5000, Level: 161.787, Raw: closing},
		// The autopilot's own trade: never a human one.
		{DateUTC: at(5), Epic: "GOLD", DealID: "ap1", Source: "USER", Type: "POSITION", Status: "ACCEPTED",
			Direction: "BUY", Size: 0.1, Level: 2650},
	}
	b.txs = []capital.Transaction{
		{Date: at(8), Type: "TRADE", DealID: "ng1", Amount: 177.35, Currency: "MXN"},
		{Date: at(6), Type: "TRADE", DealID: "uj1", Amount: 61.52, Currency: "MXN"},
	}
	if err := st.SaveRound(ctx, &store.Round{UserID: user.ID, Epic: "GOLD", Status: "done", LiveStatus: "open",
		LiveDealID: "ap1", Labels: map[string]string{}}); err != nil {
		t.Fatal(err)
	}
	e := &Engine{Store: st, Brokers: oneBroker{b}}
	rep, err := e.reconcileHuman(ctx, user.ID, b)
	if err != nil {
		t.Fatal(err)
	}
	if rep.New != 2 || rep.Closed != 2 {
		t.Fatalf("want 2 new closed human trades, got %+v", rep)
	}
	ng, err := st.HumanTradeByDeal(ctx, user.ID, "ng1")
	if err != nil {
		t.Fatal(err)
	}
	if ng.Channel != store.ChannelUnclassified || ng.Origin != "broker" || ng.Size != 1000 || ng.Stop != 3.1855 ||
		ng.PnL == nil || *ng.PnL != 177.35 || ng.R == nil || *ng.R != 0.4 || len(ng.Events) != 3 ||
		ng.Compliance["stop_set_after_minutes"] != 60.0 || ng.Exit != 3.154 {
		t.Fatalf("natural gas: %+v", ng)
	}
	if _, err := st.HumanTradeByDeal(ctx, user.ID, "ap1"); err == nil {
		t.Fatal("the autopilot's trade was recorded as human")
	}
	uj, _ := st.HumanTradeByDeal(ctx, user.ID, "uj1")
	if uj.R != nil || uj.Compliance["compliant"] != false || uj.Events[len(uj.Events)-1].By != "take profit" {
		t.Fatalf("usd/jpy: %+v", uj)
	}
	// Again: nothing new, nothing duplicated.
	if rep, _ = e.reconcileHuman(ctx, user.ID, b); rep.New != 0 || rep.Updated != 2 {
		t.Fatalf("second pass: %+v", rep)
	}
	if ng, _ = st.HumanTradeByDeal(ctx, user.ID, "ng1"); len(ng.Events) != 3 {
		t.Fatalf("events duplicated: %+v", ng.Events)
	}
	if _, err := e.AnnotateHuman(ctx, user.ID, "ng1", "accidental sizing error: meant a smaller size"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.ClassifyHuman(ctx, user.ID, "ng1", store.ChannelManual, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := e.ClassifyHuman(ctx, user.ID, "uj1", store.ChannelAIAssisted, ""); err == nil {
		t.Fatal("AI-assisted without a round was accepted")
	}
	board, err := e.HumanBoard(ctx, user.ID, now.Add(-30*24*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if board.All.Closed != 2 || board.All.Money != 238.87 || *board.All.WinRate != 1 || board.All.CumR != 0.4 ||
		len(board.Channels) != 2 || *board.All.Compliance != 0 {
		t.Fatalf("board: %+v", board.All)
	}
	// 1,000 units risked about 355 MXN at the stop: above the per-trade limit.
	if v, _ := ng.Compliance["violations"].([]any); len(v) != 1 || v[0] != "risk above the per-trade limit" {
		t.Fatalf("natural gas compliance: %+v", ng.Compliance)
	}
	if ng, _ = st.HumanTradeByDeal(ctx, user.ID, "ng1"); len(ng.Notes) != 1 || ng.Channel != store.ChannelManual {
		t.Fatalf("annotate/classify: %+v", ng)
	}
}

// On a holiday the broker reports every market shut: the pass spends nothing.
func TestPlanSkipsHoliday(t *testing.T) {
	ctx := context.Background()
	x, _ := newExec(t)
	st := x.Store
	code, _ := st.CreateInvite(ctx, "", "owner", "", time.Hour, 1)
	user, err := st.RedeemInvite(ctx, code, "", "Owner")
	if err != nil {
		t.Fatal(err)
	}
	b := &humanBroker{riskBroker: *newRiskBroker()}
	for _, m := range DefaultMarkets {
		b.quotes[m] = &capital.Quote{Bid: 1, Offer: 1.01, MarketStatus: "CLOSED"}
	}
	if err := st.PutSetting(ctx, user.ID, "autopilot_state", State{Mode: ModePaper}); err != nil {
		t.Fatal(err)
	}
	christmas := time.Date(2026, 12, 25, 15, 0, 0, 0, time.UTC) // a Friday, inside the weekly broker hours
	e := &Engine{Store: st, Brokers: oneBroker{b}, Now: func() time.Time { return christmas }}
	rep, err := e.Plan(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Skipped != "markets closed (holiday)" || len(rep.Picked) != 0 {
		t.Fatalf("want the holiday skip, got %+v", rep)
	}
	if !openMarketsOpen(ctx, b) {
		t.Fatal("a market reopening was not seen")
	}
}

func openMarketsOpen(ctx context.Context, b *humanBroker) bool {
	b.quotes["GOLD"] = &capital.Quote{Bid: 2650, Offer: 2650.3, MarketStatus: "TRADEABLE"}
	got := openMarkets(ctx, b, DefaultMarkets)
	return len(got) == 1 && got[0] == "GOLD"
}
