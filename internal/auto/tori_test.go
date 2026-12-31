package auto

import (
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

// A rising line above the price isn't Tori's setup: not watched, not traded.
func TestToriIgnoresRisingResistance(t *testing.T) {
	cs := toriChartSlope(toriStep, 200, 2, 0.1)
	px := cs[len(cs)-1].Close
	watch, s := toriScan(cs, stratNow, px, px)
	if s != nil && s.Dir == "BUY" {
		t.Fatalf("rising resistance traded: %+v", s)
	}
	for _, l := range watch {
		if l.Side == "resistance" && l.Slope > 0 {
			t.Fatalf("rising resistance watched: %+v", l)
		}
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
