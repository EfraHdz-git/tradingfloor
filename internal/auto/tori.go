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
//
//   - A+ trend line: 3 or more taps (wicks within a quarter ATR of the line),
//     6+ candles between taps, more than 3 weeks from the first tap, under 45
//     degrees on a 3-month chart, and no 4-hour close beyond it until the break.
//   - Entry: the first 4-hour close past the line.
//   - Stop: on the "safety line" (the supporting line on the other side) where
//     the 4th candle after the break would touch it.
//   - Target: the first support/resistance level (a 4-hour swing) giving at
//     least 2R.
//   - One trade per trend line.
//
// Measuring "45 degrees on a 3-month chart": over the last 90 days of bars (N
// bars, price range R) on a 16:10 chart, a line is under 45 degrees when its
// slope per bar times N/R is below 1.6.

const (
	toriStrategy  = "tori_trendline"
	toriStep      = 4 * time.Hour
	toriMinTaps   = 3
	toriSpacing   = 6
	toriTapTol    = 0.25 // ATRs
	toriWickTol   = 0.5  // ATRs a wick may poke through the line
	toriMaxScreen = 1.6
	toriWatchGap  = 5.0 // ATRs: lines farther from the price aren't watched
	toriStopAfter = 4
	toriMinRR     = 2.0
)

// ToriTF is one timeframe the strategy runs on. The 4-hour one is Tori's; the
// 15-minute one (the owner's request of 2026-12-30, for more data) scales her
// time rules by 16 (3 weeks -> 1.3 days, the 3-month chart -> 5.6 days, the
// 30-day hold -> 45 hours) and keeps the candle counts (taps, spacing, the
// 4th candle for the stop).
type ToriTF struct {
	ID         string        `json:"id"` // "4h", "15m"
	Label      string        `json:"label"`
	Strategy   string        `json:"strategy"`
	Title      string        `json:"title"`
	Step       time.Duration `json:"-"`
	Resolution string        `json:"-"`
	Bars       int           `json:"-"`
	MinSpan    time.Duration `json:"-"`
	Window     time.Duration `json:"-"` // the "3-month chart"
	HoldMin    int           `json:"-"`
	Key        string        `json:"-"` // the setting holding its watch
}

// ToriTFs are the timeframes, Tori's first.
var ToriTFs = []ToriTF{
	{ID: "4h", Label: "4-hour", Strategy: toriStrategy, Title: "Tori Trades trend line (4h)", Step: 4 * time.Hour,
		Resolution: "HOUR_4", Bars: 700, MinSpan: 21 * 24 * time.Hour, Window: 90 * 24 * time.Hour, HoldMin: 30 * 24 * 60, Key: "tori_watch"},
	{ID: "15m", Label: "15-minute", Strategy: toriStrategy + "_15m", Title: "Tori Trades trend line (15m)", Step: 15 * time.Minute,
		Resolution: "MINUTE_15", Bars: 800, MinSpan: 21 * 24 * time.Hour / 16, Window: 90 * 24 * time.Hour / 16, HoldMin: 30 * 24 * 60 / 16, Key: "tori_watch_15m"},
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

// ToriExtraMarkets are Tori's markets that the screener doesn't trade (her
// list: Platinum, WTI crude, Gold and the Dow; crude and gold are already
// screened). Only this strategy reads them, on paper.
var ToriExtraMarkets = []string{"US30", "PLATINUM"}

// ToriLine is a trend line on the 4-hour chart: price at bar index i is
// P1 + (i - index of T1) * Slope.
type ToriLine struct {
	Side   string      `json:"side"` // "resistance" (above price) or "support"
	Kind   string      `json:"kind"` // "trend" or "safety"
	T1     time.Time   `json:"t1"`
	P1     float64     `json:"p1"`
	T2     time.Time   `json:"t2"`
	P2     float64     `json:"p2"`
	Slope  float64     `json:"slope_per_bar"`
	Taps   []time.Time `json:"taps"`
	Days   float64     `json:"days"`
	Grade  string      `json:"grade"`   // "A+" (3+ taps) or "B" (2 taps)
	Now    float64     `json:"now"`     // the line's price at the last closed bar
	Gap    float64     `json:"gap_atr"` // last close to the line, in ATRs (positive: not broken)
	Key    string      `json:"key"`
	i1, i2 int
}

func (l ToriLine) at(i int) float64 { return l.P1 + float64(i-l.i1)*l.Slope }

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

// toriScan finds the A+ lines still holding at the last closed bar (to
// watch) and a break on that bar, if any, given entry prices for each side.
func toriScan(cs []capital.Candle, now time.Time, buyPx, sellPx float64) (watch []ToriLine, setup *ToriSetup) {
	return toriScanTF(ToriTFs[0], cs, now, buyPx, sellPx)
}

func toriScanTF(tf ToriTF, cs []capital.Candle, now time.Time, buyPx, sellPx float64) (watch []ToriLine, setup *ToriSetup) {
	cs = completed(cs, tf.Step, now)
	n := len(cs)
	if n < 130 {
		return nil, nil
	}
	hs, ls, cl := make([]float64, n), make([]float64, n), closes(cs)
	for i, c := range cs {
		hs[i], ls[i] = c.High, c.Low
	}
	atrs := analysis.ATR(hs, ls, cl, 14)
	atr := atrs[n-1]
	if math.IsNaN(atr) || atr <= 0 {
		return nil, nil
	}
	// The 3-month chart's scale.
	w0 := n - 1
	for w0 > 0 && cs[n-1].Time.Sub(cs[w0-1].Time) <= tf.Window {
		w0--
	}
	rng := 0.0
	{
		hi, lo := math.Inf(-1), math.Inf(1)
		for i := w0; i < n; i++ {
			hi, lo = math.Max(hi, hs[i]), math.Min(ls[i], lo)
		}
		rng = hi - lo
	}
	if rng <= 0 {
		return nil, nil
	}
	nWin := float64(n - w0)
	phi, plo := pivots(cs, 2)

	// lines tries every pair of swings on one side and keeps the lines that
	// hold (no close beyond, wicks within tolerance) from their first tap to
	// bar `until` (inclusive).
	lines := func(side string, piv []int, until int, minTaps int) []ToriLine {
		var out []ToriLine
		for a := 0; a < len(piv); a++ {
			for b := a + 1; b < len(piv); b++ {
				i1, i2 := piv[a], piv[b]
				if i2-i1 < toriSpacing || i2 > until-1 {
					continue
				}
				p1, p2 := hs[i1], hs[i2]
				if side == "support" {
					p1, p2 = ls[i1], ls[i2]
				}
				l := ToriLine{Side: side, Kind: "trend", T1: cs[i1].Time, P1: p1, T2: cs[i2].Time, P2: p2,
					Slope: (p2 - p1) / float64(i2-i1), i1: i1, i2: i2}
				if math.Abs(l.Slope)*nWin/rng >= toriMaxScreen {
					continue
				}
				// Tori's trend lines: a falling (or flat) line above the price
				// and a rising (or flat) one below it. Safety lines (minTaps 2)
				// may slope either way.
				if minTaps >= toriMinTaps && ((side == "resistance" && l.Slope > 0) || (side == "support" && l.Slope < 0)) {
					continue
				}
				ok := true
				for k := i1; k <= until && ok; k++ {
					v := l.at(k)
					if side == "resistance" {
						ok = cl[k] <= v && hs[k] <= v+toriWickTol*atr
					} else {
						ok = cl[k] >= v && ls[k] >= v-toriWickTol*atr
					}
				}
				if !ok {
					continue
				}
				// Taps: swings touching the line, 6+ candles apart, and for a
				// trend line spread along it (an eighth of its length apart),
				// so two touches side by side count once.
				gap := toriSpacing
				if minTaps >= toriMinTaps {
					gap = max(gap, (until-i1)/8)
				}
				last := -gap
				for _, k := range piv {
					if k < i1 || k > until {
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
				if len(l.Taps) < minTaps {
					continue
				}
				l.Days = cs[until].Time.Sub(cs[i1].Time).Hours() / 24
				l.Grade = "B"
				if len(l.Taps) >= toriMinTaps {
					l.Grade = "A+"
				}
				l.Key = fmt.Sprintf("%s:%d:%d", side, cs[i1].Time.Unix(), cs[i2].Time.Unix())
				out = append(out, l)
			}
		}
		// Best first: most taps, then the longest; one line per first tap.
		sort.SliceStable(out, func(x, y int) bool {
			if len(out[x].Taps) != len(out[y].Taps) {
				return len(out[x].Taps) > len(out[y].Taps)
			}
			return out[x].i1 < out[y].i1
		})
		// The same line drawn through slightly different swings counts once:
		// skip a line sharing two taps with a better one already kept.
		seen := map[int]bool{}
		var best []ToriLine
		for _, l := range out {
			if seen[l.i1] {
				continue
			}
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
			if dup {
				continue
			}
			seen[l.i1] = true
			best = append(best, l)
		}
		return best
	}
	aplus := func(l ToriLine, until int) bool {
		return len(l.Taps) >= toriMinTaps && cs[until].Time.Sub(l.T1) >= tf.MinSpan
	}
	finish := func(l ToriLine, i int) ToriLine {
		l.Now = l.at(i)
		if l.Side == "resistance" {
			l.Gap = (l.Now - cl[i]) / atr
		} else {
			l.Gap = (cl[i] - l.Now) / atr
		}
		return l
	}

	// Lines still holding at the last bar: what we watch.
	for _, side := range []string{"resistance", "support"} {
		piv := phi
		if side == "support" {
			piv = plo
		}
		k := 0
		for _, l := range lines(side, piv, n-1, toriMinTaps) {
			if f := finish(l, n-1); aplus(l, n-1) && f.Gap <= toriWatchGap && k < 3 {
				watch, k = append(watch, f), k+1
			}
		}
	}

	// A break: the last bar closes past a line that held through the bar
	// before it.
	for _, side := range []string{"resistance", "support"} {
		piv := phi
		if side == "support" {
			piv = plo
		}
		for _, l := range lines(side, piv, n-2, toriMinTaps) {
			if !aplus(l, n-1) {
				continue
			}
			v := l.at(n - 1)
			dir, px := "", 0.0
			if side == "resistance" && cl[n-1] > v {
				dir, px = "BUY", buyPx
			}
			if side == "support" && cl[n-1] < v {
				dir, px = "SELL", sellPx
			}
			if dir == "" || px <= 0 {
				continue
			}
			s := &ToriSetup{Dir: dir, Line: finish(l, n-1), BreakAt: cs[n-1].Time, BreakClose: cl[n-1]}
			sign := 1.0
			if dir == "SELL" {
				sign = -1
			}
			// The safety line on the other side, nearest to the price 4 bars on.
			other, opiv := "support", plo
			if dir == "SELL" {
				other, opiv = "resistance", phi
			}
			at := n - 1 + toriStopAfter
			for _, sl := range lines(other, opiv, n-1, 2) {
				stop := sl.at(at)
				if (px-stop)*sign < 0.3*atr {
					continue // the safety line is too close (or past the price)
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
				// No safety line: the extreme of the last 10 bars.
				x := cl[n-1]
				for k := n - 10; k < n; k++ {
					if dir == "BUY" {
						x = math.Min(x, ls[k])
					} else {
						x = math.Max(x, hs[k])
					}
				}
				s.Stop = x - sign*0.1*atr
				s.StopHow = fmt.Sprintf("no safety line found: beyond the 10-bar swing (%s)", num(s.Stop))
			}
			risk := (px - s.Stop) * sign
			if risk <= 0 {
				continue
			}
			// The first swing level giving 2R or more.
			best := math.NaN()
			for _, k := range append(append([]int{}, phi...), plo...) {
				for _, lvl := range []float64{hs[k], ls[k]} {
					if (lvl-px)*sign >= toriMinRR*risk && (math.IsNaN(best) || (lvl-best)*sign < 0) {
						best = lvl
					}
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
				cross, word, len(l.Taps), s.Line.Days, map[bool]string{true: "safety line", false: "10-bar swing"}[s.Safety != nil], s.TargetHow)
			return watch, s
		}
	}
	return watch, nil
}

type toriCandles struct {
	cs      []capital.Candle
	fetched time.Time
}

// toriCandlesFor reads a market's candles for a timeframe, again only once a
// newer bar has closed.
func (e *Engine) toriCandlesFor(ctx context.Context, b brokers.Client, tf ToriTF, epic string, now time.Time) ([]capital.Candle, error) {
	key := tf.ID + "|" + epic
	e.toriMu.Lock()
	c, ok := e.toriCache[key]
	e.toriMu.Unlock()
	if ok && len(c.cs) > 0 {
		last := c.cs[len(c.cs)-1].Time
		if now.Before(last.Add(tf.Step)) && now.Sub(c.fetched) < tf.Step { // the newest (forming) bar hasn't closed
			return c.cs, nil
		}
	}
	cs, err := b.Candles(ctx, epic, tf.Resolution, tf.Bars)
	if err != nil {
		return nil, err
	}
	e.toriMu.Lock()
	if e.toriCache == nil {
		e.toriCache = map[string]toriCandles{}
	}
	e.toriCache[key] = toriCandles{cs: cs, fetched: now}
	e.toriMu.Unlock()
	return cs, nil
}

// ToriWatch is what the strategy watches, saved at each scan for the page.
type ToriWatch struct {
	Updated time.Time             `json:"updated"`
	Markets map[string]ToriMarket `json:"markets"`
}

// ToriMarket is one market's lines.
type ToriMarket struct {
	LastClose float64    `json:"last_close"`
	LastBar   time.Time  `json:"last_bar"`
	Lines     []ToriLine `json:"lines"`
	Break     *ToriSetup `json:"break,omitempty"` // the last bar's break, if any
	Error     string     `json:"error,omitempty"` // why the market couldn't be read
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
	traded := map[string]bool{} // team|line key
	if ps, err := e.Store.Proposals(ctx, store.ProposalFilter{UserID: uid, Kind: store.KindStrategy, Since: now.Add(-200 * 24 * time.Hour)}); err == nil {
		for _, p := range ps {
			if _, ok := toriTFOfTeam(p.Team); !ok {
				continue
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
		all[k] = v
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
		for epic, msg := range quoteErr {
			w.Markets[epic] = ToriMarket{Error: msg}
		}
		team := StrategyTeam(tf.Strategy)
		for epic, v := range all {
			if v == nil || v.Bid <= 0 {
				continue
			}
			cs, err := e.toriCandlesFor(ctx, b, tf, epic, now)
			if err != nil {
				w.Markets[epic] = ToriMarket{Error: tf.Label + " candles: " + err.Error()}
				continue
			}
			watch, setup := toriScanTF(tf, cs, now, v.Offer, v.Bid)
			m := ToriMarket{Lines: watch, Break: setup}
			if done := completed(cs, tf.Step, now); len(done) > 0 {
				m.LastClose, m.LastBar = done[len(done)-1].Close, done[len(done)-1].Time
			}
			w.Markets[epic] = m
			// Only a break on the bar that closed last (within one bar), once per line.
			if setup == nil || traded[team+"|"+setup.Line.Key] || now.Sub(setup.BreakAt.Add(tf.Step)) > tf.Step {
				continue
			}
			traded[team+"|"+setup.Line.Key] = true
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
	"Runs on the 4-hour chart (Tori's) and on the 15-minute chart with her time rules divided by 16 (3 weeks -> 1.3 days, 3-month chart -> 5.6 days, 30-day hold -> 45 hours)",
	"Trend lines through swing highs (above price) or swing lows (below price)",
	"Only a falling line above the price (a break up buys) or a rising line below it (a break down sells), within 5 ATR of the price",
	"A+ line: 3+ taps (wicks within a quarter ATR), 6+ candles between taps and spread along the line (an eighth of its length apart), more than 3 weeks of data, under 45 degrees on a 3-month chart, no 4-hour close beyond it",
	"Entry: the first 4-hour close past an A+ line",
	"Stop: on the safety line (the supporting line on the other side) where the 4th candle after the break would touch it",
	"Target: the first support/resistance (4-hour swing) giving at least 2R",
	"One trade per trend line; paper only; at most 30 days",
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

// ToriChart is one market's 4-hour chart with its lines and trades.
type ToriChart struct {
	Epic   string      `json:"epic"`
	TF     string      `json:"tf"`
	Bars   []ToriBar   `json:"bars"`
	Lines  []ToriLine  `json:"lines"`
	Trades []ToriTrade `json:"trades"`
}

// ToriChartFor reads a market's 4-hour candles (the strategy's own cache) and
// adds the watched lines and the trades.
func (e *Engine) ToriChartFor(ctx context.Context, uid, epic, tfID string) (*ToriChart, error) {
	tf := toriTF(tfID)
	if e.Brokers == nil {
		return nil, fmt.Errorf("no broker connected")
	}
	b, err := e.Brokers.For(ctx, uid)
	if err != nil {
		return nil, err
	}
	now := e.now().UTC()
	cs, err := e.toriCandlesFor(ctx, b, tf, epic, now)
	if err != nil {
		return nil, err
	}
	out := &ToriChart{Epic: epic, TF: tf.ID, Lines: []ToriLine{}, Trades: []ToriTrade{}}
	for _, t := range e.toriTrades(ctx, uid, epic, now) {
		if t.TF == tf.ID {
			out.Trades = append(out.Trades, t)
		}
	}
	for _, c := range cs {
		out.Bars = append(out.Bars, ToriBar{c.Time, c.Open, c.High, c.Low, c.Close})
	}
	var w ToriWatch
	if _, err := e.Store.Setting(ctx, uid, tf.Key, &w); err == nil {
		if m, ok := w.Markets[epic]; ok && m.Lines != nil {
			out.Lines = m.Lines
		}
	}
	return out, nil
}
