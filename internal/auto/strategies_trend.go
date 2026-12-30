package auto

import (
	"fmt"
	"math"
	"time"

	"github.com/EfraHdz-git/tradingbud/internal/analysis"
	"github.com/EfraHdz-git/tradingbud/internal/capital"
)

// Trend strategies added on 2026-12-30 at the owner's request: EMA bounces,
// break of structure and two trend followers. Paper only, hourly, completed
// candles, the league's common trade shape.

// emaBounce: the hourly trend is up (the EMA rising and above the slower one)
// and the last bar dipped to the EMA and closed back above it, after closes
// above it -> BUY; mirror for SELL.
func emaBounce(fast, slow, rise int) func(h, m15 []capital.Candle, price float64, now time.Time) (string, string) {
	return func(h, _ []capital.Candle, _ float64, now time.Time) (string, string) {
		h = completed(h, time.Hour, now)
		if len(h) < slow+rise+5 {
			return "", ""
		}
		c := closes(h)
		ef, es := analysis.EMA(c, fast), analysis.EMA(c, slow)
		i := len(c) - 1
		if !valid(ef[i], es[i], ef[i-rise]) {
			return "", ""
		}
		b := h[i]
		above, below := true, true
		for k := i - 3; k < i; k++ {
			above = above && h[k].Close > ef[k]
			below = below && h[k].Close < ef[k]
		}
		switch {
		case ef[i] > es[i] && ef[i] > ef[i-rise] && above && b.Low <= ef[i] && b.Close > ef[i]:
			return "BUY", fmt.Sprintf("uptrend, bounced off the hourly EMA%d %s", fast, num(ef[i]))
		case ef[i] < es[i] && ef[i] < ef[i-rise] && below && b.High >= ef[i] && b.Close < ef[i]:
			return "SELL", fmt.Sprintf("downtrend, rejected at the hourly EMA%d %s", fast, num(ef[i]))
		}
		return "", ""
	}
}

// pivots are the swing highs (hi) and lows of bars with k bars on each side.
func pivots(cs []capital.Candle, k int) (hi, lo []int) {
	for i := k; i < len(cs)-k; i++ {
		isHi, isLo := true, true
		for j := i - k; j <= i+k; j++ {
			if j == i {
				continue
			}
			isHi = isHi && cs[j].High < cs[i].High
			isLo = isLo && cs[j].Low > cs[i].Low
		}
		if isHi {
			hi = append(hi, i)
		}
		if isLo {
			lo = append(lo, i)
		}
	}
	return hi, lo
}

// breakOfStructure: in an uptrend structure (the last swing low above the one
// before), the last hourly bar closes above the latest swing high for the
// first time -> BUY; mirror with lower highs -> SELL.
func breakOfStructure(h, _ []capital.Candle, _ float64, now time.Time) (string, string) {
	h = completed(h, time.Hour, now)
	n := len(h)
	if n < 40 {
		return "", ""
	}
	hi, lo := pivots(h[:n-1], 2)
	if len(hi) < 2 || len(lo) < 2 {
		return "", ""
	}
	sh, sl := h[hi[len(hi)-1]].High, h[lo[len(lo)-1]].Low
	last, prev := h[n-1], h[n-2]
	switch {
	case h[lo[len(lo)-1]].Low > h[lo[len(lo)-2]].Low && last.Close > sh && prev.Close <= sh:
		return "BUY", fmt.Sprintf("higher low, then an hourly close above the swing high %s", num(sh))
	case h[hi[len(hi)-1]].High < h[hi[len(hi)-2]].High && last.Close < sl && prev.Close >= sl:
		return "SELL", fmt.Sprintf("lower high, then an hourly close below the swing low %s", num(sl))
	}
	return "", ""
}

// emaCross: the hourly EMA20 crosses the EMA50 on the last bar, with the close
// on the same side -> the cross's direction.
func emaCross(h, _ []capital.Candle, _ float64, now time.Time) (string, string) {
	h = completed(h, time.Hour, now)
	if len(h) < 60 {
		return "", ""
	}
	c := closes(h)
	e20, e50 := analysis.EMA(c, 20), analysis.EMA(c, 50)
	i := len(c) - 1
	if !valid(e20[i], e50[i], e20[i-1], e50[i-1]) {
		return "", ""
	}
	switch {
	case e20[i-1] <= e50[i-1] && e20[i] > e50[i] && c[i] > e20[i]:
		return "BUY", fmt.Sprintf("hourly EMA20 crossed above the EMA50 %s", num(e50[i]))
	case e20[i-1] >= e50[i-1] && e20[i] < e50[i] && c[i] < e20[i]:
		return "SELL", fmt.Sprintf("hourly EMA20 crossed below the EMA50 %s", num(e50[i]))
	}
	return "", ""
}

// supertrendFlip: the hourly Supertrend(10, 3) turns up (BUY) or down (SELL)
// on the last bar.
func supertrendFlip(h, _ []capital.Candle, _ float64, now time.Time) (string, string) {
	h = completed(h, time.Hour, now)
	n := len(h)
	if n < 40 {
		return "", ""
	}
	hs, ls, cs := make([]float64, n), make([]float64, n), closes(h)
	for i, b := range h {
		hs[i], ls[i] = b.High, b.Low
	}
	atr := analysis.ATR(hs, ls, cs, 10)
	up := make([]bool, n)
	var upper, lower float64
	started := false
	for i := 0; i < n; i++ {
		if math.IsNaN(atr[i]) {
			continue
		}
		mid := (hs[i] + ls[i]) / 2
		bu, bl := mid+3*atr[i], mid-3*atr[i]
		if !started {
			upper, lower, up[i], started = bu, bl, cs[i] > mid, true
			continue
		}
		if bu < upper || cs[i-1] > upper {
			upper = bu
		}
		if bl > lower || cs[i-1] < lower {
			lower = bl
		}
		switch {
		case !up[i-1] && cs[i] > upper:
			up[i] = true
		case up[i-1] && cs[i] < lower:
			up[i] = false
		default:
			up[i] = up[i-1]
		}
	}
	if math.IsNaN(atr[n-2]) {
		return "", ""
	}
	switch {
	case up[n-1] && !up[n-2]:
		return "BUY", fmt.Sprintf("hourly Supertrend turned up (close %s)", num(cs[n-1]))
	case !up[n-1] && up[n-2]:
		return "SELL", fmt.Sprintf("hourly Supertrend turned down (close %s)", num(cs[n-1]))
	}
	return "", ""
}
