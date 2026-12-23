package shadow

import (
	"context"
	"io"
	"log/slog"
	"math"
	"math/rand"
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
	bid, offer float64
	minutes    []capital.Candle
}

func (f *fakeBroker) Quote(_ context.Context, epic string) (*capital.Quote, error) {
	return &capital.Quote{Epic: epic, Bid: f.bid, Offer: f.offer}, nil
}
func (f *fakeBroker) Candles(_ context.Context, _, res string, n int) ([]capital.Candle, error) {
	if res == "MINUTE" {
		return f.minutes, nil
	}
	var out []capital.Candle
	for i := 0; i < n; i++ {
		out = append(out, capital.Candle{Time: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC).Add(time.Duration(i) * time.Hour),
			Open: 3, High: 3.02, Low: 2.98, Close: 3})
	}
	return out, nil
}
func (f *fakeBroker) Accounts(context.Context) ([]capital.Account, error)   { return nil, nil }
func (f *fakeBroker) Positions(context.Context) ([]capital.Position, error) { return nil, nil }
func (f *fakeBroker) CandlesRange(context.Context, string, string, time.Time, time.Time) ([]capital.Candle, error) {
	return nil, nil
}
func (f *fakeBroker) Transactions(context.Context, time.Time, time.Time) ([]capital.Transaction, error) {
	return nil, nil
}
func (f *fakeBroker) Market(_ context.Context, epic string) (*capital.MarketRules, error) {
	return &capital.MarketRules{Epic: epic, Name: epic, Currency: "USD", Bid: f.bid, Offer: f.offer, MarketStatus: "TRADEABLE"}, nil
}
func (f *fakeBroker) Open(context.Context, capital.OrderRequest) (*capital.Confirmation, error) {
	return nil, nil
}
func (f *fakeBroker) Close(context.Context, string) (*capital.Confirmation, error) { return nil, nil }
func (f *fakeBroker) UpdateLevels(context.Context, string, *float64, *float64) (*capital.Confirmation, error) {
	return nil, nil
}
func (f *fakeBroker) SetTrailing(context.Context, string, float64, *float64) (*capital.Confirmation, error) {
	return nil, nil
}

type src struct{ b *fakeBroker }

func (s src) For(context.Context, string) (brokers.Client, error) { return s.b, nil }

type fakeModel struct {
	d      Decision
	prompt string
}

func (m *fakeModel) Decide(_ context.Context, _, prompt string) (*Decision, Usage, error) {
	m.prompt = prompt
	d := m.d
	return &d, Usage{In: 10000, Out: 2000}, nil
}

type pub struct{ got []events.Update }

func (p *pub) Publish(_ context.Context, _ string, u events.Update) int {
	p.got = append(p.got, u)
	return 1
}

func setup(t *testing.T) (*Trader, *fakeBroker, *fakeModel, *pub, *time.Time) {
	t.Helper()
	ctx := context.Background()
	st := storetest.Open(t)
	t.Cleanup(func() { st.Close() })
	code, _ := st.CreateInvite(ctx, "", "owner", "", time.Hour, 1)
	u, _ := st.RedeemInvite(ctx, code, "", "Owner")
	_ = st.SaveBrokerAccount(ctx, &store.BrokerAccount{ID: "acc1", UserID: u.ID, Broker: "capital", Environment: "demo", Sealed: "x"})
	fb := &fakeBroker{bid: 3.000, offer: 3.004}
	m := &fakeModel{d: Decision{Action: "BUY", Stop: 2.984, Target: 3.044, MaxHoldMinutes: 60, Confidence: 0.6,
		Reasoning: "bounce off support"}}
	p := &pub{}
	clock := time.Date(2026, 12, 21, 14, 45, 0, 0, time.UTC)
	tr := New(st, src{fb}, nil, p, m, slog.New(slog.NewTextHandler(io.Discard, nil)))
	tr.now = func() time.Time { return clock }
	tr.rnd = rand.New(rand.NewSource(1))
	return tr, fb, m, p, &clock
}

func minute(at time.Time, lo, hi float64) capital.Candle {
	return capital.Candle{Time: at, Open: lo, High: hi, Low: lo, Close: hi}
}

func TestRunOpensTradeAndTwinThenTargetHit(t *testing.T) {
	tr, fb, m, p, clock := setup(t)
	ctx := context.Background()
	Markets = []string{"NATURALGAS"}
	rep, err := tr.Run(ctx)
	if err != nil || rep.Trades != 1 || rep.Decisions != 1 {
		t.Fatalf("%+v %v", rep, err)
	}
	if !strings.Contains(m.prompt, "Daily candles") || !strings.Contains(m.prompt, "bid 3, offer 3.004") {
		t.Fatalf("prompt missing context:\n%s", m.prompt[:300])
	}
	open, _ := tr.store.ShadowTrades(ctx, "open", 10)
	if len(open) != 2 {
		t.Fatalf("want agent + control, got %d", len(open))
	}
	var agent, ctl store.ShadowTrade
	for _, s := range open {
		if s.Arm == "agent" {
			agent = s
		} else {
			ctl = s
		}
	}
	// Entry at the offer; the twin uses the same distances (0.02 stop, 0.04 target).
	if agent.Entry != 3.004 || math.Abs((ctl.Entry-ctl.Stop)*sgn(ctl.Action)-0.02) > 1e-9 ||
		math.Abs((ctl.Target-ctl.Entry)*sgn(ctl.Action)-0.04) > 1e-9 || ctl.TwinID != agent.ID {
		t.Fatalf("agent %+v control %+v", agent, ctl)
	}
	// A second run skips the market while the trade is open.
	if rep, _ := tr.Run(ctx); rep.Skipped != 1 || rep.Trades != 0 {
		t.Fatalf("second run %+v", rep)
	}
	// Mid goes to 3.048: the bid (mid - 0.002) reaches the 3.044 target.
	*clock = clock.Add(5 * time.Minute)
	fb.minutes = []capital.Candle{minute(clock.Add(-4*time.Minute), 3.010, 3.048)}
	if err := tr.Track(ctx); err != nil {
		t.Fatal(err)
	}
	all, _ := tr.store.ShadowTrades(ctx, "closed", 10)
	var got *store.ShadowTrade
	for i := range all {
		if all[i].Arm == "agent" {
			got = &all[i]
		}
	}
	if got == nil || got.ExitReason != "target hit" || math.Abs(*got.R-2.0) > 1e-9 {
		t.Fatalf("agent result %+v", got)
	}
	if last := p.got[len(p.got)-1]; last.Kind != "shadow_closed" {
		t.Fatalf("update %+v", last)
	}
	sc, err := tr.Scorecard(ctx)
	if err != nil || sc.Agent.Trades != 1 || sc.Agent.MeanR != 2 || sc.CostUSD <= 0 || !strings.HasPrefix(sc.Verdict, "In progress") {
		t.Fatalf("%+v %v", sc, err)
	}
}

func sgn(a string) float64 {
	if a == "SELL" {
		return -1
	}
	return 1
}

func TestStopBeforeTargetAndTimeLimit(t *testing.T) {
	tr, fb, m, _, clock := setup(t)
	ctx := context.Background()
	Markets = []string{"GOLD"}
	m.d = Decision{Action: "SELL", Stop: 3.020, Target: 2.960, MaxHoldMinutes: 30, Confidence: 0.5, Reasoning: "x"}
	if _, err := tr.Run(ctx); err != nil {
		t.Fatal(err)
	}
	// One wide minute touches both: the stop counts first.
	*clock = clock.Add(3 * time.Minute)
	fb.minutes = []capital.Candle{minute(clock.Add(-2*time.Minute), 2.950, 3.030)}
	_ = tr.Track(ctx)
	closed, _ := tr.store.ShadowTrades(ctx, "closed", 10)
	for _, s := range closed {
		if s.Arm == "agent" && (s.ExitReason != "stopped" || math.Abs(*s.R+1) > 1e-9) {
			t.Fatalf("%+v", s)
		}
	}
	// NONE is recorded without a trade.
	Markets = []string{"US100"}
	m.d = Decision{Action: "NONE", Reasoning: "no edge"}
	if rep, _ := tr.Run(ctx); rep.Trades != 0 || rep.Decisions != 1 {
		t.Fatalf("%+v", rep)
	}
	// Time limit closes at the live price.
	Markets = []string{"EURUSD"}
	m.d = Decision{Action: "BUY", Stop: 2.9, Target: 3.2, MaxHoldMinutes: 15, Reasoning: "y"}
	_, _ = tr.Run(ctx)
	*clock = clock.Add(20 * time.Minute)
	fb.minutes = nil
	fb.bid, fb.offer = 3.010, 3.014
	_ = tr.Track(ctx)
	closed, _ = tr.store.ShadowTrades(ctx, "closed", 20)
	found := false
	for _, s := range closed {
		if s.Epic == "EURUSD" && s.Arm == "agent" {
			found = s.ExitReason == "time limit" && *s.Exit == 3.010
		}
	}
	if !found {
		t.Fatal("time limit not applied")
	}
}

func (f *fakeBroker) Preferences(context.Context) (*capital.Preferences, error) {
	return &capital.Preferences{Leverages: map[string]int{"COMMODITIES": 20}}, nil
}

func (f *fakeBroker) Activity(context.Context, time.Time, time.Time) ([]capital.Activity, error) {
	return nil, nil
}
