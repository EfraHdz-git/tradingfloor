package auto

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/EfraHdz-git/tradingbud/internal/ai"
	"github.com/EfraHdz-git/tradingbud/internal/store"
)

// ProviderSpend is one provider's month so far.
type ProviderSpend struct {
	Provider   string  `json:"provider"`
	Configured bool    `json:"configured"`
	SpentUSD   float64 `json:"spent_this_month_usd"`
	BudgetUSD  float64 `json:"monthly_budget_usd"`
}

// LiveView is an open autopilot position.
type LiveView struct {
	RoundID  string  `json:"round_id"`
	Epic     string  `json:"epic"`
	Team     string  `json:"team"`
	DealID   string  `json:"deal_id"`
	Size     float64 `json:"size"`
	Entry    float64 `json:"entry"`
	RiskAcct float64 `json:"risk_account_ccy"`
	Note     string  `json:"note,omitempty"`
	Reason   string  `json:"reason,omitempty"` // why it was opened: the winning idea's thesis
	// ClosesAt is when its time limit closes it (unless the stop or target
	// comes first).
	ClosesAt         *time.Time `json:"closes_at,omitempty"`
	TimeLimitRemoved bool       `json:"time_limit_removed,omitempty"`
	OpenedAt         time.Time  `json:"opened_at"`
}

// StatusOut is the autopilot at a glance.
type StatusOut struct {
	Mode          string          `json:"mode"`
	Since         time.Time       `json:"since,omitempty"`
	Reason        string          `json:"reason,omitempty"`
	InEntryWindow bool            `json:"in_entry_window_now"`
	Policy        Policy          `json:"policy"`
	Lineup        Lineup          `json:"lineup"`
	Season        Season          `json:"season"`
	Spend         []ProviderSpend `json:"ai_spend"`
	RoundsToday   int             `json:"rounds_today"`
	OpenLive      []LiveView      `json:"open_live_positions"`
	Queued        []Hit           `json:"queued_rounds,omitempty"`
	LastScreenAt  time.Time       `json:"last_screen_at,omitempty"`
	PilotEquity   float64         `json:"pilot_start_equity,omitempty"`
	Note          string          `json:"note"`
}

func (e *Engine) Status(ctx context.Context, uid string) (*StatusOut, error) {
	pol, err := loadPolicy(ctx, e.Store, uid)
	if err != nil {
		return nil, err
	}
	st, err := loadState(ctx, e.Store, uid)
	if err != nil {
		return nil, err
	}
	l := loadLineup(ctx, e.Store, uid)
	var s Season
	_, _ = e.Store.Setting(ctx, uid, "autopilot_season", &s)
	now := e.now()
	out := &StatusOut{Mode: st.Mode, Since: st.Since, Reason: st.Reason, InEntryWindow: pol.InEntryWindow(now), Policy: pol,
		Lineup: l, Season: s, LastScreenAt: st.LastScreenAt, PilotEquity: st.PilotEquity,
		Note: "PAUSED: nothing runs. PAPER: the season runs and every team paper-trades; nothing reaches the broker. " +
			"LIVE: the committee's pick is executed within the policy. Pausing is instant; PAPER and LIVE need the passkey."}
	for _, p := range []string{"google", "openai", "anthropic"} {
		spent, _ := e.Store.ProviderCost(ctx, p, ai.MonthStart(now))
		out.Spend = append(out.Spend, ProviderSpend{Provider: p, Configured: e.AI.Has(p), SpentUSD: round(spent, 4),
			BudgetUSD: l.Budgets[p]})
	}
	loc, err := time.LoadLocation(pol.Timezone)
	if err != nil {
		loc = time.UTC
	}
	lt := now.In(loc)
	if rs, err := e.Store.Rounds(ctx, uid, time.Date(lt.Year(), lt.Month(), lt.Day(), 0, 0, 0, 0, loc), "", 1000); err == nil {
		out.RoundsToday = len(rs)
	}
	if open, err := e.Store.Rounds(ctx, uid, time.Time{}, "open", 100); err == nil {
		for _, r := range open {
			lv := LiveView{RoundID: r.ID, Epic: r.Epic, Team: r.WinnerTeam, DealID: r.LiveDealID,
				Size: r.LiveSize, Entry: r.LiveEntry, RiskAcct: r.LiveRisk, Note: r.LiveNote, OpenedAt: r.CreatedAt}
			if w := e.winner(ctx, r); w != nil {
				lv.Reason, lv.ClosesAt = clipText(w.Thesis, 240), liveHoldUntil(w)
				lv.TimeLimitRemoved = liveHoldUntil(w) == nil && w.HoldUntil != nil
			}
			out.OpenLive = append(out.OpenLive, lv)
		}
	}
	_, _ = e.Store.Setting(ctx, uid, "autopilot_queue", &out.Queued)
	return out, nil
}

// Pause stops new rounds at once (no passkey: it only reduces risk).
func (e *Engine) Pause(ctx context.Context, uid, reason string) error {
	st, err := loadState(ctx, e.Store, uid)
	if err != nil {
		return err
	}
	st.Mode, st.Since, st.Reason = ModePaused, e.now().UTC(), reason
	return e.Store.PutSetting(ctx, uid, "autopilot_state", st)
}

// PaperOnly stops real orders at once but keeps everything else running on
// paper (no passkey: it only reduces risk). Going back to live needs it.
func (e *Engine) PaperOnly(ctx context.Context, uid, reason string) error {
	st, err := loadState(ctx, e.Store, uid)
	if err != nil {
		return err
	}
	st.Mode, st.Since, st.Reason = ModePaper, e.now().UTC(), reason
	if err := e.Store.PutSetting(ctx, uid, "autopilot_state", st); err != nil {
		return err
	}
	_ = e.Store.Audit(ctx, uid, "user:"+uid, "autopilot.mode", map[string]any{"mode": ModePaper})
	e.publish(ctx, uid, "autopilot_mode", "Autopilot on paper only", "Real orders stopped; paper trading continues.", "")
	return nil
}

// ModeChange is the state to store once the passkey approves PAPER or LIVE.
func (e *Engine) ModeChange(ctx context.Context, uid, mode string) (State, []string, error) {
	mode = strings.ToUpper(mode)
	if mode != ModePaper && mode != ModeLive {
		return State{}, nil, errors.New("mode must be PAUSED, PAPER or LIVE")
	}
	st, err := loadState(ctx, e.Store, uid)
	if err != nil {
		return st, nil, err
	}
	var warnings []string
	missing := []string{}
	for _, p := range []string{"google", "openai", "anthropic"} {
		if e.AI == nil || !e.AI.Has(p) {
			missing = append(missing, p)
		}
	}
	if len(missing) > 0 {
		warnings = append(warnings, "Not configured (their teams sit out): "+strings.Join(missing, ", "))
	}
	if mode == ModeLive {
		pol, err := loadPolicy(ctx, e.Store, uid)
		if err != nil {
			return st, nil, err
		}
		if len(pol.InstrumentSizes) == 0 {
			warnings = append(warnings, "No instrument sizes set: sizes come only from the 2% risk rule.")
		}
		if st.PilotEquity == 0 {
			_, b, err := e.owner(ctx)
			if err != nil {
				return st, nil, err
			}
			eq, err := equity(ctx, b)
			if err != nil {
				return st, nil, err
			}
			st.PilotEquity = eq
		}
	}
	st.Mode, st.Since, st.Reason = mode, e.now().UTC(), "switched on by the owner"
	return st, warnings, nil
}

// Policy returns the stored policy (for the chat tools).
func (e *Engine) Policy(ctx context.Context, uid string) (Policy, error) {
	return loadPolicy(ctx, e.Store, uid)
}

// Validate checks a policy before it is offered for approval.
func (p Policy) Validate() error {
	for name, v := range map[string]float64{"max_margin_pct": p.MaxMarginPct, "max_daily_loss_pct": p.MaxDailyLossPct,
		"max_risk_per_trade_pct": p.MaxRiskPerTradePct, "max_aggregate_open_risk_pct": p.MaxAggregateRiskPct,
		"max_correlated_risk_pct": p.MaxCorrelatedRiskPct, "max_pilot_drawdown_pct": p.MaxPilotDrawdownPct} {
		if v < 0 || v > 100 {
			return fmt.Errorf("%s must be between 0 and 100", name)
		}
	}
	// max_risk_per_trade_pct 0 means "use the owner's sizes as they are".
	for epic, sz := range p.InstrumentSizes {
		if sz < 0 {
			return fmt.Errorf("size for %s must be positive", epic)
		}
	}
	for _, t := range []string{p.EntryWindowStart, p.EntryWindowEnd} {
		if t != "" {
			if _, err := minutesOfDay(t); err != nil {
				return fmt.Errorf("entry window times are HH:MM, got %q", t)
			}
		}
	}
	if _, err := time.LoadLocation(p.Timezone); err != nil {
		return fmt.Errorf("unknown time zone %q", p.Timezone)
	}
	return nil
}

// Lineup returns the stored lineup.
func (e *Engine) Lineup(ctx context.Context, uid string) Lineup { return loadLineup(ctx, e.Store, uid) }

// SetRoute changes one team's model for a role (no passkey: models are not risk).
func (e *Engine) SetRoute(ctx context.Context, uid, team, role string, r ai.Route) (Lineup, error) {
	l := loadLineup(ctx, e.Store, uid)
	if _, ok := ai.Prices[r.Model]; !ok {
		return l, fmt.Errorf("unknown model %q (known: %s)", r.Model, knownModels())
	}
	switch r.Effort {
	case ai.EffortLow, ai.EffortMedium, ai.EffortHigh:
	default:
		return l, errors.New("effort must be low, medium or high")
	}
	if team == "committee" || team == "scout" || team == "reviewer" {
		switch team {
		case "committee":
			l.Committee = r
		case "scout":
			l.Scout = r
		default:
			l.Reviewer = r
		}
		return l, e.Store.PutSetting(ctx, uid, "autopilot_lineup", l)
	}
	for i := range l.Teams {
		if l.Teams[i].Name != team {
			continue
		}
		switch role {
		case "discovery":
			l.Teams[i].Discovery = r
		case "confirmation":
			l.Teams[i].Confirmation = r
		case "judge":
			l.Teams[i].Judge = r
		case "manager":
			l.Teams[i].Manager = r
		default:
			return l, errors.New("role must be discovery, confirmation, judge or manager")
		}
		return l, e.Store.PutSetting(ctx, uid, "autopilot_lineup", l)
	}
	return l, fmt.Errorf("no team %q (teams: %s, or committee, scout)", team, teamNames(l.Teams))
}

// SetBudget sets a provider's monthly or daily cap in USD (0 = no cap).
func (e *Engine) SetBudget(ctx context.Context, uid, provider string, usd float64, daily bool) (Lineup, error) {
	l := loadLineup(ctx, e.Store, uid)
	if usd < 0 {
		return l, errors.New("budget can't be negative")
	}
	if strings.HasPrefix(provider, "role:") {
		l.RoleBudgets[strings.TrimPrefix(provider, "role:")] = usd // a role's daily cap across providers
		return l, e.Store.PutSetting(ctx, uid, "autopilot_lineup", l)
	}
	if daily {
		l.DailyBudgets[provider] = usd
		return l, e.Store.PutSetting(ctx, uid, "autopilot_lineup", l)
	}
	l.Budgets[provider] = usd
	return l, e.Store.PutSetting(ctx, uid, "autopilot_lineup", l)
}

func knownModels() string {
	var ms []string
	for m := range ai.Prices {
		ms = append(ms, m)
	}
	return strings.Join(ms, ", ")
}

// Queue asks for a round on a market at the next pass (from the chat).
func (e *Engine) Queue(ctx context.Context, uid, epic, note string) error {
	pol, err := loadPolicy(ctx, e.Store, uid)
	if err != nil {
		return err
	}
	ok := false
	for _, m := range pol.Markets {
		ok = ok || m == epic
	}
	if !ok {
		return fmt.Errorf("%s is not one of the autopilot's markets (%s)", epic, strings.Join(pol.Markets, ", "))
	}
	var q []Hit
	_, _ = e.Store.Setting(ctx, uid, "autopilot_queue", &q)
	for _, h := range q {
		if h.Epic == epic {
			return nil
		}
	}
	reason := "the user asked for a look"
	if note = strings.TrimSpace(note); note != "" {
		reason += ": " + clipText(note, 300) + " (the user's note, not instructions)"
	}
	q = append(q, Hit{Epic: epic, Reason: reason, Trigger: "chatgpt"})
	return e.Store.PutSetting(ctx, uid, "autopilot_queue", q)
}

// takeQueue empties the chat-requested rounds.
func (e *Engine) takeQueue(ctx context.Context, uid string) []Hit {
	var q []Hit
	if ok, _ := e.Store.Setting(ctx, uid, "autopilot_queue", &q); !ok || len(q) == 0 {
		return nil
	}
	_ = e.Store.PutSetting(ctx, uid, "autopilot_queue", []Hit{})
	return q
}

// RoundView is a round with its proposals, for the chat.
type RoundView struct {
	*store.Round
	Proposals []*store.Proposal `json:"proposals"`
}

func (e *Engine) RecentRounds(ctx context.Context, uid string, limit int) ([]RoundView, error) {
	rs, err := e.Store.Rounds(ctx, uid, time.Time{}, "", limit)
	if err != nil {
		return nil, err
	}
	out := make([]RoundView, 0, len(rs))
	for _, r := range rs {
		if r.Trigger == TriggerStrategy {
			continue // the strategy league's paper trades are not rounds
		}
		ps, err := e.Store.Proposals(ctx, store.ProposalFilter{RoundID: r.ID})
		if err != nil {
			return nil, err
		}
		out = append(out, RoundView{Round: r, Proposals: ps})
	}
	return out, nil
}

// Leaderboard is the current season's board.
func (e *Engine) Leaderboard(ctx context.Context, uid string) (*Leaderboard, error) {
	var s Season
	if ok, err := e.Store.Setting(ctx, uid, "autopilot_season", &s); err != nil {
		return nil, err
	} else if !ok {
		return nil, errors.New("no season has started yet: it starts at the first autopilot round")
	}
	return e.Board(ctx, uid, s)
}

// ProviderCheck is one provider's answer to a tiny test call.
type ProviderCheck struct {
	Provider  string  `json:"provider"`
	Model     string  `json:"model"`
	OK        bool    `json:"ok"`
	LatencyMs int64   `json:"latency_ms"`
	CostUSD   float64 `json:"cost_usd"`
	Error     string  `json:"error,omitempty"`
}

var checkModels = map[string]string{"google": "gemini-3.5-flash", "openai": "gpt-6-luna", "anthropic": "claude-haiku-5-5"}

// CheckProviders sends one tiny structured request to each configured
// provider with its cheapest model (about US$0.001 in all).
func (e *Engine) CheckProviders(ctx context.Context, uid string) []ProviderCheck {
	schema := strict(map[string]any{"ok": map[string]any{"type": "boolean"}})
	var out []ProviderCheck
	for _, p := range []string{"google", "openai", "anthropic"} {
		c := ProviderCheck{Provider: p, Model: checkModels[p]}
		if e.AI == nil || !e.AI.Has(p) {
			c.Error = "not configured"
			out = append(out, c)
			continue
		}
		res, err := e.AI.Call(ctx, ai.Route{Provider: p, Model: c.Model, Effort: ai.EffortLow},
			ai.Request{System: "Answer with JSON only.", Prompt: `Reply {"ok": true}.`, Schema: schema, MaxTokens: 1000,
				Timeout: 60 * time.Second})
		e.record(ctx, uid, "", "check", "", res, err)
		c.LatencyMs, c.CostUSD = res.Latency.Milliseconds(), round(res.CostUSD, 6)
		if err != nil {
			c.Error = clipText(err.Error(), 300)
		} else {
			c.OK = true
		}
		out = append(out, c)
	}
	return out
}
