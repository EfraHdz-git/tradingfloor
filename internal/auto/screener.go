package auto

import (
	"context"
	"fmt"
	"math"
	"sort"
	"strings"

	"github.com/EfraHdz-git/tradingbud/internal/analysis"
	"github.com/EfraHdz-git/tradingbud/internal/brokers"
	"github.com/EfraHdz-git/tradingbud/internal/capital"
)

// Hit is a market the screener (or scout) flagged, with why.
type Hit struct {
	Epic    string  `json:"epic"`
	Reason  string  `json:"reason"`
	Score   float64 `json:"score"`
	Trigger string  `json:"trigger"` // screener, scout or chatgpt
	// Direction is the screener rule's own call (the rule baseline): BUY on a
	// break up or a bounce off a low, SELL on a break down or a rejection at a
	// high, else the direction of the expanding bar. Empty for scout/chat.
	Direction string `json:"direction,omitempty"`
	// Setup is which of the rule's signals chose the direction:
	// breakout_up, breakout_down, bounce_high, bounce_low or expansion.
	Setup string `json:"setup,omitempty"`
	// CandidateID is a ChatGPT setup to add to the round as a contender.
	CandidateID string `json:"candidate_id,omitempty"`
}

// marketView is the screener's measurements of one market.
type marketView struct {
	Epic             string
	Bid, Offer       float64
	ATR15, ATRH      float64
	SwingHi, SwingLo float64
	RSIH             float64
	LastRange        float64 // last closed 15-minute bar
	LastDir          float64 // +1 if that bar closed up, -1 if down
	HourCloses       []float64
	ChangePct        float64
	// The candles read for the screen, kept for the strategy league.
	Hourly, M15 []capital.Candle
}

func view(ctx context.Context, b brokers.Client, epic string) (*marketView, error) {
	m, err := b.Market(ctx, epic)
	if err != nil {
		return nil, err
	}
	if m.MarketStatus != "TRADEABLE" {
		return nil, fmt.Errorf("%s is %s", epic, strings.ToLower(m.MarketStatus))
	}
	v := &marketView{Epic: epic, Bid: m.Bid, Offer: m.Offer}
	c15, err := b.Candles(ctx, epic, "MINUTE_15", 40)
	if err != nil || len(c15) < 20 {
		return nil, fmt.Errorf("%s: 15-minute candles unavailable", epic)
	}
	s15 := analysis.Compute(analysis.FromCandles(c15, capital.Resolutions["MINUTE_15"]))
	last := len(c15) - 2 // the newest bar is still forming
	v.ATR15 = s15.ATR[last]
	v.LastRange = c15[last].High - c15[last].Low
	v.LastDir = 1
	if c15[last].Close < c15[last].Open {
		v.LastDir = -1
	}
	v.M15 = c15
	// 220 hourly bars for the strategy league (SMA200); the screener itself
	// still measures the last 60, as before.
	all, err := b.Candles(ctx, epic, "HOUR", 220)
	if err != nil || len(all) < 30 {
		return nil, fmt.Errorf("%s: hourly candles unavailable", epic)
	}
	v.Hourly = all
	ch := all[max(0, len(all)-60):]
	sh := analysis.Compute(analysis.FromCandles(ch, capital.Resolutions["HOUR"]))
	i := len(ch) - 1
	v.ATRH, v.RSIH = sh.ATR[i], sh.RSI[i]
	for _, sw := range analysis.Swings(sh.Bars) {
		if sw.Kind == "high" {
			v.SwingHi = sw.Price
		} else {
			v.SwingLo = sw.Price
		}
	}
	for _, c := range ch[max(0, len(ch)-6):] {
		v.HourCloses = append(v.HourCloses, c.Close)
	}
	if q, err := b.Quote(ctx, epic); err == nil {
		v.ChangePct = q.ChangePct
	}
	return v, nil
}

// screen applies fixed rules: a wide spread disqualifies; a range expansion
// or a test or break of the last hourly swing qualifies.
func screen(v *marketView) (Hit, bool) {
	if v.ATR15 <= 0 || v.ATRH <= 0 || math.IsNaN(v.ATR15) || math.IsNaN(v.ATRH) {
		return Hit{}, false
	}
	mid := (v.Bid + v.Offer) / 2
	if spread := v.Offer - v.Bid; spread > 0.35*v.ATR15 {
		return Hit{}, false
	}
	var reasons []string
	score, dir, setup := 0.0, "", ""
	if r := v.LastRange / v.ATR15; r >= 1.8 {
		reasons = append(reasons, fmt.Sprintf("15-minute range %.1fx its average", r))
		score = math.Max(score, r/1.8)
		dir, setup = "BUY", SetupExpansion
		if v.LastDir < 0 {
			dir = "SELL"
		}
	}
	for _, lv := range []struct {
		name  string
		price float64
	}{{"swing high", v.SwingHi}, {"swing low", v.SwingLo}} {
		if lv.price <= 0 {
			continue
		}
		d := math.Abs(mid-lv.price) / v.ATRH
		crossed := (lv.name == "swing high" && mid > lv.price) || (lv.name == "swing low" && mid < lv.price)
		switch {
		case crossed && d <= 1:
			reasons = append(reasons, fmt.Sprintf("broke the hourly %s %s", lv.name, num(lv.price)))
			score = math.Max(score, 1.5)
			dir = map[string]string{"swing high": "BUY", "swing low": "SELL"}[lv.name]
			setup = map[string]string{"swing high": SetupBreakoutUp, "swing low": SetupBreakoutDown}[lv.name]
		case !crossed && d <= 0.3:
			reasons = append(reasons, fmt.Sprintf("testing the hourly %s %s", lv.name, num(lv.price)))
			if 1+0.3-d > score {
				dir = map[string]string{"swing high": "SELL", "swing low": "BUY"}[lv.name]
				setup = map[string]string{"swing high": SetupBounceHigh, "swing low": SetupBounceLow}[lv.name]
			}
			score = math.Max(score, 1+0.3-d)
		}
	}
	if len(reasons) == 0 {
		return Hit{}, false
	}
	return Hit{Epic: v.Epic, Reason: strings.Join(reasons, "; "), Score: score, Trigger: "screener", Direction: dir, Setup: setup}, true
}

// The screener rule's setups.
const (
	SetupBreakoutUp   = "breakout_up"   // broke the hourly swing high: buy
	SetupBreakoutDown = "breakout_down" // broke the hourly swing low: sell
	SetupBounceHigh   = "bounce_high"   // testing the hourly swing high: sell
	SetupBounceLow    = "bounce_low"    // testing the hourly swing low: buy
	SetupExpansion    = "expansion"     // a 15-minute bar 1.8x its average: its direction
)

// SetupName is a setup in words.
func SetupName(s string) string {
	switch s {
	case SetupBreakoutUp:
		return "Breakout above the hourly swing high"
	case SetupBreakoutDown:
		return "Breakout below the hourly swing low"
	case SetupBounceHigh:
		return "Bounce off the hourly swing high"
	case SetupBounceLow:
		return "Bounce off the hourly swing low"
	case SetupExpansion:
		return "Range expansion"
	}
	return "Screener setup"
}

// Screen looks at every market and returns the flagged ones, strongest first.
func Screen(ctx context.Context, b brokers.Client, markets []string) ([]Hit, map[string]*marketView) {
	var hits []Hit
	views := map[string]*marketView{}
	for _, epic := range markets {
		v, err := view(ctx, b, epic)
		if err != nil {
			continue
		}
		views[epic] = v
		if h, ok := screen(v); ok {
			hits = append(hits, h)
		}
	}
	sort.Slice(hits, func(i, j int) bool { return hits[i].Score > hits[j].Score })
	return hits, views
}

// scoutSummary is one line per market for the hourly scout.
func scoutSummary(views map[string]*marketView, markets []string) string {
	var sb strings.Builder
	for _, epic := range markets {
		v, ok := views[epic]
		if !ok {
			continue
		}
		closes := make([]string, len(v.HourCloses))
		for i, c := range v.HourCloses {
			closes[i] = num(c)
		}
		fmt.Fprintf(&sb, "%s: bid %s offer %s, %+.2f%% today, hourly ATR %s, RSI %.0f, swing high %s, swing low %s, last hourly closes %s\n",
			epic, num(v.Bid), num(v.Offer), v.ChangePct, num(v.ATRH), v.RSIH, num(v.SwingHi), num(v.SwingLo), strings.Join(closes, " "))
	}
	return sb.String()
}
