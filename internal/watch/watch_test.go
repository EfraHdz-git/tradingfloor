package watch

import (
	"context"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/EfraHdz-git/tradingbud/internal/brokers"
	"github.com/EfraHdz-git/tradingbud/internal/capital"
	"github.com/EfraHdz-git/tradingbud/internal/events"
	"github.com/EfraHdz-git/tradingbud/internal/store"
	"github.com/EfraHdz-git/tradingbud/internal/store/storetest"
)

type fake struct {
	price     float64
	positions []capital.Position
}

func flat(from time.Time, n int, step time.Duration) []capital.Candle {
	var out []capital.Candle
	for i := 0; i < n; i++ {
		out = append(out, capital.Candle{Time: from.Add(time.Duration(i) * step), Open: 3, High: 3.01, Low: 2.99, Close: 3})
	}
	return out
}

func (f *fake) Quote(_ context.Context, epic string) (*capital.Quote, error) {
	return &capital.Quote{Epic: epic, Bid: f.price - 0.001, Offer: f.price + 0.001}, nil
}
func (f *fake) Candles(_ context.Context, _, _ string, n int) ([]capital.Candle, error) {
	return flat(time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC), n, time.Hour), nil
}
func (f *fake) Accounts(context.Context) ([]capital.Account, error)   { return nil, nil }
func (f *fake) Positions(context.Context) ([]capital.Position, error) { return f.positions, nil }
func (f *fake) CandlesRange(_ context.Context, _, _ string, from, to time.Time) ([]capital.Candle, error) {
	return flat(from, int(to.Sub(from)/time.Hour), time.Hour), nil
}
func (f *fake) Transactions(context.Context, time.Time, time.Time) ([]capital.Transaction, error) {
	return nil, nil
}
func (f *fake) Market(context.Context, string) (*capital.MarketRules, error) { return nil, nil }
func (f *fake) Open(context.Context, capital.OrderRequest) (*capital.Confirmation, error) {
	return nil, nil
}
func (f *fake) Close(context.Context, string) (*capital.Confirmation, error) { return nil, nil }
func (f *fake) UpdateLevels(context.Context, string, *float64, *float64) (*capital.Confirmation, error) {
	return nil, nil
}

type src struct{ b *fake }

func (s src) For(context.Context, string) (brokers.Client, error) { return s.b, nil }

type pub struct{ got []events.Update }

func (p *pub) Publish(_ context.Context, _ string, u events.Update) int {
	p.got = append(p.got, u)
	return 1
}

func TestWatchReportsMeaningfulChangesOnly(t *testing.T) {
	ctx := context.Background()
	st := storetest.Open(t)
	defer st.Close()
	code, _ := st.CreateInvite(ctx, "", "owner", "", time.Hour, 1)
	u, _ := st.RedeemInvite(ctx, code, "", "Owner")
	_ = st.SaveBrokerAccount(ctx, &store.BrokerAccount{ID: "acc1", UserID: u.ID, Broker: "capital", Environment: "demo", Sealed: "x"})

	clock := time.Date(2026, 12, 18, 14, 0, 0, 0, time.UTC) // a Friday afternoon, before the weekend warning
	f := &fake{price: 3.0}
	p := &pub{}
	w := New(st, src{f}, nil, p, slog.New(slog.NewTextHandler(io.Discard, nil)))
	w.now = func() time.Time { return clock }
	tick := func(d time.Duration) Report {
		clock = clock.Add(d)
		r, err := w.Run(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}

	br, err := w.Add(ctx, u.ID, "NATURALGAS", 0)
	if err != nil || br.Price != 3 || br.ATRHourly <= 0 || br.Watching == "" {
		t.Fatalf("briefing %+v %v", br, err)
	}
	if r := tick(time.Minute); r.Watches != 1 || r.Published != 0 {
		t.Fatalf("quiet market published: %+v %v", r, p.got)
	}

	// A position appears (opened in the Capital.com app): reported at once.
	stop := 3.04
	f.positions = []capital.Position{{DealID: "D1", Epic: "NATURALGAS", Direction: "SELL", Size: 150, Level: 3.0,
		Bid: 2.999, Offer: 3.001, StopLevel: &stop}}
	if r := tick(time.Minute); r.Published != 1 || !strings.Contains(p.got[0].Text, "Now watching your SELL 150") {
		t.Fatalf("new position: %+v", p.got)
	}

	// Price moves ~1.5 ATR against: not urgent, waits out the quiet period.
	f.price = 3.03
	f.positions[0].Bid, f.positions[0].Offer = 3.029, 3.031
	if r := tick(time.Minute); r.Published != 0 {
		t.Fatalf("move sent during quiet period: %v", p.got[len(p.got)-1])
	}
	if r := tick(15 * time.Minute); r.Published != 1 {
		t.Fatal("deferred move never sent")
	}
	last := p.got[len(p.got)-1].Text
	if !strings.Contains(last, "against you") || strings.Contains(last, "now in loss") {
		t.Fatalf("move text: %s", last)
	}

	// Near the stop: urgent, sent at once even inside the quiet period.
	f.price = 3.036
	f.positions[0].Bid, f.positions[0].Offer = 3.035, 3.037
	if r := tick(time.Minute); r.Published != 1 || !strings.Contains(p.got[len(p.got)-1].Text, "of its stop at 3.04") {
		t.Fatalf("near stop: %v", p.got[len(p.got)-1])
	}
	n := len(p.got)
	tick(time.Minute)
	if len(p.got) != n {
		t.Fatal("near-stop repeated")
	}

	// Nothing else for 4 hours: one status message.
	tick(4 * time.Hour)
	if len(p.got) != n+1 || !strings.HasPrefix(strings.TrimPrefix(p.got[n].Text, "• "), "Status:") {
		t.Fatalf("heartbeat: %v", p.got[n:])
	}

	if err := w.Remove(ctx, u.ID, "NATURALGAS"); err != nil {
		t.Fatal(err)
	}
	if r := tick(5 * time.Hour); r.Watches != 0 {
		t.Fatal("still watching after unwatch")
	}
}

func TestWeeklySummary(t *testing.T) {
	ctx := context.Background()
	st := storetest.Open(t)
	defer st.Close()
	code, _ := st.CreateInvite(ctx, "", "owner", "", time.Hour, 1)
	u, _ := st.RedeemInvite(ctx, code, "", "Owner")
	_ = st.SaveBrokerAccount(ctx, &store.BrokerAccount{ID: "acc1", UserID: u.ID, Broker: "capital", Environment: "demo", Sealed: "x"})
	p := &pub{}
	w := New(st, src{&fake{price: 3}}, nil, p, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if n, err := w.Weekly(ctx); err != nil || n != 1 || p.got[0].Kind != "weekly_summary" || !strings.Contains(p.got[0].Text, "No trades closed") {
		t.Fatalf("%d %v %+v", n, err, p.got)
	}
}

func (f *fake) SetTrailing(context.Context, string, float64, *float64) (*capital.Confirmation, error) {
	return nil, nil
}

func TestCurrencies(t *testing.T) {
	if c := currencies("EURUSD"); len(c) != 2 || c[0] != "EUR" || c[1] != "USD" {
		t.Fatal(c)
	}
	if c := currencies("NATURALGAS"); len(c) != 1 || c[0] != "USD" {
		t.Fatal(c)
	}
}

func (f *fake) Preferences(context.Context) (*capital.Preferences, error) {
	return &capital.Preferences{Leverages: map[string]int{"COMMODITIES": 20}}, nil
}

func (f *fake) Activity(context.Context, time.Time, time.Time) ([]capital.Activity, error) {
	return nil, nil
}
