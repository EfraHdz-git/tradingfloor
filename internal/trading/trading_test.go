package trading

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/EfraHdz-git/tradingbud/internal/brokers"
	"github.com/EfraHdz-git/tradingbud/internal/capital"
	"github.com/EfraHdz-git/tradingbud/internal/events"
	"github.com/EfraHdz-git/tradingbud/internal/store"
	"github.com/EfraHdz-git/tradingbud/internal/store/storetest"
)

type fakeBroker struct {
	positions []capital.Position
	txs       []capital.Transaction
	opened    []capital.OrderRequest
	closed    []string
	updates   [][2]*float64
	trails    []float64
	balance   float64
}

func (f *fakeBroker) SetTrailing(_ context.Context, id string, d float64, profit *float64) (*capital.Confirmation, error) {
	f.trails = append(f.trails, d)
	for i := range f.positions {
		if f.positions[i].DealID == id {
			f.positions[i].Trailing, f.positions[i].TrailDist, f.positions[i].ProfitLevel = true, &d, profit
			lvl := f.positions[i].Offer + d
			if f.positions[i].Direction == "BUY" {
				lvl = f.positions[i].Bid - d
			}
			f.positions[i].StopLevel = &lvl
		}
	}
	return &capital.Confirmation{DealID: id, DealStatus: "ACCEPTED"}, nil
}

func (f *fakeBroker) Quote(_ context.Context, epic string) (*capital.Quote, error) {
	if epic == "USDMXN" {
		return &capital.Quote{Epic: epic, Bid: 19.9, Offer: 20.1}, nil
	}
	if epic == "NATURALGAS" {
		return &capital.Quote{Epic: epic, Bid: 3.15, Offer: 3.155}, nil
	}
	if epic == "USDJPY" {
		return &capital.Quote{Epic: epic, Bid: 149.9, Offer: 150.1}, nil
	}
	return nil, errors.New("unknown market")
}
func (f *fakeBroker) Candles(context.Context, string, string, int) ([]capital.Candle, error) {
	return nil, nil
}
func (f *fakeBroker) Accounts(context.Context) ([]capital.Account, error) {
	return []capital.Account{{ID: "a1", Currency: "MXN", Preferred: true, Balance: f.balance, Available: f.balance}}, nil
}
func (f *fakeBroker) Positions(context.Context) ([]capital.Position, error) { return f.positions, nil }
func (f *fakeBroker) CandlesRange(context.Context, string, string, time.Time, time.Time) ([]capital.Candle, error) {
	return nil, nil
}
func (f *fakeBroker) Transactions(context.Context, time.Time, time.Time) ([]capital.Transaction, error) {
	return f.txs, nil
}
func (f *fakeBroker) Market(_ context.Context, epic string) (*capital.MarketRules, error) {
	return &capital.MarketRules{Epic: epic, Name: "Natural Gas", Currency: "USD", MarginFactor: 10, MinDealSize: 100,
		MaxDealSize: 100000, MinSizeIncrement: 10, Bid: 3.15, Offer: 3.155, MarketStatus: "TRADEABLE", TrailingAllowed: true}, nil
}
func (f *fakeBroker) Open(_ context.Context, o capital.OrderRequest) (*capital.Confirmation, error) {
	f.opened = append(f.opened, o)
	return &capital.Confirmation{DealID: "D-new", DealStatus: "ACCEPTED", Level: 3.155, Size: o.Size}, nil
}
func (f *fakeBroker) Close(_ context.Context, id string) (*capital.Confirmation, error) {
	f.closed = append(f.closed, id)
	return &capital.Confirmation{DealID: id, DealStatus: "ACCEPTED", Level: 3.2}, nil
}
func (f *fakeBroker) UpdateLevels(_ context.Context, id string, stop, profit *float64) (*capital.Confirmation, error) {
	f.updates = append(f.updates, [2]*float64{stop, profit})
	for i := range f.positions {
		if f.positions[i].DealID == id {
			f.positions[i].StopLevel, f.positions[i].ProfitLevel = stop, profit
		}
	}
	return &capital.Confirmation{DealID: id, DealStatus: "ACCEPTED"}, nil
}

type src struct{ b *fakeBroker }

func (s src) For(context.Context, string) (brokers.Client, error) { return s.b, nil }

type sent struct{ msgs []events.Update }

func (s *sent) Publish(_ context.Context, _ string, u events.Update) int {
	s.msgs = append(s.msgs, u)
	return 1
}

func setup(t *testing.T) (*Service, *fakeBroker, *sent, string) {
	t.Helper()
	ctx := context.Background()
	st := storetest.Open(t)
	t.Cleanup(func() { st.Close() })
	code, _ := st.CreateInvite(ctx, "", "owner", "", time.Hour, 1)
	u, _ := st.RedeemInvite(ctx, code, "", "Owner")
	acc := &store.BrokerAccount{ID: store.NewBrokerAccountID(), UserID: u.ID, Broker: "capital", Environment: "demo", Sealed: "x"}
	if err := st.SaveBrokerAccount(ctx, acc); err != nil {
		t.Fatal(err)
	}
	fb := &fakeBroker{balance: 10000, positions: []capital.Position{{DealID: "D1", Epic: "NATURALGAS", Direction: "SELL",
		Size: 150, Level: 3.1505, Bid: 3.10, Offer: 3.105, Currency: "USD", ProfitLevel: ptr(2.9)}}}
	n := &sent{}
	s := New(st, src{fb}, n, "https://tb.example", slog.New(slog.NewTextHandler(io.Discard, nil)))
	return s, fb, n, u.ID
}

func ptr(f float64) *float64 { return &f }

func approve(t *testing.T, s *Service, uid, id string) (any, error) {
	t.Helper()
	a, err := s.store.ClaimApproval(context.Background(), id, uid)
	if err != nil {
		t.Fatal(err)
	}
	return s.Execute(context.Background(), a)
}

func TestPlaceTradeNeedsApprovalThenFills(t *testing.T) {
	s, fb, n, uid := setup(t)
	ctx := context.Background()
	p, err := s.RequestTrade(ctx, uid, "NATURALGAS", "long", 100, ptr(3.0), nil, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(fb.opened) != 0 {
		t.Fatal("order sent before approval")
	}
	if p.ApprovalURL != "https://tb.example/approve/"+p.ApprovalID || len(n.msgs) != 0 {
		t.Fatalf("pending: %+v %+v", p, n.msgs)
	}
	joined := strings.Join(p.Summary, "|")
	// 100 * 3.155 * 10% = 31.55 USD * 20 = 631 MXN margin; risk (3.155-3.0)*100*20 = 310 MXN.
	if !strings.Contains(joined, "631.00 MXN") || !strings.Contains(joined, "310.00 MXN") {
		t.Fatalf("summary: %s", joined)
	}
	res, err := approve(t, s, uid, p.ApprovalID)
	if err != nil || len(fb.opened) != 1 || fb.opened[0].Direction != "BUY" || *fb.opened[0].StopLevel != 3.0 {
		t.Fatalf("execute: %v %+v %+v", err, res, fb.opened)
	}
	if n, _ := s.store.TradesOpenedSince(ctx, uid, time.Now().Add(-time.Hour)); n != 1 {
		t.Fatalf("trades recorded = %d", n)
	}
}

func TestTradeValidationAndLimits(t *testing.T) {
	s, fb, _, uid := setup(t)
	ctx := context.Background()
	cases := []struct {
		name string
		do   func() error
		want string
	}{
		{"below min size", func() error { _, err := s.RequestTrade(ctx, uid, "NATURALGAS", "BUY", 50, nil, nil, false); return err }, "outside"},
		{"bad increment", func() error {
			_, err := s.RequestTrade(ctx, uid, "NATURALGAS", "BUY", 105, nil, nil, false)
			return err
		}, "multiple"},
		{"stop wrong side", func() error {
			_, err := s.RequestTrade(ctx, uid, "NATURALGAS", "SELL", 100, ptr(3.0), nil, false)
			return err
		}, "wrong side"},
		{"bad direction", func() error { _, err := s.RequestTrade(ctx, uid, "NATURALGAS", "UP", 100, nil, nil, false); return err }, "direction"},
		{"margin over limit", func() error {
			_, err := s.RequestTrade(ctx, uid, "NATURALGAS", "BUY", 10000, nil, nil, false)
			return err
		}, "margin"},
	}
	for _, c := range cases {
		if err := c.do(); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: got %v", c.name, err)
		}
	}
	// Daily loss: 5% of 10,000 = 500.
	fb.txs = []capital.Transaction{{Type: "TRADE", Amount: -450}, {Type: "SWAP", Amount: -60}}
	if _, err := s.RequestTrade(ctx, uid, "NATURALGAS", "BUY", 100, nil, nil, false); err == nil || !strings.Contains(err.Error(), "daily limit") {
		t.Errorf("daily loss: %v", err)
	}
	fb.txs = nil
	// Max open positions.
	_ = s.store.PutSetting(ctx, uid, "limits", Limits{MaxOpenPositions: 1})
	if _, err := s.RequestTrade(ctx, uid, "NATURALGAS", "BUY", 100, nil, nil, false); err == nil || !strings.Contains(err.Error(), "positions already open") {
		t.Errorf("max positions: %v", err)
	}
}

func TestHaltBlocksAtApprovalTime(t *testing.T) {
	s, fb, _, uid := setup(t)
	ctx := context.Background()
	p, err := s.RequestTrade(ctx, uid, "NATURALGAS", "BUY", 100, nil, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	stopReq, err := s.RequestStop(ctx, uid, "D1", ptr(3.3))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.HaltTrading(ctx, uid, "test"); err != nil {
		t.Fatal(err)
	}
	if _, err := approve(t, s, uid, p.ApprovalID); err == nil || len(fb.opened) != 0 {
		t.Fatalf("trade ran while halted: %v", err)
	}
	if _, err := approve(t, s, uid, stopReq.ApprovalID); err != nil {
		t.Fatalf("adding a stop should still work while halted: %v", err)
	}
	if _, err := s.RequestTrade(ctx, uid, "NATURALGAS", "BUY", 100, nil, nil, false); err == nil {
		t.Fatal("request accepted while halted")
	}
	r, _ := s.RequestResume(ctx, uid)
	if _, err := approve(t, s, uid, r.ApprovalID); err != nil {
		t.Fatal(err)
	}
	if h, _ := s.Halt(ctx, uid); h.Halted {
		t.Fatal("still halted")
	}
}

func TestStopKeepsTakeProfitAndValidatesSide(t *testing.T) {
	s, fb, _, uid := setup(t)
	ctx := context.Background()
	if _, err := s.RequestStop(ctx, uid, "D1", ptr(3.0)); err == nil {
		t.Fatal("stop below price on a short accepted")
	}
	p, err := s.RequestStop(ctx, uid, "D1", ptr(3.3))
	if err != nil {
		t.Fatal(err)
	}
	// Short 150 from 3.1505, stop 3.3: -22.425 USD, x20 = -448.50 MXN.
	if j := strings.Join(p.Summary, "|"); !strings.Contains(j, "-448.50 MXN (-22.42 USD)") {
		t.Fatalf("summary %s", j)
	}
	res, err := approve(t, s, uid, p.ApprovalID)
	if err != nil || len(fb.updates) != 1 || *fb.updates[0][0] != 3.3 || *fb.updates[0][1] != 2.9 {
		t.Fatalf("%v %+v", err, fb.updates)
	}
	if !strings.Contains(res.(Result).Message, "confirmed: stop 3.3") {
		t.Fatalf("message: %v", res)
	}
	r, err := s.RequestStop(ctx, uid, "D1", nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := approve(t, s, uid, r.ApprovalID); err != nil || fb.updates[1][0] != nil || *fb.updates[1][1] != 2.9 {
		t.Fatalf("remove: %v %+v", err, fb.updates)
	}
	c, _ := s.RequestClose(ctx, uid, "D1")
	if _, err := approve(t, s, uid, c.ApprovalID); err != nil || len(fb.closed) != 1 {
		t.Fatalf("close: %v", err)
	}
	if _, err := s.RequestClose(ctx, uid, "nope"); err == nil {
		t.Fatal("unknown deal accepted")
	}
}

func TestMonitorFiresOnceAndCancelsClosedPositions(t *testing.T) {
	s, fb, n, uid := setup(t)
	ctx := context.Background()
	// Short from 3.1505, offer now 3.105: +1.44% in favour.
	if _, err := s.CreateAlert(ctx, uid, "D1", "", "profit_pct", 1, "take profit?"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateAlert(ctx, uid, "D1", "", "profit_pct", 5, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateAlert(ctx, uid, "", "NATURALGAS", "price_below", 3.0, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateAlert(ctx, uid, "", "", "profit_pct", 1, ""); err == nil {
		t.Fatal("profit alert without a position accepted")
	}
	rep, err := s.Monitor(ctx)
	if err != nil || rep.Fired != 1 || rep.Checked != 3 || len(n.msgs) != 1 || !strings.Contains(n.msgs[0].Text, "take profit?") {
		t.Fatalf("%+v %v %+v", rep, err, n.msgs)
	}
	if rep, _ := s.Monitor(ctx); rep.Fired != 0 || rep.Checked != 2 {
		t.Fatalf("second pass %+v", rep)
	}
	fb.positions = nil
	fb.txs = []capital.Transaction{{Type: "TRADE", DealID: "D1", Amount: 123.4}}
	rep, _ = s.Monitor(ctx)
	if rep.Cancelled != 1 || rep.Closed != 1 {
		t.Fatalf("closed position: %+v", rep)
	}
	last := n.msgs[len(n.msgs)-1]
	if last.Kind != "position_closed" || last.PnL == nil || *last.PnL != 123.4 || !strings.Contains(last.Text, "take-profit at 2.9") {
		t.Fatalf("close update %+v", last)
	}
}

func TestAutoTakeProfitPlacesClosesAndRespectsUser(t *testing.T) {
	s, fb, n, uid := setup(t)
	ctx := context.Background()
	fb.positions = []capital.Position{
		// Long from 3.00, bid 3.03 (+1%): gets a take-profit at 3.06 (+2%).
		{DealID: "L1", Epic: "NATURALGAS", Direction: "BUY", Size: 100, Level: 3.0, Bid: 3.03, Offer: 3.035, StopLevel: ptr(2.8)},
		// Short from 3.30, offer 3.20 (+3.03%): already past 2%, closed at market.
		{DealID: "S1", Epic: "NATURALGAS", Direction: "SELL", Size: 100, Level: 3.3, Bid: 3.195, Offer: 3.2, UPL: 200},
		// Has its own take-profit: left alone.
		{DealID: "D1", Epic: "NATURALGAS", Direction: "SELL", Size: 150, Level: 3.1505, Bid: 3.10, Offer: 3.105, ProfitLevel: ptr(2.9)},
		// The user removed its take-profit through TradingFloor: left alone.
		{DealID: "M1", Epic: "NATURALGAS", Direction: "BUY", Size: 100, Level: 3.0, Bid: 3.01, Offer: 3.015},
	}
	_ = s.markManualTP(ctx, uid, "M1", true)
	if _, err := s.Monitor(ctx); err != nil { // rule off: nothing happens
		t.Fatal(err)
	}
	if len(fb.updates) != 0 || len(fb.closed) != 0 {
		t.Fatal("acted while the rule is off")
	}
	p, err := s.RequestAutoTakeProfit(ctx, uid, 2)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := approve(t, s, uid, p.ApprovalID); err != nil {
		t.Fatal(err)
	}
	rep, err := s.Monitor(ctx)
	if err != nil || rep.TakeProfits != 1 || rep.AutoClosed != 1 {
		t.Fatalf("%+v %v", rep, err)
	}
	if len(fb.updates) != 1 || *fb.updates[0][1] != 3.06 || *fb.updates[0][0] != 2.8 {
		t.Fatalf("take-profit %+v", fb.updates)
	}
	if len(fb.closed) != 1 || fb.closed[0] != "S1" {
		t.Fatalf("closed %v", fb.closed)
	}
	kinds := []string{}
	for _, m := range n.msgs {
		kinds = append(kinds, m.Kind)
	}
	if strings.Join(kinds, ",") != "take_profit_set,auto_close" {
		t.Fatalf("updates %v", kinds)
	}
	// Next pass: S1 is gone but was already reported; nothing is placed twice.
	fb.positions = []capital.Position{fb.positions[0], fb.positions[2], fb.positions[3]}
	before := len(n.msgs)
	rep, _ = s.Monitor(ctx)
	if rep.TakeProfits != 0 || rep.AutoClosed != 0 || len(fb.updates) != 1 || len(n.msgs) != before {
		t.Fatalf("second pass %+v updates=%d msgs=%v", rep, len(fb.updates), n.msgs[before:])
	}
}

func TestTakeProfitByPercent(t *testing.T) {
	s, _, _, uid := setup(t)
	ctx := context.Background()
	lvl, err := s.TakeProfitLevel(ctx, uid, "D1", nil, ptr(2))
	if err != nil || lvl != 3.08749 { // 3.1505 * 0.98, 5 decimals
		t.Fatalf("%v %v", lvl, err)
	}
	if _, err := s.RequestTakeProfit(ctx, uid, "D1", ptr(3.2)); err == nil {
		t.Fatal("take-profit above the price on a short accepted")
	}
}

func TestApprovalOutcomeIsReported(t *testing.T) {
	s, _, n, uid := setup(t)
	ctx := context.Background()
	p, err := s.RequestStop(ctx, uid, "D1", ptr(3.3))
	if err != nil {
		t.Fatal(err)
	}
	a, _ := s.store.ClaimApproval(ctx, p.ApprovalID, uid)
	if _, err := s.ExecuteAndReport(ctx, a); err != nil {
		t.Fatal(err)
	}
	if len(n.msgs) != 1 || n.msgs[0].Kind != "approval_executed" || !strings.Contains(n.msgs[0].Text, "Stop set at 3.3") {
		t.Fatalf("%+v", n.msgs)
	}
}

func TestSameRequestIsNotDuplicated(t *testing.T) {
	s, _, _, uid := setup(t)
	ctx := context.Background()
	a, err := s.RequestStop(ctx, uid, "D1", ptr(3.3))
	if err != nil {
		t.Fatal(err)
	}
	b, _ := s.RequestStop(ctx, uid, "D1", ptr(3.3))
	c, _ := s.RequestStop(ctx, uid, "D1", ptr(3.4))
	if a.ApprovalID != b.ApprovalID || a.ApprovalID == c.ApprovalID || !strings.Contains(b.Next, "already waiting") {
		t.Fatalf("%s %s %s", a.ApprovalID, b.ApprovalID, c.ApprovalID)
	}
	// Once decided, the same request makes a new approval.
	approve(t, s, uid, a.ApprovalID)
	d, _ := s.RequestStop(ctx, uid, "D1", ptr(3.3))
	if d.ApprovalID == a.ApprovalID {
		t.Fatal("reused a decided approval")
	}
}

func TestDailyLimitsUseTheUsersDay(t *testing.T) {
	s, fb, _, uid := setup(t)
	ctx := context.Background()
	// 01:00 UTC on Dec 18 is still Dec 17 (19:00) in Mexico City.
	s.now = func() time.Time { return time.Date(2026, 12, 18, 1, 0, 0, 0, time.UTC) }
	l := Limits{Timezone: "America/Mexico_City"}
	if got := l.dayStart(s.now()).UTC(); !got.Equal(time.Date(2026, 12, 17, 6, 0, 0, 0, time.UTC)) {
		t.Fatalf("day start %v", got)
	}
	_ = fb
	if _, err := s.RequestLimits(ctx, uid, Limits{MaxOpenPositions: 3, Timezone: "Mars/Olympus"}); err == nil {
		t.Fatal("bad time zone accepted")
	}
	p, err := s.RequestLimits(ctx, uid, Limits{MaxOpenPositions: 3, MaxTradesPerDay: 6, DailyLossLimitPct: 5, MaxMarginPct: 50,
		Timezone: "America/Mexico_City"})
	if err != nil || !strings.Contains(strings.Join(p.Summary, "|"), "UTC -> America/Mexico_City") {
		t.Fatalf("%v %+v", err, p)
	}
}

func TestOwnerApprovesOrRejectsAccess(t *testing.T) {
	s, _, n, owner := setup(t)
	ctx := context.Background()
	_ = s.store.RequestAccess(ctx, "usr_ana", "Ana", "ana@example.com", "")
	_ = s.store.RequestAccess(ctx, "usr_bob", "Bob", "bob@example.com", "")
	if _, err := s.RequestApproveAccess(ctx, "usr_bob", "usr_ana"); err == nil {
		t.Fatal("non-owner could approve")
	}
	p, err := s.RequestApproveAccess(ctx, owner, "usr_ana")
	if err != nil {
		t.Fatal(err)
	}
	if st, _ := s.store.AccessStatus(ctx, "usr_ana"); st != "pending" {
		t.Fatal("approved before the passkey")
	}
	if _, err := approve(t, s, owner, p.ApprovalID); err != nil {
		t.Fatal(err)
	}
	if st, _ := s.store.AccessStatus(ctx, "usr_ana"); st != "member" {
		t.Fatalf("status %s", st)
	}
	if last := n.msgs[len(n.msgs)-1]; last.Kind != "access_approved" {
		t.Fatalf("welcome %+v", last)
	}
	if err := s.RejectAccess(ctx, owner, "usr_bob"); err != nil {
		t.Fatal(err)
	}
	if u, _ := s.store.User(ctx, "usr_bob"); u.Status != "disabled" {
		t.Fatalf("rejected user %+v", u)
	}
}

func TestTrailingStopAndBreakeven(t *testing.T) {
	s, fb, n, uid := setup(t)
	ctx := context.Background()
	// Short 150 from 3.1505, offer 3.105 (+1.44%), take-profit 2.9.
	if _, err := s.RequestTrailingStop(ctx, uid, "D1", nil, nil, nil); err == nil {
		t.Fatal("no distance accepted")
	}
	p, err := s.RequestTrailingStop(ctx, uid, "D1", nil, nil, ptr(2)) // 2% of ~3.1025
	if err != nil {
		t.Fatal(err)
	}
	if len(fb.trails) != 0 {
		t.Fatal("trailing set before approval")
	}
	res, err := approve(t, s, uid, p.ApprovalID)
	if err != nil || len(fb.trails) != 1 || fb.trails[0] != 0.06205 {
		t.Fatalf("%v %v %v", res, err, fb.trails)
	}
	if !strings.Contains(res.(Result).Message, "confirmed") || *fb.positions[0].ProfitLevel != 2.9 {
		t.Fatalf("message %v / take-profit kept?", res)
	}

	// Breakeven at +1%: already past it, so the next monitor pass moves the stop to the entry.
	fb.positions[0].Trailing, fb.positions[0].StopLevel = false, nil
	b, err := s.RequestBreakeven(ctx, uid, "D1", 1)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := approve(t, s, uid, b.ApprovalID); err != nil {
		t.Fatal(err)
	}
	if rules, _ := s.StopRules(ctx, uid); len(rules) != 1 {
		t.Fatalf("rules %v", rules)
	}
	before := len(fb.updates)
	if _, err := s.Monitor(ctx); err != nil {
		t.Fatal(err)
	}
	if len(fb.updates) != before+1 || *fb.updates[before][0] != 3.1505 || *fb.updates[before][1] != 2.9 {
		t.Fatalf("breakeven not applied: %+v", fb.updates)
	}
	if last := n.msgs[len(n.msgs)-1]; last.Kind != "breakeven" || !strings.Contains(last.Text, "3.1505") {
		t.Fatalf("update %+v", last)
	}
	if rules, _ := s.StopRules(ctx, uid); len(rules) != 0 {
		t.Fatal("rule not removed after applying")
	}
}

func TestFxThroughUSD(t *testing.T) {
	fb := &fakeBroker{}
	r, err := fx(context.Background(), fb, "JPY", "MXN") // 1/150 * 20
	if err != nil || math.Abs(r-20.0/150) > 1e-9 {
		t.Fatalf("%v %v", r, err)
	}
	if _, err := fx(context.Background(), fb, "CHF", "MXN"); err == nil {
		t.Fatal("unknown rate accepted")
	}
}

func TestLimitOverrideWithPasskey(t *testing.T) {
	s, fb, _, uid := setup(t)
	ctx := context.Background()
	fb.txs = []capital.Transaction{{Type: "TRADE", Instrument: "Gold", Amount: -600}} // over 5% of 10,000
	if _, err := s.RequestTrade(ctx, uid, "NATURALGAS", "BUY", 100, nil, nil, false); err == nil ||
		!strings.Contains(err.Error(), "override_limits=true") {
		t.Fatalf("expected an overridable refusal, got %v", err)
	}
	p, err := s.RequestTrade(ctx, uid, "NATURALGAS", "BUY", 100, nil, nil, true)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(p.Title, "OVERRIDE LIMITS:") || len(p.Warnings) == 0 || !strings.Contains(p.Warnings[0], "Gold -600") {
		t.Fatalf("%+v", p)
	}
	if _, err := approve(t, s, uid, p.ApprovalID); err != nil || len(fb.opened) != 1 {
		t.Fatalf("override not executed: %v", err)
	}
	// The next trade is checked normally again, and a new limit is not covered by an old override.
	if _, err := s.RequestTrade(ctx, uid, "NATURALGAS", "BUY", 100, nil, nil, false); err == nil {
		t.Fatal("override leaked to the next trade")
	}
	// The kill switch can't be overridden.
	_, _ = s.HaltTrading(ctx, uid, "test")
	if _, err := s.RequestTrade(ctx, uid, "NATURALGAS", "BUY", 100, nil, nil, true); err == nil || !strings.Contains(err.Error(), "halted") {
		t.Fatalf("halt overridden: %v", err)
	}
}

func (f *fakeBroker) Preferences(context.Context) (*capital.Preferences, error) {
	return &capital.Preferences{Leverages: map[string]int{"COMMODITIES": 20}}, nil
}

func (f *fakeBroker) Activity(context.Context, time.Time, time.Time) ([]capital.Activity, error) {
	return nil, nil
}
