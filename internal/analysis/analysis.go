// Package analysis computes indicators and detects setups exactly as the
// research backtests did (ml/src/tradingbud_ml/tl_features.py), so a live
// signal means the same thing as a tested one. Parity is checked against
// Python output in analysis_test.go.
package analysis

import (
	"math"
	"time"

	"github.com/EfraHdz-git/tradingbud/internal/capital"
)

// EMA seeds with the simple mean of the first period values (NaN before).
func EMA(x []float64, period int) []float64 {
	out := nanSlice(len(x))
	if len(x) < period {
		return out
	}
	k := 2.0 / float64(period+1)
	out[period-1] = mean(x[:period])
	for i := period; i < len(x); i++ {
		out[i] = x[i]*k + out[i-1]*(1-k)
	}
	return out
}

// RSI with Wilder smoothing.
func RSI(close []float64, period int) []float64 {
	out := nanSlice(len(close))
	if len(close) <= period {
		return out
	}
	gains, losses := make([]float64, len(close)-1), make([]float64, len(close)-1)
	for i := 1; i < len(close); i++ {
		d := close[i] - close[i-1]
		if d > 0 {
			gains[i-1] = d
		} else {
			losses[i-1] = -d
		}
	}
	ag, al := mean(gains[:period]), mean(losses[:period])
	out[period] = rsiValue(ag, al)
	for i := period; i < len(gains); i++ {
		ag = (ag*float64(period-1) + gains[i]) / float64(period)
		al = (al*float64(period-1) + losses[i]) / float64(period)
		out[i+1] = rsiValue(ag, al)
	}
	return out
}

func rsiValue(ag, al float64) float64 {
	if al == 0 {
		return 100
	}
	return 100 - 100/(1+ag/al)
}

// ATR with Wilder smoothing.
func ATR(high, low, close []float64, period int) []float64 {
	n := len(close)
	out := nanSlice(n)
	if n <= period {
		return out
	}
	tr := make([]float64, n)
	tr[0] = high[0] - low[0]
	for i := 1; i < n; i++ {
		tr[i] = math.Max(high[i]-low[i], math.Max(math.Abs(high[i]-close[i-1]), math.Abs(low[i]-close[i-1])))
	}
	out[period] = mean(tr[1 : period+1])
	for i := period + 1; i < n; i++ {
		out[i] = (out[i-1]*float64(period-1) + tr[i]) / float64(period)
	}
	return out
}

// Bar is an OHLC bar with its UTC open time and the time it closes.
type Bar struct {
	Time     time.Time `json:"time"`
	ClosesAt time.Time `json:"closes_at"`
	Open     float64   `json:"open"`
	High     float64   `json:"high"`
	Low      float64   `json:"low"`
	Close    float64   `json:"close"`
	Hours    int       `json:"hours"`
}

// DailyFromHourly builds UTC-day bars from hourly candles, keeping days with
// at least 12 hourly bars (as the backtests did).
func DailyFromHourly(h []capital.Candle) []Bar {
	var out []Bar
	for _, c := range h {
		day := c.Time.UTC().Truncate(24 * time.Hour)
		if len(out) == 0 || !out[len(out)-1].Time.Equal(day) {
			out = append(out, Bar{Time: day, Open: c.Open, High: c.High, Low: c.Low})
		}
		b := &out[len(out)-1]
		b.High, b.Low = math.Max(b.High, c.High), math.Min(b.Low, c.Low)
		b.Close = c.Close
		b.ClosesAt = c.Time.Add(time.Hour)
		b.Hours++
	}
	kept := out[:0]
	for _, b := range out {
		if b.Hours >= 12 {
			kept = append(kept, b)
		}
	}
	return kept
}

// ClosedDaily builds UTC daily bars from hourly candles and drops the day
// still forming at now.
func ClosedDaily(h []capital.Candle, now time.Time) []Bar {
	bars := DailyFromHourly(h)
	for len(bars) > 0 && !bars[len(bars)-1].Time.Add(24*time.Hour).Before(now.Add(time.Second)) {
		bars = bars[:len(bars)-1]
	}
	return bars
}

// Bounce is an EMA bounce on one bar.
type Bounce struct {
	EMA        string  `json:"ema"` // EMA9, EMA21 or EMA50
	Direction  string  `json:"direction"`
	TouchDepth float64 `json:"touch_depth_atr"`
	SlopeATR   float64 `json:"ema_slope_atr"`
}

// Series holds the indicators for a run of bars.
type Series struct {
	Bars                         []Bar
	EMA9, EMA21, EMA50, RSI, ATR []float64
}

func Compute(bars []Bar) *Series {
	n := len(bars)
	o, h, l, c := make([]float64, n), make([]float64, n), make([]float64, n), make([]float64, n)
	for i, b := range bars {
		o[i], h[i], l[i], c[i] = b.Open, b.High, b.Low, b.Close
	}
	_ = o
	return &Series{Bars: bars, EMA9: EMA(c, 9), EMA21: EMA(c, 21), EMA50: EMA(c, 50),
		RSI: RSI(c, 14), ATR: ATR(h, l, c, 14)}
}

// Bounces returns the EMA bounces on bar i (TradeLab's EMA_BOUNCE rule):
// long when the low touches a rising EMA, the close is above it within 0.5 ATR
// and in the upper half of the bar; short is the mirror image.
func (s *Series) Bounces(i int) []Bounce {
	if i <= 0 || i >= len(s.Bars) {
		return nil
	}
	b, atr := s.Bars[i], s.ATR[i]
	rng := b.High - b.Low
	if math.IsNaN(atr) || atr <= 0 || rng <= 0 || math.IsNaN(s.RSI[i]) || math.IsNaN(s.EMA9[i]) ||
		math.IsNaN(s.EMA21[i]) || math.IsNaN(s.EMA50[i]) {
		return nil
	}
	var out []Bounce
	for _, e := range []struct {
		name string
		v    []float64
	}{{"EMA9", s.EMA9}, {"EMA21", s.EMA21}, {"EMA50", s.EMA50}} {
		ev, prev := e.v[i], e.v[i-1]
		if math.IsNaN(ev) || math.IsNaN(prev) {
			continue
		}
		slope := ev - prev
		dist := math.Abs(b.Close-ev) / atr
		if b.Low <= ev && b.Close > ev && dist < 0.5 && slope > 0 && b.Close >= b.Low+rng*0.5 {
			out = append(out, Bounce{EMA: e.name, Direction: "long", TouchDepth: (ev - b.Low) / atr, SlopeATR: slope / atr})
		}
		if b.High >= ev && b.Close < ev && dist < 0.5 && slope < 0 && b.Close <= b.Low+rng*0.5 {
			out = append(out, Bounce{EMA: e.name, Direction: "short", TouchDepth: (b.High - ev) / atr, SlopeATR: slope / atr})
		}
	}
	return out
}

// Swing is a confirmed 5-bar fractal high or low.
type Swing struct {
	Time  time.Time `json:"time"`
	Kind  string    `json:"kind"` // high or low
	Price float64   `json:"price"`
}

// Swings returns confirmed swing points (two bars on each side), oldest first.
func Swings(bars []Bar) []Swing {
	var out []Swing
	for j := 2; j+2 < len(bars); j++ {
		h, l := bars[j].High, bars[j].Low
		if h > bars[j-1].High && h > bars[j-2].High && h > bars[j+1].High && h > bars[j+2].High {
			out = append(out, Swing{Time: bars[j].Time, Kind: "high", Price: h})
		}
		if l < bars[j-1].Low && l < bars[j-2].Low && l < bars[j+1].Low && l < bars[j+2].Low {
			out = append(out, Swing{Time: bars[j].Time, Kind: "low", Price: l})
		}
	}
	return out
}

// FromCandles converts broker candles to bars of the given duration.
func FromCandles(cs []capital.Candle, d time.Duration) []Bar {
	out := make([]Bar, len(cs))
	for i, c := range cs {
		out[i] = Bar{Time: c.Time, ClosesAt: c.Time.Add(d), Open: c.Open, High: c.High, Low: c.Low, Close: c.Close, Hours: 1}
	}
	return out
}

func nanSlice(n int) []float64 {
	out := make([]float64, n)
	for i := range out {
		out[i] = math.NaN()
	}
	return out
}

func mean(x []float64) float64 {
	s := 0.0
	for _, v := range x {
		s += v
	}
	return s / float64(len(x))
}

// SMA is the simple moving average (NaN before the first full window).
func SMA(x []float64, period int) []float64 {
	out := nanSlice(len(x))
	if period <= 0 || len(x) < period {
		return out
	}
	var sum float64
	for i, v := range x {
		sum += v
		if i >= period {
			sum -= x[i-period]
		}
		if i >= period-1 {
			out[i] = sum / float64(period)
		}
	}
	return out
}

// StdDev is the rolling population standard deviation (NaN before the
// first full window), as Bollinger Bands use it.
func StdDev(x []float64, period int) []float64 {
	out := nanSlice(len(x))
	if period <= 0 || len(x) < period {
		return out
	}
	m := SMA(x, period)
	for i := period - 1; i < len(x); i++ {
		var ss float64
		for _, v := range x[i-period+1 : i+1] {
			d := v - m[i]
			ss += d * d
		}
		out[i] = math.Sqrt(ss / float64(period))
	}
	return out
}
