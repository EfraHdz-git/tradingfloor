// Package auto is TradingFloor V2's autopilot: AI agents discover and confirm
// trades, a deterministic Risk Engine sizes and authorizes them, and the
// Execution Service (the only part of the autopilot that writes to the
// broker) places them with a mandatory stop and target. Agents own market
// intelligence, the Risk Engine owns financial limits, the Execution Service
// owns broker operations.
package auto

import (
	"context"
	"time"

	"github.com/EfraHdz-git/tradingbud/internal/brokers"
	"github.com/EfraHdz-git/tradingbud/internal/store"
)

// Modes.
const (
	ModePaused = "PAUSED" // no new entries; existing protection stays at the broker
	ModePaper  = "PAPER"  // the season runs, every team paper-trades, nothing is sent to the broker
	ModeLive   = "LIVE"   // the committee's pick is executed within the policy
)

// Policy is the user's risk budget. Agents can't change it; changing it
// needs the passkey.
type Policy struct {
	MaxMarginPct          float64            `json:"max_margin_pct"`         // margin in use after the trade, % of equity
	MaxDailyLossPct       float64            `json:"max_daily_loss_pct"`     // realized + unrealized today, % of balance
	MaxRiskPerTradePct    float64            `json:"max_risk_per_trade_pct"` // loss at the stop, % of balance
	MaxAggregateRiskPct   float64            `json:"max_aggregate_open_risk_pct"`
	MaxCorrelatedRiskPct  float64            `json:"max_correlated_risk_pct"` // same-direction risk in one group
	MaxPilotDrawdownPct   float64            `json:"max_pilot_drawdown_pct"`  // equity drop from the pilot start: pauses
	MinRewardRisk         float64            `json:"min_reward_risk"`         // target distance / stop distance
	MaxSpreadOfStopPct    float64            `json:"max_spread_of_stop_pct"`  // spread as % of the stop distance
	MaxOpenPositions      int                `json:"max_open_positions"`      // 0 = no fixed limit
	MaxTradesPerDay       int                `json:"max_trades_per_day"`      // 0 = unlimited
	InstrumentSizes       map[string]float64 `json:"instrument_sizes"`        // user's size per market (a ceiling)
	Markets               []string           `json:"markets"`
	AIMonthlyBudgetUSD    float64            `json:"ai_monthly_budget_usd"`
	DiscoveryEveryMinutes int                `json:"discovery_every_minutes"` // screening cadence
	Timezone              string             `json:"timezone"`
	// New trades are looked for only inside this local window (it may wrap
	// past midnight). Open positions are managed at any hour.
	EntryWindowStart  string `json:"entry_window_start"`  // "22:00"
	EntryWindowEnd    string `json:"entry_window_end"`    // "11:00"
	ScoutEveryMinutes int    `json:"scout_every_minutes"` // cheap full scan of all markets
	MaxRoundsPerScan  int    `json:"max_rounds_per_scan"`
	RoundCooldownMin  int    `json:"round_cooldown_minutes"` // before the same market again
	// OneRuleTradePerMarketDay: the screener rule opens at most one live
	// trade per market and direction per day (policy time zone); the other
	// direction is allowed (the owner's decision of 2026-12-29: quick
	// re-entries in the same direction, especially after a win, lost money on
	// paper). Its paper trades go on, to measure it.
	OneRuleTradePerMarketDay bool `json:"one_rule_trade_per_market_per_day"`
	// RulePaperOnlySetups are the screener rule's setups that trade on paper
	// only (the owner's decision of 2026-12-29: bounce_low and expansion lost
	// on paper; they keep being recorded to see whether that holds).
	RulePaperOnlySetups []string `json:"rule_paper_only_setups"`
}

// setupLive says whether a rule setup may trade live.
func (p Policy) setupLive(setup string) bool {
	for _, s := range p.RulePaperOnlySetups {
		if s == setup {
			return false
		}
	}
	return true
}

var DefaultMarkets = []string{"NATURALGAS", "OIL_CRUDE", "GOLD", "SILVER", "COPPER", "US100", "US500",
	"EURUSD", "GBPUSD", "USDJPY", "AUDUSD"}

// DefaultSizes are the owner's default ceilings per market (2026-12-21);
// the owner changes them with autopilot_set_sizes (passkey).
func DefaultSizes() map[string]float64 {
	return map[string]float64{"NATURALGAS": 300, "OIL_CRUDE": 30, "GOLD": 1, "SILVER": 50, "COPPER": 400,
		"US100": 0.2, "US500": 0.6, "EURUSD": 5000, "GBPUSD": 4000, "USDJPY": 5000, "AUDUSD": 8000}
}

// DefaultPolicy is the user's V2 policy (2026-12-21; risk per trade raised to
// 10% the same day so the owner's sizes apply, with open risk 20% and
// correlated 12%).
func DefaultPolicy() Policy {
	return Policy{MaxMarginPct: 50, MaxDailyLossPct: 5, MaxRiskPerTradePct: 10, MaxAggregateRiskPct: 20,
		MaxCorrelatedRiskPct: 12, MaxPilotDrawdownPct: 20, MinRewardRisk: 1.0, MaxSpreadOfStopPct: 25,
		InstrumentSizes: DefaultSizes(), Markets: DefaultMarkets, AIMonthlyBudgetUSD: 15,
		DiscoveryEveryMinutes: 15, Timezone: "America/Mexico_City",
		EntryWindowStart: "22:00", EntryWindowEnd: "11:00", ScoutEveryMinutes: 60,
		MaxRoundsPerScan: 2, RoundCooldownMin: 90, OneRuleTradePerMarketDay: true,
		RulePaperOnlySetups: []string{SetupBounceLow, SetupExpansion}}
}

// State is the autopilot's switch and pilot bookkeeping.
type State struct {
	Mode         string    `json:"mode"`
	Since        time.Time `json:"since"`
	Reason       string    `json:"reason,omitempty"`
	PilotEquity  float64   `json:"pilot_start_equity,omitempty"` // equity when LIVE was first switched on
	LastScreenAt time.Time `json:"last_screen_at,omitempty"`
	LastScoutAt  time.Time `json:"last_scout_at,omitempty"`
}

func loadPolicy(ctx context.Context, st *store.Store, uid string) (Policy, error) {
	p := DefaultPolicy()
	// A stored policy carries its own sizes (a removed size must stay removed).
	defaults := p.InstrumentSizes
	p.InstrumentSizes = nil
	found, err := st.Setting(ctx, uid, "autopilot_policy", &p)
	if !found {
		p.InstrumentSizes = defaults
	}
	if p.InstrumentSizes == nil {
		p.InstrumentSizes = map[string]float64{}
	}
	if len(p.Markets) == 0 {
		p.Markets = DefaultMarkets
	}
	return p, err
}

func loadState(ctx context.Context, st *store.Store, uid string) (State, error) {
	s := State{Mode: ModePaused}
	_, err := st.Setting(ctx, uid, "autopilot_state", &s)
	if s.Mode == "" {
		s.Mode = ModePaused
	}
	return s, err
}

// Correlation groups: same-direction exposure inside a group is capped. For
// USD pairs the direction is normalized to "long USD" or "short USD".
var groups = map[string]string{
	"US100": "us_indices", "US500": "us_indices",
	"GOLD": "precious_metals", "SILVER": "precious_metals",
	"EURUSD": "usd", "GBPUSD": "usd", "AUDUSD": "usd", "USDJPY": "usd",
}

// exposureSign is +1 or -1 for the group's common direction.
func exposureSign(epic, direction string) float64 {
	s := 1.0
	if direction == "SELL" {
		s = -1
	}
	if groups[epic] == "usd" && epic != "USDJPY" { // buying EURUSD is selling USD
		s = -s
	}
	return s
}

// TradingHours is TradeLab's window for new entries: Sunday 23:00 UTC to
// Friday 19:00 UTC (early Friday close: brokers raise weekend margins), with
// the 22:00-23:00 UTC maintenance hour off on weekdays.
func TradingHours(t time.Time) bool {
	t = t.UTC()
	switch t.Weekday() {
	case time.Saturday:
		return false
	case time.Sunday:
		return t.Hour() >= 23
	case time.Friday:
		return t.Hour() < 19
	}
	return t.Hour() != 22
}

// MarketDayStart is when the market's trading day holding t began: the daily
// close at 22:00 UTC (the broker's daily break; see TradingHours). Once-a-day
// rules reset there, not at midnight (the owner's decision of 2026-12-30).
func MarketDayStart(t time.Time) time.Time {
	t = t.UTC()
	d := time.Date(t.Year(), t.Month(), t.Day(), 22, 0, 0, 0, time.UTC)
	if t.Before(d) {
		d = d.AddDate(0, 0, -1)
	}
	return d
}

// InEntryWindow reports whether t is inside the policy's local entry window
// (and inside broker trading hours). An empty window means always.
func (p Policy) InEntryWindow(t time.Time) bool {
	if !TradingHours(t) {
		return false
	}
	if p.EntryWindowStart == "" || p.EntryWindowEnd == "" {
		return true
	}
	loc, err := time.LoadLocation(p.Timezone)
	if err != nil {
		loc = time.UTC
	}
	start, e1 := minutesOfDay(p.EntryWindowStart)
	end, e2 := minutesOfDay(p.EntryWindowEnd)
	if e1 != nil || e2 != nil || start == end {
		return true
	}
	lt := t.In(loc)
	m := lt.Hour()*60 + lt.Minute()
	if start < end {
		return m >= start && m < end
	}
	return m >= start || m < end // wraps past midnight
}

func minutesOfDay(s string) (int, error) {
	t, err := time.Parse("15:04", s)
	if err != nil {
		return 0, err
	}
	return t.Hour()*60 + t.Minute(), nil
}

// FridayClose is the broker's weekly close (Friday 19:00 UTC) at or after t.
func FridayClose(t time.Time) time.Time {
	t = t.UTC()
	days := (int(time.Friday) - int(t.Weekday()) + 7) % 7
	fri := time.Date(t.Year(), t.Month(), t.Day(), 19, 0, 0, 0, time.UTC).AddDate(0, 0, days)
	if !fri.After(t) {
		fri = fri.AddDate(0, 0, 7)
	}
	return fri
}

// WeekendGap is how long the market is shut from the Friday close to the
// Sunday 23:00 UTC open.
const WeekendGap = 52 * time.Hour

// weekendReviewWindow is the hour before the Friday close when managers
// decide whether each position is worth holding over the weekend.
const weekendReviewWindow = time.Hour

// inWeekendReview reports whether t is in the last hour before the Friday close.
func inWeekendReview(t time.Time) bool {
	return t.UTC().Weekday() == time.Friday && FridayClose(t).Sub(t) <= weekendReviewWindow && TradingHours(t)
}

// tradeable reads the broker's market status; unknown counts as open.
func tradeable(status string) bool { return status == "" || status == "TRADEABLE" }

// openMarkets are the markets the broker says are open now (holidays and
// early closes vary by market, so the broker's word is the calendar). When
// the broker can't be asked, every market counts as open.
func openMarkets(ctx context.Context, b brokers.Client, markets []string) []string {
	var out []string
	failed := 0
	for _, epic := range markets {
		q, err := b.Quote(ctx, epic)
		if err != nil {
			failed++
			continue
		}
		if tradeable(q.MarketStatus) {
			out = append(out, epic)
		}
	}
	if failed == len(markets) {
		return markets
	}
	return out
}
