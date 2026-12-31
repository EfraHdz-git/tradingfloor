package auto

import (
	"fmt"
	"math"
	"testing"
	"time"

	"github.com/EfraHdz-git/tradingbud/internal/analysis"
	"github.com/EfraHdz-git/tradingbud/internal/capital"
)

// toriChart builds 4-hour candles under a falling line L(i) = 200 - 0.1i whose
// highs touch it every 40 bars (taps at 40, 80, 120, 160...); the last bar
// closes at L + lastAbove when lastAbove is set.
func toriChart(n int, lastAbove float64) []capital.Candle {
	return toriChartStep(toriStep, n, lastAbove)
}

func toriChartStep(step time.Duration, n int, lastAbove float64) []capital.Candle {
	return toriChartSlope(step, n, lastAbove, -0.1)
}

func toriChartSlope(step time.Duration, n int, lastAbove, slope float64) []capital.Candle {
	start := stratNow.Truncate(step).Add(-time.Duration(n) * step)
	out := make([]capital.Candle, n)
	prev := 0.0
	for i := 0; i < n; i++ {
		l := 200 + slope*float64(i)
		c := l - 4*(1-math.Cos(2*math.Pi*float64(i)/40))/2 - 0.3
		if i == n-1 && lastAbove != 0 {
			c = l + lastAbove
		}
		if i == 0 {
			prev = c
		}
		out[i] = capital.Candle{Time: start.Add(time.Duration(i) * step), Open: prev, Close: c,
			High: math.Max(prev, c) + 0.1, Low: math.Min(prev, c) - 0.1}
		if i%40 == 0 && i != n-1 {
			out[i].High = l // a tap
		}
		prev = c
	}
	return out
}

func TestToriWatchesAndTradesTheBreak(t *testing.T) {
	watch, setup := toriScan(toriChart(199, 0), stratNow, 0, 0)
	if setup != nil {
		t.Fatalf("no break yet: %+v", setup)
	}
	var res *ToriLine
	for i := range watch {
		if watch[i].Side == "resistance" {
			res = &watch[i]
			break
		}
	}
	if res == nil || res.Grade != "A+" || len(res.Taps) < 3 || res.Days < 21 {
		t.Fatalf("the falling A+ line is watched: %+v", watch)
	}

	cs := toriChart(200, 2)
	px := cs[len(cs)-1].Close
	_, setup = toriScan(cs, stratNow, px, px)
	if setup == nil || setup.Dir != "BUY" {
		t.Fatalf("break up: %+v", setup)
	}
	if setup.Stop >= px || setup.Target <= px || (setup.Target-px) < toriMinRR*(px-setup.Stop)-1e-9 {
		t.Fatalf("stop %v target %v entry %v", setup.Stop, setup.Target, px)
	}
	if setup.Line.Key == "" || len(setup.Line.Taps) < 3 || setup.Why == "" {
		t.Fatalf("setup %+v", setup)
	}

	// A forming (unfinished) candle past the line doesn't count.
	f := toriChart(199, 0)
	last := f[len(f)-1]
	f = append(f, capital.Candle{Time: last.Time.Add(toriStep), Open: last.Close, Close: 250, High: 251, Low: last.Close})
	if _, s := toriScan(f, stratNow, 250, 250); s != nil {
		t.Fatal("forming candle counted")
	}

	// Too little history: nothing.
	if w, s := toriScan(toriChart(100, 2), stratNow, 1, 1); w != nil || s != nil {
		t.Fatal("needs enough 4-hour history")
	}
}

func TestNewTrendStrategies(t *testing.T) {
	// A steady uptrend whose last bar dips to the EMA9 and closes above it.
	up := series(80, func(i int) float64 { return 100 + float64(i)*0.5 })
	h := bars(time.Hour, up, 0.1)
	c := closes(h)
	e := analysis.EMA(c, 9)
	e9 := e[len(e)-1]
	last := &h[len(h)-1]
	last.Low = e9 - 0.05
	if d, why := emaBounce(9, 21, 3)(h, nil, 0, stratNow); d != "BUY" || why == "" {
		t.Fatalf("9 EMA bounce: %q %q", d, why)
	}
	// No dip, no bounce.
	if d, _ := emaBounce(9, 21, 3)(bars(time.Hour, up, 0.1), nil, 0, stratNow); d != "" {
		t.Fatalf("no dip: %q", d)
	}
	for _, s := range Strategies {
		if s.Signal == nil || s.Name == "" {
			t.Fatalf("strategy %+v", s)
		}
	}
}

// The 15-minute version: the same shape on 15-minute bars (40 hours from the
// first tap clears its 1.3-day rule); the 4-hour rules refuse those bars.
func TestToriFifteenMinutes(t *testing.T) {
	tf := toriTF("15m")
	if tf.Step != 15*time.Minute || tf.Strategy == ToriTFs[0].Strategy {
		t.Fatalf("tf %+v", tf)
	}
	cs := toriChartStep(tf.Step, 200, 2)
	px := cs[len(cs)-1].Close
	if _, s := toriScanTF(tf, cs, stratNow, px, px); s == nil || s.Dir != "BUY" {
		t.Fatalf("15m break: %+v", s)
	}
	if _, s := toriScanTF(ToriTFs[0], cs, stratNow, px, px); s != nil {
		t.Fatal("40 hours of history is too short for the 4-hour rules")
	}
	if got, ok := toriTFOfTeam(StrategyTeam(tf.Strategy)); !ok || got.ID != "15m" {
		t.Fatal("team to timeframe")
	}
}

// One line through the same swings is watched once.
func TestToriWatchesEachLineOnce(t *testing.T) {
	watch, _ := toriScan(toriChart(199, 0), stratNow, 0, 0)
	for i := range watch {
		for j := i + 1; j < len(watch); j++ {
			shared := 0
			for _, a := range watch[i].Taps {
				for _, b := range watch[j].Taps {
					if a.Equal(b) {
						shared++
					}
				}
			}
			if shared >= 2 {
				t.Fatalf("duplicate lines: %+v and %+v", watch[i], watch[j])
			}
		}
	}
}

// A line broken a bar ago is kept as a recent break (and isn't traded
// again); new candles replace the forming one.
func TestToriRecentBreakAndMerge(t *testing.T) {
	cs := toriChart(200, 2)
	last := cs[len(cs)-1]
	cs = append(cs, capital.Candle{Time: last.Time.Add(toriStep), Open: last.Close, Close: last.Close + 0.5, High: last.Close + 1, Low: last.Close - 0.2})
	now := cs[len(cs)-1].Time.Add(toriStep)
	tf := ToriTFs[0]
	f := toriFind(tf, completed(cs, tf.Step, now))
	v := toriEvaluate(tf, f, cs[len(cs)-1].Close, cs[len(cs)-1].Close)
	if v.Setup != nil && v.Setup.Line.Side == "resistance" {
		t.Fatal("the break was a bar ago: no new trade")
	}
	found := false
	for _, l := range v.Broken {
		if l.Side == "resistance" && l.BrokenAt != nil && l.BrokenAt.Equal(last.Time) {
			found = true
		}
	}
	if !found {
		t.Fatalf("recent break not kept: %+v", v.Broken)
	}

	old := []capital.Candle{{Time: stratNow.Add(-2 * time.Hour), Close: 1}, {Time: stratNow.Add(-time.Hour), Close: 2}}
	m := mergeCandles(old, []capital.Candle{{Time: stratNow.Add(-time.Hour), Close: 3}, {Time: stratNow, Close: 4}})
	if len(m) != 3 || m[1].Close != 3 || m[2].Close != 4 {
		t.Fatalf("merge: %+v", m)
	}
}

// 4-hour bars are built from hourly ones from each session's open (after the
// daily break), as TradingView draws Capital.com's charts.
func TestSessionBars(t *testing.T) {
	day := time.Date(2026, 12, 30, 0, 0, 0, 0, time.UTC)
	var raw []capital.Candle
	// Session one: until 22:00 UTC (break 22:00-23:00), then from 23:00.
	for h := 0; h < 22; h++ {
		raw = append(raw, capital.Candle{Time: day.Add(time.Duration(h) * time.Hour), Open: 1, High: float64(h), Low: 1, Close: float64(h)})
	}
	for h := 23; h < 31; h++ {
		raw = append(raw, capital.Candle{Time: day.Add(time.Duration(h) * time.Hour), Open: 1, High: float64(h), Low: 1, Close: float64(h)})
	}
	bs := sessionBars(raw, 4*time.Hour, time.Hour)
	var starts []int
	for _, b := range bs {
		starts = append(starts, int(b.Time.Sub(day).Hours()))
	}
	want := []int{0, 4, 8, 12, 16, 20, 23, 27}
	if fmt.Sprint(starts) != fmt.Sprint(want) {
		t.Fatalf("starts %v, want %v", starts, want)
	}
	if bs[5].Close != 21 || bs[6].High != 26 {
		t.Fatalf("bars %+v", bs)
	}
}
