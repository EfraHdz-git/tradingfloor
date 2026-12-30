package auto

import (
	"context"
	"fmt"
	"math"
	"time"

	"github.com/EfraHdz-git/tradingbud/internal/analysis"
	"github.com/EfraHdz-git/tradingbud/internal/capital"
	"github.com/EfraHdz-git/tradingbud/internal/store"
)

// The rule-strategy league (the owner's decision of 2026-12-29): classic,
// free rule-based strategies traded on paper only, on every market at every
// scan, so the next season can compare them with the screener rule on
// evidence. No AI calls, no broker orders, no manager. Every strategy uses
// the same trade shape as the screener rule (entry around the price within
// a 15-minute ATR, stop 1 hourly ATR, target 1.5 hourly ATR, 4-hour hold), so
// the comparison is about the entries.

// TriggerStrategy marks a strategy's paper-trade record: not a round of the
// season, not shown in the rounds list.
const TriggerStrategy = "strategy"

// Strategy is one paper-only rule strategy.
type Strategy struct {
	Name  string // short id, e.g. donchian20; its team is "strat-<name>"
	Title string // in words
	// Signal reads completed candles only and returns BUY, SELL or "".
	Signal func(h, m15 []capital.Candle, price float64, now time.Time) (dir, why string)
}

// Strategies is the league.
var Strategies = []Strategy{
	{"trend_pullback", "Trend pullback", trendPullback},
	{"donchian20", "Donchian 20-hour breakout", donchian20},
	{"rsi_extremes", "RSI extremes", rsiExtremes},
	{"opening_range", "Opening-range breakout", openingRange},
	{"connors_rsi2", "Connors RSI(2)", connorsRSI2},
	{"nr7_breakout", "NR7 breakout", nr7Breakout},
	{"bollinger_squeeze", "Bollinger squeeze breakout", bollingerSqueeze},
	{"ema9_bounce", "9 EMA bounce", emaBounce(9, 21, 3)},
	{"ema50_bounce", "50 EMA bounce", emaBounce(50, 200, 10)},
	{"bos", "Break of structure", breakOfStructure},
	{"ema_cross", "EMA 20/50 cross (trend following)", emaCross},
	{"supertrend", "Supertrend flip (trend following)", supertrendFlip},
}

// StrategyTeam is a strategy's team name on the leaderboard.
func StrategyTeam(name string) string { return "strat-" + name }

// completed drops candles that have not closed yet (the newest is forming).
func completed(cs []capital.Candle, step time.Duration, now time.Time) []capital.Candle {
	n := len(cs)
	for n > 0 && cs[n-1].Time.Add(step).After(now) {
		n--
	}
	return cs[:n]
}

func closes(cs []capital.Candle) []float64 {
	out := make([]float64, len(cs))
	for i, c := range cs {
		out[i] = c.Close
	}
	return out
}

func valid(v ...float64) bool {
	for _, x := range v {
		if math.IsNaN(x) || x == 0 {
			return false
		}
	}
	return true
}

// trendPullback: the hourly trend is up (close and EMA20 above EMA50) and the
// last 15-minute bar dipped to the hourly EMA20 and closed back above it ->
// BUY; mirror for SELL.
func trendPullback(h, m15 []capital.Candle, _ float64, now time.Time) (string, string) {
	h = completed(h, time.Hour, now)
	m15 = completed(m15, 15*time.Minute, now)
	if len(h) < 60 || len(m15) == 0 {
		return "", ""
	}
	c := closes(h)
	e20, e50 := analysis.EMA(c, 20), analysis.EMA(c, 50)
	i := len(c) - 1
	if !valid(e20[i], e50[i]) {
		return "", ""
	}
	b := m15[len(m15)-1]
	switch {
	case c[i] > e50[i] && e20[i] > e50[i] && b.Low <= e20[i] && b.Close >= e20[i]:
		return "BUY", fmt.Sprintf("uptrend (close above EMA50 %s), pulled back to the hourly EMA20 %s", num(e50[i]), num(e20[i]))
	case c[i] < e50[i] && e20[i] < e50[i] && b.High >= e20[i] && b.Close <= e20[i]:
		return "SELL", fmt.Sprintf("downtrend (close below EMA50 %s), rallied to the hourly EMA20 %s", num(e50[i]), num(e20[i]))
	}
	return "", ""
}

// donchian20: the last hourly close breaks the highest high (BUY) or the
// lowest low (SELL) of the 20 hourly bars before it.
func donchian20(h, _ []capital.Candle, _ float64, now time.Time) (string, string) {
	h = completed(h, time.Hour, now)
	if len(h) < 21 {
		return "", ""
	}
	last := h[len(h)-1]
	hi, lo := math.Inf(-1), math.Inf(1)
	for _, c := range h[len(h)-21 : len(h)-1] {
		hi, lo = math.Max(hi, c.High), math.Min(lo, c.Low)
	}
	switch {
	case last.Close > hi:
		return "BUY", fmt.Sprintf("hourly close %s above the 20-hour high %s", num(last.Close), num(hi))
	case last.Close < lo:
		return "SELL", fmt.Sprintf("hourly close %s below the 20-hour low %s", num(last.Close), num(lo))
	}
	return "", ""
}

// rsiExtremes: hourly RSI(14) below 25 -> BUY, above 75 -> SELL.
func rsiExtremes(h, _ []capital.Candle, _ float64, now time.Time) (string, string) {
	h = completed(h, time.Hour, now)
	if len(h) < 30 {
		return "", ""
	}
	r := analysis.RSI(closes(h), 14)
	v := r[len(r)-1]
	switch {
	case math.IsNaN(v):
	case v < 25:
		return "BUY", fmt.Sprintf("hourly RSI %.0f, oversold", v)
	case v > 75:
		return "SELL", fmt.Sprintf("hourly RSI %.0f, overbought", v)
	}
	return "", ""
}

// sessionOpens are the London (07:00 UTC) and New York (13:30 UTC) opens.
var sessionOpens = []struct {
	name   string
	hh, mm int
}{{"London", 7, 0}, {"New York", 13, 30}}

// openingRange: within 4 hours of the London or New York open, the last
// 15-minute bar closes above the first hour's high (BUY) or below its low
// (SELL).
func openingRange(_, m15 []capital.Candle, _ float64, now time.Time) (string, string) {
	m15 = completed(m15, 15*time.Minute, now)
	if len(m15) == 0 {
		return "", ""
	}
	now = now.UTC()
	for i := len(sessionOpens) - 1; i >= 0; i-- {
		s := sessionOpens[i]
		open := time.Date(now.Year(), now.Month(), now.Day(), s.hh, s.mm, 0, 0, time.UTC)
		if now.Before(open.Add(time.Hour)) || !now.Before(open.Add(4*time.Hour)) {
			continue
		}
		hi, lo, n := math.Inf(-1), math.Inf(1), 0
		for _, c := range m15 {
			if !c.Time.Before(open) && c.Time.Before(open.Add(time.Hour)) {
				hi, lo, n = math.Max(hi, c.High), math.Min(lo, c.Low), n+1
			}
		}
		last := m15[len(m15)-1]
		if n < 4 || last.Time.Before(open.Add(time.Hour)) {
			return "", ""
		}
		switch {
		case last.Close > hi:
			return "BUY", fmt.Sprintf("closed above the %s opening-hour high %s", s.name, num(hi))
		case last.Close < lo:
			return "SELL", fmt.Sprintf("closed below the %s opening-hour low %s", s.name, num(lo))
		}
		return "", ""
	}
	return "", ""
}

// connorsRSI2: close above SMA200, below SMA5 and RSI(2) under 10 -> BUY;
// close below SMA200, above SMA5 and RSI(2) over 90 -> SELL (hourly).
func connorsRSI2(h, _ []capital.Candle, _ float64, now time.Time) (string, string) {
	h = completed(h, time.Hour, now)
	if len(h) < 201 {
		return "", ""
	}
	c := closes(h)
	s200, s5, r2 := analysis.SMA(c, 200), analysis.SMA(c, 5), analysis.RSI(c, 2)
	i := len(c) - 1
	if !valid(s200[i], s5[i]) || math.IsNaN(r2[i]) {
		return "", ""
	}
	switch {
	case c[i] > s200[i] && c[i] < s5[i] && r2[i] < 10:
		return "BUY", fmt.Sprintf("above the 200-hour average, dipped below the 5-hour average, RSI(2) %.0f", r2[i])
	case c[i] < s200[i] && c[i] > s5[i] && r2[i] > 90:
		return "SELL", fmt.Sprintf("below the 200-hour average, popped above the 5-hour average, RSI(2) %.0f", r2[i])
	}
	return "", ""
}

// nr7Breakout: the last hourly bar is the narrowest of the last 7, all 7 sit
// above the EMA20 and the price breaks that bar's high -> BUY; mirror below
// the EMA20 and a break of its low -> SELL.
func nr7Breakout(h, _ []capital.Candle, price float64, now time.Time) (string, string) {
	h = completed(h, time.Hour, now)
	if len(h) < 30 || price <= 0 {
		return "", ""
	}
	e20 := analysis.EMA(closes(h), 20)
	n := len(h)
	last := h[n-1]
	above, below := true, true
	for k := n - 7; k < n; k++ {
		if h[k].High-h[k].Low < last.High-last.Low {
			return "", ""
		}
		if math.IsNaN(e20[k]) {
			return "", ""
		}
		above = above && h[k].Low > e20[k]
		below = below && h[k].High < e20[k]
	}
	switch {
	case above && price > last.High:
		return "BUY", fmt.Sprintf("narrowest hourly bar of 7, above the EMA20, broke its high %s", num(last.High))
	case below && price < last.Low:
		return "SELL", fmt.Sprintf("narrowest hourly bar of 7, below the EMA20, broke its low %s", num(last.Low))
	}
	return "", ""
}

// bollingerSqueeze: the hourly Bollinger(20,2) width hit its 50-bar low in the
// last 3 bars and the last close is outside a band -> the break's direction.
func bollingerSqueeze(h, _ []capital.Candle, _ float64, now time.Time) (string, string) {
	h = completed(h, time.Hour, now)
	if len(h) < 70 {
		return "", ""
	}
	c := closes(h)
	m, sd := analysis.SMA(c, 20), analysis.StdDev(c, 20)
	n := len(c)
	minW, minAt := math.Inf(1), -1
	for k := n - 50; k < n; k++ {
		if !valid(m[k]) || math.IsNaN(sd[k]) {
			return "", ""
		}
		if w := 4 * sd[k] / m[k]; w <= minW { // the latest of equally narrow bars
			minW, minAt = w, k
		}
	}
	if minAt < n-3 {
		return "", ""
	}
	i := n - 1
	switch up, lo := m[i]+2*sd[i], m[i]-2*sd[i]; {
	case c[i] > up:
		return "BUY", fmt.Sprintf("squeeze (narrowest bands in 50 hours), closed above the upper band %s", num(up))
	case c[i] < lo:
		return "SELL", fmt.Sprintf("squeeze (narrowest bands in 50 hours), closed below the lower band %s", num(lo))
	}
	return "", ""
}

// runStrategies checks every strategy on every screened market and opens a
// paper trade for each new signal: at most one per strategy, market and
// direction per day (policy time zone).
func (e *Engine) runStrategies(ctx context.Context, uid string, pol Policy, s Season, views map[string]*marketView, now time.Time) int {
	loc, err := time.LoadLocation(pol.Timezone)
	if err != nil {
		loc = time.UTC
	}
	lt := now.In(loc)
	dayStart := time.Date(lt.Year(), lt.Month(), lt.Day(), 0, 0, 0, 0, loc)
	done := map[string]bool{}
	if ps, err := e.Store.Proposals(ctx, store.ProposalFilter{UserID: uid, Kind: store.KindStrategy, Since: dayStart}); err == nil {
		for _, p := range ps {
			done[p.Team+"|"+p.Epic+"|"+p.Action] = true
		}
	}
	n := 0
	for epic, v := range views {
		if v == nil || v.ATR15 <= 0 || v.ATRH <= 0 || math.IsNaN(v.ATR15) || math.IsNaN(v.ATRH) {
			continue
		}
		price := (v.Bid + v.Offer) / 2
		for _, st := range Strategies {
			dir, why := st.Signal(v.Hourly, v.M15, price, now)
			if dir == "" {
				continue
			}
			team := StrategyTeam(st.Name)
			key := team + "|" + epic + "|" + dir
			if done[key] {
				continue
			}
			done[key] = true
			if e.openStrategyTrade(ctx, uid, s, v, team, st.Title, dir, why, now) == nil {
				n++
			}
		}
	}
	return n + e.runTori(ctx, uid, s, views, now)
}

// openStrategyTrade records one strategy's paper trade.
func (e *Engine) openStrategyTrade(ctx context.Context, uid string, s Season, v *marketView, team, title, dir, why string,
	now time.Time) error {
	r := &store.Round{UserID: uid, Season: s.Number, Epic: v.Epic, Trigger: TriggerStrategy, Status: "decided",
		Labels: map[string]string{}}
	if err := e.Store.SaveRound(ctx, r); err != nil {
		return err
	}
	sign, px := 1.0, v.Offer
	if dir == "SELL" {
		sign, px = -1, v.Bid
	}
	p := &store.Proposal{RoundID: r.ID, UserID: uid, Season: s.Number, Team: team, Epic: v.Epic, Action: dir,
		EntryMin: px - v.ATR15, EntryMax: px + v.ATR15, Stop: px - sign*v.ATRH, Target: px + sign*1.5*v.ATRH, MaxHoldMin: 240,
		Thesis: title + ": " + why, Valid: true, PaperStatus: "none", Kind: store.KindStrategy}
	openPaper(p, &capital.Quote{Epic: v.Epic, Bid: v.Bid, Offer: v.Offer}, nil, now)
	return e.Store.SaveProposal(ctx, p)
}
