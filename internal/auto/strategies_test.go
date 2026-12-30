package auto

import (
	"context"
	"math"
	"testing"
	"time"

	"github.com/EfraHdz-git/tradingbud/internal/ai"
	"github.com/EfraHdz-git/tradingbud/internal/capital"
	"github.com/EfraHdz-git/tradingbud/internal/store"
)

var stratNow = time.Date(2026, 12, 30, 9, 31, 0, 0, time.UTC) // Wednesday, broker hours

// bars builds completed candles of step ending before stratNow, from closes;
// each bar spans close±spread with the open at the previous close.
func bars(step time.Duration, closes []float64, spread float64) []capital.Candle {
	n := len(closes)
	start := stratNow.Truncate(step).Add(-time.Duration(n) * step)
	out := make([]capital.Candle, n)
	prev := closes[0]
	for i, c := range closes {
		out[i] = capital.Candle{Time: start.Add(time.Duration(i) * step), Open: prev, Close: c,
			High: math.Max(prev, c) + spread, Low: math.Min(prev, c) - spread}
		prev = c
	}
	return out
}

func series(n int, f func(i int) float64) []float64 {
	out := make([]float64, n)
	for i := range out {
		out[i] = f(i)
	}
	return out
}

func forming(cs []capital.Candle, step time.Duration, close float64) []capital.Candle {
	last := cs[len(cs)-1]
	return append(cs, capital.Candle{Time: last.Time.Add(step), Open: last.Close, High: close + 1, Low: last.Close - 1, Close: close})
}

func TestDonchianAndFormingCandle(t *testing.T) {
	flat := series(30, func(i int) float64 { return 100 + float64(i%3) })
	if d, _ := donchian20(bars(time.Hour, flat, 0.2), nil, 0, stratNow); d != "" {
		t.Fatalf("no breakout: %s", d)
	}
	// a breakout on the forming bar is ignored
	if d, _ := donchian20(forming(bars(time.Hour, flat, 0.2), time.Hour, 120), nil, 0, stratNow); d != "" {
		t.Fatalf("forming candle counted: %s", d)
	}
	up := append(append([]float64{}, flat...), 110)
	if d, why := donchian20(bars(time.Hour, up, 0.2), nil, 0, stratNow); d != "BUY" || why == "" {
		t.Fatalf("breakout up: %s %s", d, why)
	}
	down := append(append([]float64{}, flat...), 90)
	if d, _ := donchian20(bars(time.Hour, down, 0.2), nil, 0, stratNow); d != "SELL" {
		t.Fatalf("breakout down: %s", d)
	}
}

func TestRSIExtremes(t *testing.T) {
	falling := series(40, func(i int) float64 { return 200 - 2*float64(i) })
	if d, _ := rsiExtremes(bars(time.Hour, falling, 0.1), nil, 0, stratNow); d != "BUY" {
		t.Fatalf("oversold: %s", d)
	}
	rising := series(40, func(i int) float64 { return 100 + 2*float64(i) })
	if d, _ := rsiExtremes(bars(time.Hour, rising, 0.1), nil, 0, stratNow); d != "SELL" {
		t.Fatalf("overbought: %s", d)
	}
	zig := series(40, func(i int) float64 { return 100 + float64(i%2) })
	if d, _ := rsiExtremes(bars(time.Hour, zig, 0.1), nil, 0, stratNow); d != "" {
		t.Fatalf("neutral: %s", d)
	}
}

func TestTrendPullback(t *testing.T) {
	up := series(80, func(i int) float64 { return 100 + float64(i) })
	h := bars(time.Hour, up, 0.2)
	// the last 15-minute bar dips well below the hourly EMA20 and closes back above it
	m := bars(15*time.Minute, []float64{178, 178.5}, 0)
	m[1].Low = 150
	if d, _ := trendPullback(h, m, 0, stratNow); d != "BUY" {
		t.Fatalf("pullback in an uptrend: %s", d)
	}
	m[1].Low = 178 // no touch
	if d, _ := trendPullback(h, m, 0, stratNow); d != "" {
		t.Fatalf("no pullback: %s", d)
	}
}

func TestOpeningRange(t *testing.T) {
	// London opening hour 07:00-08:00: range 100-102; 08:00-09:15 bars; the 09:15 bar closes at 103.
	var m []capital.Candle
	open := time.Date(2026, 12, 30, 7, 0, 0, 0, time.UTC)
	for k := 0; k < 9; k++ {
		c := capital.Candle{Time: open.Add(time.Duration(k) * 15 * time.Minute), Open: 101, High: 102, Low: 100, Close: 101}
		m = append(m, c)
	}
	m[len(m)-1].Close, m[len(m)-1].High = 103, 103.5
	if d, why := openingRange(nil, m, 0, stratNow); d != "BUY" {
		t.Fatalf("break of the London range: %s %s", d, why)
	}
	m[len(m)-1].Close = 101.5
	if d, _ := openingRange(nil, m, 0, stratNow); d != "" {
		t.Fatalf("inside the range: %s", d)
	}
	if d, _ := openingRange(nil, m, 0, time.Date(2026, 12, 30, 7, 40, 0, 0, time.UTC)); d != "" {
		t.Fatalf("during the opening hour: %s", d)
	}
}

func TestConnorsRSI2(t *testing.T) {
	c := series(230, func(i int) float64 { return 100 + 0.5*float64(i) })
	c = append(c, c[len(c)-1]-3, c[len(c)-1]-6, c[len(c)-1]-9) // a sharp 3-bar dip, still above the SMA200
	if d, why := connorsRSI2(bars(time.Hour, c, 0.1), nil, 0, stratNow); d != "BUY" {
		t.Fatalf("dip in an uptrend: %s %s", d, why)
	}
	if d, _ := connorsRSI2(bars(time.Hour, c[:100], 0.1), nil, 0, stratNow); d != "" {
		t.Fatalf("under 200 bars: %s", d)
	}
}

func TestNR7Breakout(t *testing.T) {
	c := series(40, func(i int) float64 { return 100 + 2*float64(i) })
	h := bars(time.Hour, c, 1)
	last := &h[len(h)-1]
	last.Open, last.Close, last.High, last.Low = 177.8, 178, 178.2, 177.6 // the narrowest of the last 7
	if d, why := nr7Breakout(h, nil, 178.5, stratNow); d != "BUY" {
		t.Fatalf("break of the NR7 high: %s %s", d, why)
	}
	if d, _ := nr7Breakout(h, nil, 178.1, stratNow); d != "" {
		t.Fatalf("no break: %s", d)
	}
}

func TestBollingerSqueeze(t *testing.T) {
	c := series(60, func(i int) float64 { return 100 + 5*math.Sin(float64(i)) })
	c = append(c, series(25, func(i int) float64 { return 100 + 0.05*float64(i%2) })...)
	c = append(c, 101)
	if d, why := bollingerSqueeze(bars(time.Hour, c, 0.05), nil, 0, stratNow); d != "BUY" {
		t.Fatalf("break out of a squeeze: %s %s", d, why)
	}
	noisy := series(80, func(i int) float64 { return 100 + 5*math.Sin(float64(i)) })
	if d, _ := bollingerSqueeze(bars(time.Hour, noisy, 0.05), nil, 0, stratNow); d != "" {
		t.Fatalf("no squeeze: %s", d)
	}
}

// The league opens one paper trade per strategy, market and direction per
// day, makes no AI call, and its records are neither season rounds nor in
// the rounds list.
func TestStrategyLeaguePaperOnly(t *testing.T) {
	ctx := context.Background()
	x, _ := newExec(t)
	st := x.Store
	code, _ := st.CreateInvite(ctx, "", "owner", "", time.Hour, 1)
	user, _ := st.RedeemInvite(ctx, code, "", "Owner")
	e := &Engine{Store: st, AI: ai.NewGateway(), Now: func() time.Time { return stratNow }}
	st.SetClock(func() time.Time { return stratNow }) // records dated on the test's clock
	flat := series(30, func(i int) float64 { return 100 + float64(i%3) })
	v := &marketView{Epic: "GOLD", Bid: 109.9, Offer: 110.1, ATR15: 0.5, ATRH: 2,
		Hourly: bars(time.Hour, append(flat, 110), 0.2), M15: bars(15*time.Minute, []float64{110, 110}, 0.1)}
	season := Season{Number: 2, StartedAt: stratNow.Add(-24 * time.Hour)}
	pol := testPolicy()
	if n := e.runStrategies(ctx, user.ID, pol, season, map[string]*marketView{"GOLD": v}, stratNow); n == 0 {
		t.Fatal("the Donchian breakout should open a paper trade")
	}
	if n := e.runStrategies(ctx, user.ID, pol, season, map[string]*marketView{"GOLD": v}, stratNow.Add(15*time.Minute)); n != 0 {
		t.Fatalf("one trade per strategy, market and direction per day, got %d more", n)
	}
	ps, _ := st.Proposals(ctx, store.ProposalFilter{UserID: user.ID, Kind: store.KindStrategy})
	var don *store.Proposal
	for _, p := range ps {
		if p.Team == StrategyTeam("donchian20") {
			don = p
		}
	}
	if don == nil || don.Action != "BUY" || don.PaperStatus != "open" || don.MaxHoldMin != 240 ||
		math.Abs(don.Stop-(110.1-2)) > 1e-9 || math.Abs(don.Target-(110.1+3)) > 1e-9 {
		t.Fatalf("donchian paper trade: %+v", don)
	}
	if n, _ := e.seasonRounds(ctx, user.ID, season); n != 0 {
		t.Fatalf("strategy records are not season rounds, got %d", n)
	}
	if rs, _ := e.Rounds(ctx, user.ID, 50); len(rs) != 0 {
		t.Fatalf("strategy records are not in the rounds list, got %d", len(rs))
	}
	if decs, _ := st.Decisions(ctx, user.ID, time.Time{}, 10); len(decs) != 0 {
		t.Fatalf("no AI call, got %d", len(decs))
	}
}
