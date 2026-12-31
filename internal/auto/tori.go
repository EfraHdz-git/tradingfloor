package auto

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"time"

	"github.com/EfraHdz-git/tradingbud/internal/analysis"
	"github.com/EfraHdz-git/tradingbud/internal/brokers"
	"github.com/EfraHdz-git/tradingbud/internal/capital"
	"github.com/EfraHdz-git/tradingbud/internal/store"
)

// Tori Trades' trend line strategy (swing trading, 4-hour chart), from the
// checklist the owner shared on 2026-12-30, made mechanical. Paper only.
// Reworked the same day after the owner shared Tori's own charts: her lines
// run for months to years across the major swings, at any slope, on either
// side of the price, and she watches them however far the price is.
//
//   - Lines through the major 4-hour swing highs (above the price) or lows
//     (below it), from about two years of history.
//   - A+ line: 3 or more taps (wicks within 0.3 ATR), 6+ candles apart and
//     spread along the line, more than 3 weeks long, under 45 degrees on a
//     3-month chart, and no 4-hour close beyond it (wicks may poke 0.5 ATR).
//   - Entry: the first 4-hour close past the line.
//   - Stop: on the "safety line" (the nearest line on the other side) where
//     the 4th candle after the break would touch it.
//   - Target: the first support/resistance level (a cluster of major swings,
//     her yellow lines) giving at least 2R.
//   - One trade per trend line.
//
// Measuring "45 degrees on a 3-month chart": over the last 90 days of bars (N
// bars, price range R) on a 16:10 chart, a line is under 45 degrees when its
// slope per bar times N/R is below 1.6.

const (
	toriStrategy     = "tori_trendline"
	toriStep         = 4 * time.Hour
	toriMinTaps      = 3
	toriSpacing      = 6
	toriTapTol       = 0.3 // ATRs
	toriWickTol      = 0.5 // ATRs a wick may poke through the line
	toriMaxScreen    = 1.6
	toriStopAfter    = 4
	toriMinRR        = 2.0
	toriMaxStopATR   = 5.0 // a safety line farther than this: the 10-bar swing instead (8 until 2026-12-31: stops ran weeks wide)
	toriWatchPerSide = 2
	toriLevelsEach   = 3 // levels shown above and below the price
)

// ToriTF is one timeframe the strategy runs on. The 4-hour one is Tori's; the
// 15-minute one (the owner's request of 2026-12-30, for more data) scales her
// time rules by 16 (3 weeks -> 1.3 days, the 3-month chart -> 5.6 days, the
// 30-day hold -> 45 hours, two years of history -> 45 days) and keeps the
// candle counts.
type ToriTF struct {
	ID         string        `json:"id"` // "4h", "15m"
	Label      string        `json:"label"`
	Strategy   string        `json:"strategy"`
	Title      string        `json:"title"`
	Step       time.Duration `json:"-"`
	Resolution string        `json:"-"`
	// Source, when set, is the resolution read instead, built into session
	// bars of Step (the 4-hour candles as TradingView draws Capital.com's:
	// from each session's open, not from midnight UTC as Capital's API does).
	Source      string        `json:"-"`
	SourceStep  time.Duration `json:"-"`
	History     time.Duration `json:"-"` // read once, then kept up to date
	MinSpan     time.Duration `json:"-"`
	Window      time.Duration `json:"-"` // the "3-month chart"
	RecentBreak time.Duration `json:"-"` // broken lines kept on the chart this long
	MajorK      int           `json:"-"` // a major swing: the extreme of k bars each side
	HoldMin     int           `json:"-"`
	Key         string        `json:"-"` // the setting holding its watch
}

// ToriTFs are the timeframes, Tori's first.
var ToriTFs = []ToriTF{
	{ID: "4h", Label: "4-hour", Strategy: toriStrategy, Title: "Tori Trades trend line (4h)", Step: 4 * time.Hour,
		Resolution: "HOUR_4", Source: "HOUR", SourceStep: time.Hour, History: 730 * 24 * time.Hour, MinSpan: 21 * 24 * time.Hour, Window: 90 * 24 * time.Hour,
		RecentBreak: 30 * 24 * time.Hour, MajorK: 12, HoldMin: 30 * 24 * 60, Key: "tori_watch"},
	{ID: "15m", Label: "15-minute", Strategy: toriStrategy + "_15m", Title: "Tori Trades trend line (15m)", Step: 15 * time.Minute,
		Resolution: "MINUTE_15", History: 730 * 24 * time.Hour / 16, MinSpan: 21 * 24 * time.Hour / 16, Window: 90 * 24 * time.Hour / 16,
		RecentBreak: 30 * 24 * time.Hour / 16, MajorK: 12, HoldMin: 30 * 24 * 60 / 16, Key: "tori_watch_15m"},
}

// toriTF finds a timeframe by id (the 4-hour one by default).
func toriTF(id string) ToriTF {
	for _, t := range ToriTFs {
		if t.ID == id {
			return t
		}
	}
	return ToriTFs[0]
}

// toriTFOfTeam is the timeframe a strategy team trades.
func toriTFOfTeam(team string) (ToriTF, bool) {
	for _, t := range ToriTFs {
		if StrategyTeam(t.Strategy) == team {
			return t, true
		}
	}
	return ToriTF{}, false
}

// ToriMarkets are the markets the strategy trades: commodities only, as Tori
// does (the owner's decision of 2026-12-31: no forex, no indices).
var ToriMarkets = map[string]bool{"GOLD": true, "SILVER": true, "OIL_CRUDE": true, "NATURALGAS": true, "COPPER": true, "PLATINUM": true}

// ToriExtraMarkets are the strategy's markets that the screener doesn't read
// (Platinum, one of Tori's); only this strategy reads them, on paper.
var ToriExtraMarkets = []string{"PLATINUM"}

// ToriLine is a trend line: price at bar index i is P1 + (i - index of T1) *
// Slope. Side "resistance" runs through swing highs (the price below it; a
// close above breaks it, a buy), "support" through swing lows.
type ToriLine struct {
	Side     string      `json:"side"`
	Kind     string      `json:"kind"` // "trend" or "safety"
	T1       time.Time   `json:"t1"`
	P1       float64     `json:"p1"`
	T2       time.Time   `json:"t2"`
	P2       float64     `json:"p2"`
	Slope    float64     `json:"slope_per_bar"`
	Taps     []time.Time `json:"taps"`
	Days     float64     `json:"days"`
	Grade    string      `json:"grade"`
	Now      float64     `json:"now"`     // the line's price at the last closed bar
	Gap      float64     `json:"gap_atr"` // last close to the line, in ATRs (positive: not broken)
	Key      string      `json:"key"`
	BrokenAt *time.Time  `json:"broken_at,omitempty"` // the bar that closed through it
	i1, i2   int
	broke    int // index of the breaking bar, -1 if holding
}

func (l ToriLine) at(i int) float64 { return l.P1 + float64(i-l.i1)*l.Slope }

// ToriLevel is a horizontal support/resistance level: a cluster of major
// swings (Tori's yellow lines).
type ToriLevel struct {
	Price   float64 `json:"price"`
	Touches int     `json:"touches"`
}

// ToriSetup is a break of an A+ line on the last closed bar.
type ToriSetup struct {
	Dir        string    `json:"direction"`
	Line       ToriLine  `json:"line"`
	Safety     *ToriLine `json:"safety,omitempty"`
	BreakAt    time.Time `json:"break_at"` // the breaking bar's open time
	BreakClose float64   `json:"break_close"`
	Stop       float64   `json:"stop"`
	StopHow    string    `json:"stop_how"`
	Target     float64   `json:"target"`
	TargetHow  string    `json:"target_how"`
	Why        string    `json:"why"`
}

// toriFound is the heavy part of a scan (every line and level), kept until a
// new bar closes.
type toriFound struct {
	lastBar time.Time
	n       int
	atr     float64
	winLo   float64 // the 3-month chart's price range
	winHi   float64
	lines   []ToriLine
	levels  []ToriLevel
	cs      []capital.Candle // the completed bars it was built from
}

// toriFind builds every A+ line (holding, or broken at some bar) and the
// levels from completed bars.
func toriFind(tf ToriTF, cs []capital.Candle) *toriFound {
	n := len(cs)
	f := &toriFound{n: n, cs: cs}
	if n < 130 {
		return f
	}
	f.lastBar = cs[n-1].Time
	hs, ls, cl := make([]float64, n), make([]float64, n), closes(cs)
	for i, c := range cs {
		hs[i], ls[i] = c.High, c.Low
	}
	atrs := analysis.ATR(hs, ls, cl, 14)
	atr := atrs[n-1]
	if math.IsNaN(atr) || atr <= 0 {
		return f
	}
	f.atr = atr
	w0 := n - 1
	for w0 > 0 && cs[n-1].Time.Sub(cs[w0-1].Time) <= tf.Window {
		w0--
	}
	hi, lo := math.Inf(-1), math.Inf(1)
	for i := w0; i < n; i++ {
		hi, lo = math.Max(hi, hs[i]), math.Min(ls[i], lo)
	}
	rng, nWin := hi-lo, float64(n-w0)
	if rng <= 0 {
		return f
	}
	f.winLo, f.winHi = lo, hi
	majHi, majLo := pivots(cs, tf.MajorK)
	minHi, minLo := pivots(cs, 3)

	build := func(side string, anchors, taps []int) []ToriLine {
		var out []ToriLine
		for a := 0; a < len(anchors); a++ {
			for b := a + 1; b < len(anchors); b++ {
				i1, i2 := anchors[a], anchors[b]
				if i2-i1 < toriSpacing {
					continue
				}
				p1, p2 := hs[i1], hs[i2]
				if side == "support" {
					p1, p2 = ls[i1], ls[i2]
				}
				l := ToriLine{Side: side, Kind: "trend", T1: cs[i1].Time, P1: p1, T2: cs[i2].Time, P2: p2,
					Slope: (p2 - p1) / float64(i2-i1), i1: i1, i2: i2, broke: -1}
				if math.Abs(l.Slope)*nWin/rng >= toriMaxScreen {
					continue
				}
				ok := true
				for k := i1; k < n; k++ {
					v := l.at(k)
					var through, wick bool
					if side == "resistance" {
						through, wick = cl[k] > v, hs[k] > v+toriWickTol*atr
					} else {
						through, wick = cl[k] < v, ls[k] < v-toriWickTol*atr
					}
					if through {
						if k <= i2 {
							ok = false
						} else {
							l.broke = k
						}
						break
					}
					if wick {
						ok = false
						break
					}
				}
				if !ok {
					continue
				}
				end := n
				if l.broke >= 0 {
					end = l.broke
				}
				gap := max(toriSpacing, (end-i1)/8)
				last := -gap
				for _, k := range taps {
					if k < i1 || k >= end {
						continue
					}
					px := hs[k]
					if side == "support" {
						px = ls[k]
					}
					if math.Abs(px-l.at(k)) <= toriTapTol*atr && k-last >= gap {
						l.Taps, last = append(l.Taps, cs[k].Time), k
					}
				}
				if len(l.Taps) < toriMinTaps || cs[end-1].Time.Sub(l.T1) < tf.MinSpan {
					continue
				}
				l.Days = cs[end-1].Time.Sub(l.T1).Hours() / 24
				l.Grade = "A+"
				l.Key = fmt.Sprintf("%s:%d:%d", side, cs[i1].Time.Unix(), cs[i2].Time.Unix())
				if l.broke >= 0 {
					t := cs[l.broke].Time
					l.BrokenAt = &t
				}
				out = append(out, l)
			}
		}
		// Best first: most taps, then the longest. The same line through
		// slightly different swings counts once (two shared taps).
		sort.SliceStable(out, func(x, y int) bool {
			if len(out[x].Taps) != len(out[y].Taps) {
				return len(out[x].Taps) > len(out[y].Taps)
			}
			return out[x].i1 < out[y].i1
		})
		var best []ToriLine
		for _, l := range out {
			dup := false
			for _, k := range best {
				shared := 0
				for _, a := range l.Taps {
					for _, b := range k.Taps {
						if a.Equal(b) {
							shared++
						}
					}
				}
				if shared >= 2 {
					dup = true
					break
				}
			}
			if !dup {
				best = append(best, l)
			}
		}
		return best
	}
	f.lines = append(build("resistance", majHi, minHi), build("support", majLo, minLo)...)

	// Levels: major swing prices clustered within 1.5 ATR, touched twice or more.
	var px []float64
	for _, k := range majHi {
		px = append(px, hs[k])
	}
	for _, k := range majLo {
		px = append(px, ls[k])
	}
	sort.Float64s(px)
	for i := 0; i < len(px); {
		j, sum := i, 0.0
		for j < len(px) && px[j]-px[i] <= 1.5*atr {
			sum += px[j]
			j++
		}
		if j-i >= 2 {
			f.levels = append(f.levels, ToriLevel{Price: sum / float64(j-i), Touches: j - i})
		}
		i = j
	}
	return f
}

// toriView is what a scan shows and trades.
type toriView struct {
	Watch  []ToriLine
	Broken []ToriLine
	Levels []ToriLevel
	Setup  *ToriSetup
}

// toriEvaluate turns the found lines into the watch list, the recent breaks,
// the nearby levels and a trade on a break of the last bar.
func toriEvaluate(tf ToriTF, f *toriFound, buyPx, sellPx float64) toriView {
	var v toriView
	n := f.n
	if f.atr <= 0 || n < 130 {
		return v
	}
	cs, atr := f.cs, f.atr
	last := cs[n-1].Close
	finish := func(l ToriLine, i int) ToriLine {
		l.Now = l.at(i)
		if l.Side == "resistance" {
			l.Gap = (l.Now - cs[i].Close) / atr
		} else {
			l.Gap = (cs[i].Close - l.Now) / atr
		}
		return l
	}
	// Holding lines: the nearest two on each side.
	for _, side := range []string{"resistance", "support"} {
		var hold []ToriLine
		for _, l := range f.lines {
			if l.Side != side || l.broke >= 0 {
				continue
			}
			// Only lines on the 3-month chart's view (its range plus as much
			// again above and below): a line the price left far behind isn't
			// one she'd watch.
			if v := l.at(n - 1); v < f.winLo-(f.winHi-f.winLo) || v > f.winHi+(f.winHi-f.winLo) {
				continue
			}
			hold = append(hold, finish(l, n-1))
		}
		sort.SliceStable(hold, func(a, b int) bool { return hold[a].Gap < hold[b].Gap })
		if len(hold) > toriWatchPerSide {
			hold = hold[:toriWatchPerSide]
		}
		v.Watch = append(v.Watch, hold...)
	}
	// Recent breaks (the latest three), for the chart.
	for _, l := range f.lines {
		if l.broke >= 0 && cs[n-1].Time.Sub(cs[l.broke].Time) <= tf.RecentBreak {
			v.Broken = append(v.Broken, finish(l, l.broke))
		}
	}
	sort.SliceStable(v.Broken, func(a, b int) bool { return v.Broken[a].broke > v.Broken[b].broke })
	if len(v.Broken) > 3 {
		v.Broken = v.Broken[:3]
	}
	// Levels: the nearest three above and below the price.
	var above, below []ToriLevel
	for _, lv := range f.levels {
		if lv.Price >= last {
			above = append(above, lv)
		} else {
			below = append(below, lv)
		}
	}
	sort.Slice(above, func(a, b int) bool { return above[a].Price < above[b].Price })
	sort.Slice(below, func(a, b int) bool { return below[a].Price > below[b].Price })
	pick := func(ls []ToriLevel) []ToriLevel {
		var out []ToriLevel
		for _, lv := range ls {
			if len(out) == toriLevelsEach {
				break
			}
			if len(out) > 0 && math.Abs(lv.Price-out[len(out)-1].Price) < 2*atr {
				continue
			}
			out = append(out, lv)
		}
		return out
	}
	v.Levels = append(pick(above), pick(below)...)

	// A break on the last closed bar.
	for _, l := range f.lines {
		if l.broke != n-1 {
			continue
		}
		dir, px := "BUY", buyPx
		if l.Side == "support" {
			dir, px = "SELL", sellPx
		}
		if px <= 0 {
			continue
		}
		s := &ToriSetup{Dir: dir, Line: finish(l, n-1), BreakAt: cs[n-1].Time, BreakClose: cs[n-1].Close}
		sign := 1.0
		if dir == "SELL" {
			sign = -1
		}
		other := "support"
		if dir == "SELL" {
			other = "resistance"
		}
		at := n - 1 + toriStopAfter
		for _, sl := range f.lines {
			if sl.Side != other || sl.broke >= 0 {
				continue
			}
			stop := sl.at(at)
			if (px-stop)*sign < 0.3*atr || (px-stop)*sign > toriMaxStopATR*atr {
				continue
			}
			if s.Safety == nil || (stop-s.Stop)*sign > 0 {
				c := finish(sl, n-1)
				c.Kind = "safety"
				s.Safety, s.Stop = &c, stop
			}
		}
		if s.Safety != nil {
			s.StopHow = fmt.Sprintf("safety line where the 4th candle after the break would touch it (%s)", num(s.Stop))
		} else {
			x := cs[n-1].Close
			for k := n - 10; k < n; k++ {
				if dir == "BUY" {
					x = math.Min(x, cs[k].Low)
				} else {
					x = math.Max(x, cs[k].High)
				}
			}
			s.Stop = x - sign*0.1*atr
			s.StopHow = fmt.Sprintf("no safety line within %.0f ATR: beyond the 10-bar swing (%s)", toriMaxStopATR, num(s.Stop))
		}
		risk := (px - s.Stop) * sign
		if risk <= 0 {
			continue
		}
		best := math.NaN()
		for _, lv := range f.levels {
			if (lv.Price-px)*sign >= toriMinRR*risk && (math.IsNaN(best) || (lv.Price-best)*sign < 0) {
				best = lv.Price
			}
		}
		if !math.IsNaN(best) {
			s.Target = best
			s.TargetHow = fmt.Sprintf("first support/resistance at %.1fR (%s)", (best-px)*sign/risk, num(best))
		} else {
			s.Target = px + sign*toriMinRR*risk
			s.TargetHow = "no level 2R away: 2R"
		}
		word := "falling"
		if l.Slope > 0 {
			word = "rising"
		}
		cross := "above"
		if dir == "SELL" {
			cross = "below"
		}
		s.Why = fmt.Sprintf(tf.ID+" close %s a %s trend line (%d taps over %.0f days); stop on the %s, target %s",
			cross, word, len(l.Taps), l.Days, map[bool]string{true: "safety line", false: "10-bar swing"}[s.Safety != nil], s.TargetHow)
		v.Setup = s
		break
	}
	return v
}

// toriScan and toriScanTF: the watch list and a break, from candles (tests).
func toriScan(cs []capital.Candle, now time.Time, buyPx, sellPx float64) (watch []ToriLine, setup *ToriSetup) {
	return toriScanTF(ToriTFs[0], cs, now, buyPx, sellPx)
}

func toriScanTF(tf ToriTF, cs []capital.Candle, now time.Time, buyPx, sellPx float64) (watch []ToriLine, setup *ToriSetup) {
	v := toriEvaluate(tf, toriFind(tf, completed(cs, tf.Step, now)), buyPx, sellPx)
	return v.Watch, v.Setup
}

type toriCandles struct {
	raw     []capital.Candle // as read (hourly for the 4-hour timeframe)
	cs      []capital.Candle
	fetched time.Time
	found   *toriFound
}

// toriCandlesFor reads a market's candles for a timeframe: the whole history
// once, then the latest bars once a bar has closed (or, for the live chart,
// at most every 10 seconds).
func (e *Engine) toriCandlesFor(ctx context.Context, b brokers.Client, tf ToriTF, epic string, now time.Time, live bool) ([]capital.Candle, error) {
	key := tf.ID + "|" + epic
	res, step := tf.Resolution, tf.Step
	if tf.Source != "" {
		res, step = tf.Source, tf.SourceStep
	}
	e.toriMu.Lock()
	c, ok := e.toriCache[key]
	e.toriMu.Unlock()
	if ok && len(c.raw) > 0 {
		last := c.raw[len(c.raw)-1].Time
		fresh := now.Before(last.Add(step)) && now.Sub(c.fetched) < step
		if live {
			fresh = now.Sub(c.fetched) < 10*time.Second
		}
		if fresh {
			return c.cs, nil
		}
		recent, err := b.Candles(ctx, epic, res, 60)
		if err != nil {
			return c.cs, nil // keep what we have
		}
		c.raw = mergeCandles(c.raw, recent)
	} else {
		raw, err := b.CandlesRange(ctx, epic, res, now.Add(-tf.History), now)
		if err != nil || len(raw) < 130 {
			if r2, err2 := b.Candles(ctx, epic, res, 1000); err2 == nil && len(r2) > len(raw) {
				raw, err = r2, nil
			}
		}
		if err != nil {
			return nil, err
		}
		c = toriCandles{raw: raw}
	}
	c.cs = c.raw
	if tf.Source != "" {
		c.cs = sessionBars(c.raw, tf.Step, step)
	}
	c.fetched = now
	e.toriMu.Lock()
	if e.toriCache == nil {
		e.toriCache = map[string]toriCandles{}
	}
	if old, ok := e.toriCache[key]; ok && c.found == nil {
		c.found = old.found
	}
	e.toriCache[key] = c
	e.toriMu.Unlock()
	return c.cs, nil
}

// sessionBars builds bars of step from smaller bars of src, the way
// TradingView does: a session starts after a gap in trading (the daily break
// or the weekend), its bars run from the session's open, and the session's
// last bar may be short. (Capital.com's own 4-hour candles start at midnight
// UTC instead, so they don't match the charts the owner reads.)
func sessionBars(raw []capital.Candle, step, src time.Duration) []capital.Candle {
	var out []capital.Candle
	var open time.Time
	for i, c := range raw {
		if i == 0 || c.Time.Sub(raw[i-1].Time) > src {
			open = c.Time
		}
		start := open.Add(c.Time.Sub(open) / step * step)
		if n := len(out); n > 0 && out[n-1].Time.Equal(start) {
			o := &out[n-1]
			o.High, o.Low, o.Close, o.Volume = math.Max(o.High, c.High), math.Min(o.Low, c.Low), c.Close, o.Volume+c.Volume
			continue
		}
		out = append(out, capital.Candle{Time: start, Open: c.Open, High: c.High, Low: c.Low, Close: c.Close, Volume: c.Volume})
	}
	return out
}

// toriFoundFor is the lines and levels for a market, rebuilt only when a new
// bar has closed.
func (e *Engine) toriFoundFor(tf ToriTF, epic string, cs []capital.Candle, now time.Time) *toriFound {
	done := completed(cs, tf.Step, now)
	key := tf.ID + "|" + epic
	e.toriMu.Lock()
	c := e.toriCache[key]
	e.toriMu.Unlock()
	if c.found != nil && len(done) > 0 && c.found.lastBar.Equal(done[len(done)-1].Time) && c.found.n == len(done) {
		return c.found
	}
	f := toriFind(tf, done)
	e.toriMu.Lock()
	if cc, ok := e.toriCache[key]; ok {
		cc.found = f
		e.toriCache[key] = cc
	}
	e.toriMu.Unlock()
	return f
}

// mergeCandles adds newer bars (and the latest version of the forming one).
func mergeCandles(old, recent []capital.Candle) []capital.Candle {
	if len(recent) == 0 {
		return old
	}
	first := recent[0].Time
	k := len(old)
	for k > 0 && !old[k-1].Time.Before(first) {
		k--
	}
	out := append(append([]capital.Candle{}, old[:k]...), recent...)
	return out
}

// ToriWatch is what the strategy watches, saved at each scan for the page.
type ToriWatch struct {
	Updated time.Time             `json:"updated"`
	Markets map[string]ToriMarket `json:"markets"`
}

// ToriMarket is one market's lines.
type ToriMarket struct {
	LastClose float64     `json:"last_close"`
	LastBar   time.Time   `json:"last_bar"`
	ATR       float64     `json:"atr"`
	Lines     []ToriLine  `json:"lines"`           // holding: the nearest two above and below
	Broken    []ToriLine  `json:"broken"`          // broken lately (the latest three)
	Levels    []ToriLevel `json:"levels"`          // support/resistance near the price
	Break     *ToriSetup  `json:"break,omitempty"` // the last bar's break, if any
	Error     string      `json:"error,omitempty"` // why the market couldn't be read
}

// runTori checks every screened market (and Tori's own) for trend line
// breaks on each timeframe and opens a paper trade for each new one (one per
// line, ever).
func (e *Engine) runTori(ctx context.Context, uid string, s Season, views map[string]*marketView, now time.Time) int {
	if len(views) == 0 || e.Brokers == nil {
		return 0
	}
	b, err := e.Brokers.For(ctx, uid)
	if err != nil || b == nil {
		return 0
	}
	traded := map[string]bool{}  // team|line key
	openNow := map[string]bool{} // team|market|direction with a paper trade still open
	if ps, err := e.Store.Proposals(ctx, store.ProposalFilter{UserID: uid, Kind: store.KindStrategy, Since: now.Add(-200 * 24 * time.Hour)}); err == nil {
		for _, p := range ps {
			if _, ok := toriTFOfTeam(p.Team); !ok {
				continue
			}
			if p.PaperStatus == "open" || p.PaperStatus == "waiting" || p.PaperStatus == "none" {
				openNow[p.Team+"|"+p.Epic+"|"+p.Action] = true
			}
			var d struct {
				Tori *ToriSetup `json:"tori"`
			}
			if json.Unmarshal(p.Detail, &d) == nil && d.Tori != nil {
				traded[p.Team+"|"+d.Tori.Line.Key] = true
			}
		}
	}
	// Tori's own markets that the screener doesn't read: a quote is enough.
	all := map[string]*marketView{}
	for k, v := range views {
		if ToriMarkets[k] {
			all[k] = v
		}
	}
	quoteErr := map[string]string{}
	for _, epic := range ToriExtraMarkets {
		if all[epic] != nil {
			continue
		}
		q, err := b.Quote(ctx, epic)
		if err != nil {
			quoteErr[epic] = "Capital.com: " + err.Error()
			continue
		}
		if !tradeable(q.MarketStatus) {
			continue
		}
		all[epic] = &marketView{Epic: epic, Bid: q.Bid, Offer: q.Offer, ATR15: math.Max(q.Offer-q.Bid, q.Offer*0.0005)}
	}
	n := 0
	for _, tf := range ToriTFs {
		var w ToriWatch
		_, _ = e.Store.Setting(ctx, uid, tf.Key, &w)
		if w.Markets == nil {
			w.Markets = map[string]ToriMarket{}
		}
		w.Updated = now
		for k := range w.Markets {
			if !ToriMarkets[k] {
				delete(w.Markets, k) // forex and indices: no longer traded
			}
		}
		for epic, msg := range quoteErr {
			w.Markets[epic] = ToriMarket{Error: msg}
		}
		team := StrategyTeam(tf.Strategy)
		for epic, v := range all {
			if v == nil || v.Bid <= 0 {
				continue
			}
			cs, err := e.toriCandlesFor(ctx, b, tf, epic, now, false)
			if err != nil {
				w.Markets[epic] = ToriMarket{Error: tf.Label + " candles: " + err.Error()}
				continue
			}
			f := e.toriFoundFor(tf, epic, cs, now)
			tv := toriEvaluate(tf, f, v.Offer, v.Bid)
			setup := tv.Setup
			m := ToriMarket{Lines: tv.Watch, Broken: tv.Broken, Levels: tv.Levels, Break: setup, ATR: f.atr}
			if done := completed(cs, tf.Step, now); len(done) > 0 {
				m.LastClose, m.LastBar = done[len(done)-1].Close, done[len(done)-1].Time
			}
			w.Markets[epic] = m
			// Only a break on the bar that closed last (within one bar), once per line.
			// One trade per line, and one open trade per market and direction:
			// two lines breaking together are one setup, not two.
			if setup == nil || traded[team+"|"+setup.Line.Key] || openNow[team+"|"+epic+"|"+setup.Dir] ||
				now.Sub(setup.BreakAt.Add(tf.Step)) > tf.Step {
				continue
			}
			traded[team+"|"+setup.Line.Key] = true
			openNow[team+"|"+epic+"|"+setup.Dir] = true
			if e.openToriTrade(ctx, uid, s, tf, v, setup, now) == nil {
				n++
			}
		}
		_ = e.Store.PutSetting(ctx, uid, tf.Key, w)
	}
	return n
}

func (e *Engine) openToriTrade(ctx context.Context, uid string, s Season, tf ToriTF, v *marketView, t *ToriSetup, now time.Time) error {
	r := &store.Round{UserID: uid, Season: s.Number, Epic: v.Epic, Trigger: TriggerStrategy, Status: "decided",
		Labels: map[string]string{}}
	if err := e.Store.SaveRound(ctx, r); err != nil {
		return err
	}
	px := v.Offer
	if t.Dir == "SELL" {
		px = v.Bid
	}
	d, _ := json.Marshal(map[string]any{"tori": t})
	p := &store.Proposal{RoundID: r.ID, UserID: uid, Season: s.Number, Team: StrategyTeam(tf.Strategy), Epic: v.Epic,
		Action: t.Dir, EntryMin: px - v.ATR15, EntryMax: px + v.ATR15, Stop: t.Stop, Target: t.Target,
		MaxHoldMin: tf.HoldMin, Thesis: tf.Title + ": " + t.Why, Detail: d, Valid: true, PaperStatus: "none",
		Kind: store.KindStrategy}
	openPaper(p, &capital.Quote{Epic: v.Epic, Bid: v.Bid, Offer: v.Offer}, nil, now)
	return e.Store.SaveProposal(ctx, p)
}

// ToriTrade is one of the strategy's paper trades, for the page.
type ToriTrade struct {
	ID         string     `json:"id"`
	TF         string     `json:"tf"`
	Epic       string     `json:"epic"`
	Action     string     `json:"action"`
	Entry      float64    `json:"entry"`
	Stop       float64    `json:"stop"`
	Target     float64    `json:"target"`
	Status     string     `json:"status"`
	Exit       *float64   `json:"exit,omitempty"`
	ExitReason string     `json:"exit_reason,omitempty"`
	R          *float64   `json:"r,omitempty"`
	OpenedAt   time.Time  `json:"opened_at"`
	ClosedAt   *time.Time `json:"closed_at,omitempty"`
	Why        string     `json:"why"`
	Setup      *ToriSetup `json:"setup,omitempty"`
}

// ToriBoard is the Tori page: the lines watched per market and the trades.
type ToriBoard struct {
	Watches map[string]ToriWatch `json:"watches"` // by timeframe id
	TFs     []ToriTF             `json:"timeframes"`
	Trades  []ToriTrade          `json:"trades"`
	Rules   []string             `json:"rules"`
}

// ToriRules are the checklist as the strategy applies it.
var ToriRules = []string{
	"Commodities only, as Tori trades: gold, silver, crude oil, natural gas, copper and platinum",
	"One open trade per market and direction: lines breaking together are one setup",
	"Lines through the major 4-hour swing highs (above the price) or lows (below it), from about two years of history, at any slope; the two nearest on each side are watched, however far",
	"A+ line: 3+ taps (wicks within 0.3 ATR), 6+ candles between taps and spread along the line (an eighth of its length apart), more than 3 weeks long, under 45 degrees on a 3-month chart, no 4-hour close beyond it (wicks may poke 0.5 ATR)",
	"Entry: the first 4-hour close past an A+ line (a close above a line over the price buys, below a line under the price sells)",
	"Stop: on the safety line (the nearest line on the other side) where the 4th candle after the break would touch it; if none within 5 ATR, beyond the 10-bar swing",
	"Target: the first support/resistance level (a cluster of major swings, the yellow lines) giving at least 2R",
	"One trade per trend line; paper only; at most 30 days",
	"Also on the 15-minute chart with her time rules divided by 16 (3 weeks -> 1.3 days, 3-month chart -> 5.6 days, two years of history -> 45 days, 30-day hold -> 45 hours)",
}

func (e *Engine) toriTrades(ctx context.Context, uid, epic string, now time.Time) []ToriTrade {
	ps, err := e.Store.Proposals(ctx, store.ProposalFilter{UserID: uid, Kind: store.KindStrategy, Since: now.Add(-200 * 24 * time.Hour)})
	if err != nil {
		return nil
	}
	out := []ToriTrade{}
	for _, p := range ps {
		tf, ok := toriTFOfTeam(p.Team)
		if !ok || (epic != "" && p.Epic != epic) {
			continue
		}
		t := ToriTrade{ID: p.ID, TF: tf.ID, Epic: p.Epic, Action: p.Action, Entry: p.Entry, Stop: p.Stop, Target: p.Target,
			Status: p.PaperStatus, Exit: p.Exit, ExitReason: p.ExitReason, R: p.R, OpenedAt: p.CreatedAt, ClosedAt: p.ClosedAt, Why: p.Thesis}
		if p.InitStop != 0 {
			t.Stop = p.InitStop
		}
		var d struct {
			Tori *ToriSetup `json:"tori"`
		}
		if json.Unmarshal(p.Detail, &d) == nil {
			t.Setup = d.Tori
		}
		out = append(out, t)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].OpenedAt.After(out[j].OpenedAt) })
	return out
}

// ToriBoardFor is the page's data.
func (e *Engine) ToriBoardFor(ctx context.Context, uid string) (*ToriBoard, error) {
	out := &ToriBoard{Watches: map[string]ToriWatch{}, TFs: ToriTFs, Trades: e.toriTrades(ctx, uid, "", e.now()), Rules: ToriRules}
	for _, tf := range ToriTFs {
		var w ToriWatch
		if _, err := e.Store.Setting(ctx, uid, tf.Key, &w); err != nil {
			return nil, err
		}
		if w.Markets == nil {
			w.Markets = map[string]ToriMarket{}
		}
		out.Watches[tf.ID] = w
	}
	return out, nil
}

// ToriBar is one 4-hour candle for the chart.
type ToriBar struct {
	T time.Time `json:"t"`
	O float64   `json:"o"`
	H float64   `json:"h"`
	L float64   `json:"l"`
	C float64   `json:"c"`
}

// ToriChart is one market's chart with its lines, levels and trades. With
// since set, only the bars from then on (the live chart's refresh).
type ToriChart struct {
	Epic    string      `json:"epic"`
	TF      string      `json:"tf"`
	Bars    []ToriBar   `json:"bars"`
	Partial bool        `json:"partial"` // only the bars since the time asked
	Lines   []ToriLine  `json:"lines"`
	Broken  []ToriLine  `json:"broken"`
	Levels  []ToriLevel `json:"levels"`
	Trades  []ToriTrade `json:"trades"`
	Updated time.Time   `json:"updated"` // when the lines were last checked
	Fetched time.Time   `json:"fetched"` // when the candles were read
}

// ToriChartFor reads a market's candles (the strategy's own cache; live
// refreshes the latest bars, at most every 10 seconds) and adds the lines,
// levels and trades.
func (e *Engine) ToriChartFor(ctx context.Context, uid, epic, tfID string, since time.Time, live bool) (*ToriChart, error) {
	tf := toriTF(tfID)
	if e.Brokers == nil {
		return nil, fmt.Errorf("no broker connected")
	}
	b, err := e.Brokers.For(ctx, uid)
	if err != nil {
		return nil, err
	}
	now := e.now().UTC()
	cs, err := e.toriCandlesFor(ctx, b, tf, epic, now, live)
	if err != nil {
		return nil, err
	}
	out := &ToriChart{Epic: epic, TF: tf.ID, Lines: []ToriLine{}, Broken: []ToriLine{}, Levels: []ToriLevel{},
		Trades: []ToriTrade{}, Bars: []ToriBar{}, Partial: !since.IsZero(), Fetched: now}
	for _, t := range e.toriTrades(ctx, uid, epic, now) {
		if t.TF == tf.ID {
			out.Trades = append(out.Trades, t)
		}
	}
	for _, c := range cs {
		if since.IsZero() || !c.Time.Before(since) {
			out.Bars = append(out.Bars, ToriBar{c.Time, c.Open, c.High, c.Low, c.Close})
		}
	}
	var w ToriWatch
	if _, err := e.Store.Setting(ctx, uid, tf.Key, &w); err == nil {
		out.Updated = w.Updated
		if m, ok := w.Markets[epic]; ok {
			if m.Lines != nil {
				out.Lines = m.Lines
			}
			if m.Broken != nil {
				out.Broken = m.Broken
			}
			if m.Levels != nil {
				out.Levels = m.Levels
			}
		}
	}
	return out, nil
}
