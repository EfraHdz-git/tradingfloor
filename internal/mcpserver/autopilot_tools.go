package mcpserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/EfraHdz-git/tradingbud/internal/ai"
	"github.com/EfraHdz-git/tradingbud/internal/auto"
	"github.com/EfraHdz-git/tradingbud/internal/store"
	"github.com/EfraHdz-git/tradingbud/internal/trading"
)

// SetAutopilot adds the autopilot (V2 season) tools.
func (s *Server) SetAutopilot(e *auto.Engine) { s.autopilot = e }

type modeIn struct {
	Mode   string `json:"mode" jsonschema:"PAUSED (instant), PAPER or LIVE (both need the passkey)"`
	Reason string `json:"reason,omitempty" jsonschema:"why, for the record"`
}

type modeOut struct {
	Message string           `json:"message"`
	Pending *trading.Pending `json:"approval,omitempty"`
}

type sizesIn struct {
	Sizes map[string]float64 `json:"sizes" jsonschema:"market epic -> largest position size the autopilot may use there (0 removes the cap); other markets keep theirs"`
}

type policyIn struct {
	MaxRiskPerTradePct   *float64 `json:"max_risk_per_trade_pct,omitempty" jsonschema:"loss at the stop, % of balance; omit to keep"`
	MaxDailyLossPct      *float64 `json:"max_daily_loss_pct,omitempty" jsonschema:"realized plus open loss today, % of balance; omit to keep"`
	MaxMarginPct         *float64 `json:"max_margin_pct,omitempty" jsonschema:"margin in use after a trade, % of equity; omit to keep"`
	MaxAggregateRiskPct  *float64 `json:"max_aggregate_open_risk_pct,omitempty" jsonschema:"total risk at the stops of all open positions, % of balance; omit to keep"`
	MaxCorrelatedRiskPct *float64 `json:"max_correlated_risk_pct,omitempty" jsonschema:"same-direction risk in one correlated group, % of balance; omit to keep"`
	MaxPilotDrawdownPct  *float64 `json:"max_pilot_drawdown_pct,omitempty" jsonschema:"equity drop from the LIVE start that pauses the autopilot, %; omit to keep"`
	MinRewardRisk        *float64 `json:"min_reward_risk,omitempty" jsonschema:"smallest target/stop distance ratio; omit to keep"`
	EntryWindowStart     *string  `json:"entry_window_start,omitempty" jsonschema:"local HH:MM when new trades may start being looked for; omit to keep"`
	EntryWindowEnd       *string  `json:"entry_window_end,omitempty" jsonschema:"local HH:MM when looking for new trades stops; omit to keep"`
	MaxRoundsPerDay      *int     `json:"max_rounds_per_day,omitempty" jsonschema:"most AI rounds per day (cost control); omit to keep"`
}

type modelIn struct {
	Team     string `json:"team" jsonschema:"gemini, openai, anthropic, committee or scout"`
	Role     string `json:"role,omitempty" jsonschema:"discovery, confirmation, judge or manager (teams only)"`
	Provider string `json:"provider" jsonschema:"google, openai or anthropic"`
	Model    string `json:"model" jsonschema:"model id, e.g. gemini-3.5-flash, gpt-6.3-astra, claude-opus-5-5"`
	Effort   string `json:"effort" jsonschema:"low, medium or high"`
}

type budgetIn struct {
	Provider string  `json:"provider,omitempty" jsonschema:"google, openai or anthropic (omit when setting a role's cap)"`
	Role     string  `json:"role,omitempty" jsonschema:"a role's daily cap across providers: judge, committee, evaluator, regime, scout, reviewer, discovery, confirmation"`
	USD      float64 `json:"usd" jsonschema:"cap in US dollars (0 = no cap)"`
	Period   string  `json:"period,omitempty" jsonschema:"monthly (default) or daily"`
}

type roundIn struct {
	Epic string `json:"epic" jsonschema:"market epic, e.g. GOLD"`
	Note string `json:"note,omitempty" jsonschema:"optional context from the user for the teams"`
}

type roundsIn struct {
	Limit int `json:"limit,omitempty" jsonschema:"how many recent rounds (default 5, at most 20)"`
}

type roundsOut struct {
	Rounds []map[string]any `json:"rounds"`
}

type lineupOut struct {
	Message string      `json:"message"`
	Lineup  auto.Lineup `json:"lineup"`
}

type reviewIn struct {
	Run  bool `json:"run,omitempty" jsonschema:"true to run a new review now; false for the latest"`
	Days int  `json:"days,omitempty" jsonschema:"period for a new review (default 7)"`
}

type reviewOut struct {
	ID          string         `json:"id"`
	PeriodStart time.Time      `json:"period_start"`
	PeriodEnd   time.Time      `json:"period_end"`
	Model       string         `json:"model"`
	CostUSD     float64        `json:"cost_usd"`
	Review      map[string]any `json:"review"`
}

type securityIn struct {
	Days int `json:"days,omitempty" jsonschema:"period in days (default 7)"`
}

type securityOut struct {
	Days         int              `json:"days"`
	Counts       map[string]int   `json:"verdicts"`
	EstCostUSD   float64          `json:"estimated_cost_usd"`
	MaxLatencyMs int64            `json:"max_screening_latency_ms"`
	Flagged      []map[string]any `json:"flagged"`
}

type checksOut struct {
	Providers []auto.ProviderCheck `json:"providers"`
}

type msgOut struct {
	Message string `json:"message"`
}

func (s *Server) owner(ctx context.Context, req *mcp.CallToolRequest) (string, error) {
	uid := userID(req)
	if u, err := s.store.User(ctx, uid); err != nil || u.Role != "owner" {
		return "", errors.New("only the owner can use the autopilot")
	}
	return uid, nil
}

func asMaps(v any) []map[string]any {
	b, _ := json.Marshal(v)
	var out []map[string]any
	_ = json.Unmarshal(b, &out)
	return out
}

func f(x float64) string { return fmt.Sprintf("%g", x) }

func (s *Server) addAutopilotTools(srv *mcp.Server) {
	e, t := s.autopilot, s.trading
	readOnly := &mcp.ToolAnnotations{ReadOnlyHint: true}
	change := &mcp.ToolAnnotations{DestructiveHint: ptr(false)}

	mcp.AddTool(srv, &mcp.Tool{Name: "autopilot_dashboard", Annotations: readOnly,
		Description: "Owner only: the whole autopilot dashboard in one call: mode, policy, sizes, AI spend per provider, open " +
			"autopilot positions, the season leaderboard (per-team R, win rate, profit factor, drawdown, judge scores, live vs " +
			"paper, cost, latency), whether the committee beats a random pick and following the champion, the last 7 days, and " +
			"the latest rounds. Use it for any dashboard, scorecard or 'how are the teams doing' question. Small samples are noise: say so."},
		func(ctx context.Context, req *mcp.CallToolRequest, _ emptyIn) (*mcp.CallToolResult, *auto.Dashboard, error) {
			uid, err := s.owner(ctx, req)
			if err != nil {
				return toolErr(err), nil, nil
			}
			d, err := e.Dashboard(ctx, uid)
			return toolErr(err), d, nil
		})

	mcp.AddTool(srv, &mcp.Tool{Name: "autopilot_status", Annotations: readOnly,
		Description: "Owner only: the autopilot (TradingBud V2). Mode (PAUSED, PAPER, LIVE), risk policy, instrument sizes, " +
			"entry window, the team lineup (models and reasoning effort per role), AI spend per provider against its budget, " +
			"today's rounds, open autopilot positions and the season. Teams (gemini, openai, anthropic) compete: each round " +
			"they propose independently, judges grade blind, a committee picks one or none, and only that pick can trade live."},
		func(ctx context.Context, req *mcp.CallToolRequest, _ emptyIn) (*mcp.CallToolResult, *auto.StatusOut, error) {
			uid, err := s.owner(ctx, req)
			if err != nil {
				return toolErr(err), nil, nil
			}
			out, err := e.Status(ctx, uid)
			return toolErr(err), out, nil
		})

	mcp.AddTool(srv, &mcp.Tool{Name: "autopilot_set_mode", Annotations: change,
		Description: "Owner only: PAUSED stops new rounds at once (open positions keep their broker stops). PAPER runs the " +
			"season with paper trades only. LIVE also executes the committee's pick within the risk policy. PAPER and LIVE " +
			"create a passkey approval; give the user the link. Switch to LIVE only when the user explicitly asks."},
		func(ctx context.Context, req *mcp.CallToolRequest, in modeIn) (*mcp.CallToolResult, *modeOut, error) {
			uid, err := s.owner(ctx, req)
			if err != nil {
				return toolErr(err), nil, nil
			}
			mode := strings.ToUpper(strings.TrimSpace(in.Mode))
			if mode == auto.ModePaused {
				reason := in.Reason
				if reason == "" {
					reason = "paused by the owner"
				}
				if err := e.Pause(ctx, uid, reason); err != nil {
					return toolErr(err), nil, nil
				}
				return nil, &modeOut{Message: "Autopilot paused. No new rounds; open positions keep their stops and targets at the broker."}, nil
			}
			st, warnings, err := e.ModeChange(ctx, uid, mode)
			if err != nil {
				return toolErr(err), nil, nil
			}
			pol, _ := e.Policy(ctx, uid)
			summary := []string{"Autopilot mode -> " + mode,
				fmt.Sprintf("Risk per trade %s%% of balance, daily loss %s%% (incl. open), margin %s%%, open risk %s%%, correlated %s%%",
					f(pol.MaxRiskPerTradePct), f(pol.MaxDailyLossPct), f(pol.MaxMarginPct), f(pol.MaxAggregateRiskPct), f(pol.MaxCorrelatedRiskPct)),
				fmt.Sprintf("New trades only %s-%s %s; mandatory stop and target on every trade", pol.EntryWindowStart,
					pol.EntryWindowEnd, pol.Timezone)}
			done := "Autopilot is in PAPER mode: the season runs, every team paper-trades, nothing reaches the broker."
			if mode == auto.ModeLive {
				summary = append(summary, fmt.Sprintf("Pauses itself if equity falls %s%% below %.2f", f(pol.MaxPilotDrawdownPct), st.PilotEquity))
				warnings = append(warnings, "The committee's picks will be executed with real money without asking each time.")
				done = "Autopilot is LIVE: the committee's picks are executed within the risk policy."
			}
			p, err := t.RequestSetting(ctx, uid, "Autopilot: switch to "+mode, summary, warnings, "autopilot_state", st, done)
			if err != nil {
				return toolErr(err), nil, nil
			}
			return nil, &modeOut{Message: "Waiting for the passkey.", Pending: p}, nil
		})

	mcp.AddTool(srv, &mcp.Tool{Name: "autopilot_set_sizes", Annotations: change,
		Description: "Owner only: set the largest position size the autopilot may use per market (a ceiling: the 2% risk " +
			"rule can make it smaller, never larger). Creates a passkey approval; give the user the link."},
		func(ctx context.Context, req *mcp.CallToolRequest, in sizesIn) (*mcp.CallToolResult, *trading.Pending, error) {
			uid, err := s.owner(ctx, req)
			if err != nil {
				return toolErr(err), nil, nil
			}
			pol, err := e.Policy(ctx, uid)
			if err != nil {
				return toolErr(err), nil, nil
			}
			var lines []string
			for epic, sz := range in.Sizes {
				epic = strings.ToUpper(strings.TrimSpace(epic))
				old := pol.InstrumentSizes[epic]
				if sz == 0 {
					delete(pol.InstrumentSizes, epic)
				} else {
					pol.InstrumentSizes[epic] = sz
				}
				lines = append(lines, fmt.Sprintf("%s: %s -> %s", epic, f(old), f(sz)))
			}
			sort.Strings(lines)
			if err := pol.Validate(); err != nil {
				return toolErr(err), nil, nil
			}
			p, err := t.RequestSetting(ctx, uid, "Autopilot: instrument sizes", lines, nil, "autopilot_policy", pol,
				"Autopilot instrument sizes updated.")
			return toolErr(err), p, nil
		})

	mcp.AddTool(srv, &mcp.Tool{Name: "autopilot_set_policy", Annotations: change,
		Description: "Owner only: change the autopilot's risk policy; omitted fields keep their value. The AI teams can never " +
			"change it. Creates a passkey approval; give the user the link."},
		func(ctx context.Context, req *mcp.CallToolRequest, in policyIn) (*mcp.CallToolResult, *trading.Pending, error) {
			uid, err := s.owner(ctx, req)
			if err != nil {
				return toolErr(err), nil, nil
			}
			pol, err := e.Policy(ctx, uid)
			if err != nil {
				return toolErr(err), nil, nil
			}
			var lines []string
			setF := func(name string, dst *float64, v *float64) {
				if v != nil {
					lines = append(lines, fmt.Sprintf("%s: %s -> %s", name, f(*dst), f(*v)))
					*dst = *v
				}
			}
			setF("risk per trade %", &pol.MaxRiskPerTradePct, in.MaxRiskPerTradePct)
			setF("daily loss %", &pol.MaxDailyLossPct, in.MaxDailyLossPct)
			setF("margin %", &pol.MaxMarginPct, in.MaxMarginPct)
			setF("open risk %", &pol.MaxAggregateRiskPct, in.MaxAggregateRiskPct)
			setF("correlated risk %", &pol.MaxCorrelatedRiskPct, in.MaxCorrelatedRiskPct)
			setF("pilot drawdown %", &pol.MaxPilotDrawdownPct, in.MaxPilotDrawdownPct)
			setF("min reward/risk", &pol.MinRewardRisk, in.MinRewardRisk)
			if in.EntryWindowStart != nil {
				lines = append(lines, "entry window start: "+pol.EntryWindowStart+" -> "+*in.EntryWindowStart)
				pol.EntryWindowStart = *in.EntryWindowStart
			}
			if in.EntryWindowEnd != nil {
				lines = append(lines, "entry window end: "+pol.EntryWindowEnd+" -> "+*in.EntryWindowEnd)
				pol.EntryWindowEnd = *in.EntryWindowEnd
			}
			if in.MaxRoundsPerDay != nil {
				lines = append(lines, fmt.Sprintf("rounds per day: %d -> %d", pol.MaxRoundsPerDay, *in.MaxRoundsPerDay))
				pol.MaxRoundsPerDay = *in.MaxRoundsPerDay
			}
			if len(lines) == 0 {
				return toolErr(errors.New("nothing to change")), nil, nil
			}
			if err := pol.Validate(); err != nil {
				return toolErr(err), nil, nil
			}
			p, err := t.RequestSetting(ctx, uid, "Autopilot: risk policy", lines, nil, "autopilot_policy", pol,
				"Autopilot risk policy updated.")
			return toolErr(err), p, nil
		})

	mcp.AddTool(srv, &mcp.Tool{Name: "autopilot_set_model", Annotations: change,
		Description: "Owner only: choose the model and reasoning effort for one team role (discovery, confirmation, judge, manager), " +
			"the committee or the scout. Takes effect at the next round; results stay comparable through the leaderboard."},
		func(ctx context.Context, req *mcp.CallToolRequest, in modelIn) (*mcp.CallToolResult, *lineupOut, error) {
			uid, err := s.owner(ctx, req)
			if err != nil {
				return toolErr(err), nil, nil
			}
			l, err := e.SetRoute(ctx, uid, strings.ToLower(in.Team), strings.ToLower(in.Role),
				ai.Route{Provider: strings.ToLower(in.Provider), Model: in.Model, Effort: strings.ToLower(in.Effort)})
			if err != nil {
				return toolErr(err), nil, nil
			}
			return nil, &lineupOut{Message: "Lineup updated.", Lineup: l}, nil
		})

	mcp.AddTool(srv, &mcp.Tool{Name: "autopilot_set_budget", Annotations: change,
		Description: "Owner only: AI spending caps in USD: per provider (monthly or daily) or per role (daily, across providers; " +
			"support roles are capped so they can't use up a provider's budget before the decisions). When a cap is reached " +
			"those calls stop until the period resets; position management keeps running."},
		func(ctx context.Context, req *mcp.CallToolRequest, in budgetIn) (*mcp.CallToolResult, *lineupOut, error) {
			uid, err := s.owner(ctx, req)
			if err != nil {
				return toolErr(err), nil, nil
			}
			key := strings.ToLower(in.Provider)
			if in.Role != "" {
				key = "role:" + strings.ToLower(in.Role)
			}
			l, err := e.SetBudget(ctx, uid, key, in.USD, strings.EqualFold(in.Period, "daily"))
			if err != nil {
				return toolErr(err), nil, nil
			}
			return nil, &lineupOut{Message: "Budget updated.", Lineup: l}, nil
		})

	mcp.AddTool(srv, &mcp.Tool{Name: "autopilot_request_round", Annotations: change,
		Description: "Owner only: ask the teams to look at one market at the next 15-minute pass (during broker hours, even " +
			"outside the entry window). Everything else is unchanged: blind judging, the committee and the Risk Engine decide."},
		func(ctx context.Context, req *mcp.CallToolRequest, in roundIn) (*mcp.CallToolResult, *msgOut, error) {
			uid, err := s.owner(ctx, req)
			if err != nil {
				return toolErr(err), nil, nil
			}
			epic := strings.ToUpper(strings.TrimSpace(in.Epic))
			if err := e.Queue(ctx, uid, epic, in.Note); err != nil {
				return toolErr(err), nil, nil
			}
			return nil, &msgOut{Message: "Queued: the teams look at " + epic + " at the next pass; the result arrives as an update."}, nil
		})

	mcp.AddTool(srv, &mcp.Tool{Name: "autopilot_check_providers", Annotations: readOnly,
		Description: "Owner only: send one tiny test request to each AI provider (Google, OpenAI, Anthropic) with its cheapest " +
			"model and report whether it answered, its latency and cost (about US$0.001 in all)."},
		func(ctx context.Context, req *mcp.CallToolRequest, _ emptyIn) (*mcp.CallToolResult, *checksOut, error) {
			uid, err := s.owner(ctx, req)
			if err != nil {
				return toolErr(err), nil, nil
			}
			return nil, &checksOut{Providers: e.CheckProviders(ctx, uid)}, nil
		})

	mcp.AddTool(srv, &mcp.Tool{Name: "autopilot_performance_review", Annotations: change,
		Description: "Owner only: the Performance Review Agent's analysis of why each team and role is doing better or worse " +
			"(baselines, counterfactuals, judge correlations, grounding, cost, latency) with recommended actions. run=false " +
			"returns the latest weekly review; run=true runs a new one now over the last `days` days (one model call, about " +
			"US$0.10-0.30). The owner decides what to apply."},
		func(ctx context.Context, req *mcp.CallToolRequest, in reviewIn) (*mcp.CallToolResult, *reviewOut, error) {
			uid, err := s.owner(ctx, req)
			if err != nil {
				return toolErr(err), nil, nil
			}
			var rv *store.Review
			if in.Run {
				days := in.Days
				if days <= 0 {
					days = 7
				}
				rv, err = e.Review(ctx, uid, min(days, 90))
			} else {
				rv, err = s.store.LatestReview(ctx, uid)
			}
			if err != nil {
				return toolErr(err), nil, nil
			}
			var o map[string]any
			_ = json.Unmarshal(rv.Output, &o)
			return nil, &reviewOut{ID: rv.ID, PeriodStart: rv.PeriodStart, PeriodEnd: rv.PeriodEnd, Model: rv.Model,
				CostUSD: rv.CostUSD, Review: o}, nil
		})

	mcp.AddTool(srv, &mcp.Tool{Name: "autopilot_security_events", Annotations: readOnly,
		Description: "Owner only: Model Armor screening of every AI call (inputs and outputs, all providers): verdict counts " +
			"(PASS, MATCH, ERROR), estimated screening cost and worst latency for the period, and the flagged calls with the " +
			"filters that matched (prompt injection, jailbreak, malicious URLs, sensitive data, harmful content)."},
		func(ctx context.Context, req *mcp.CallToolRequest, in securityIn) (*mcp.CallToolResult, *securityOut, error) {
			if _, err := s.owner(ctx, req); err != nil {
				return toolErr(err), nil, nil
			}
			days := in.Days
			if days <= 0 {
				days = 7
			}
			since := time.Now().Add(-time.Duration(days) * 24 * time.Hour)
			counts, cost, maxLat, err := s.store.SecurityStats(ctx, since)
			if err != nil {
				return toolErr(err), nil, nil
			}
			flagged, err := s.store.SecurityEvents(ctx, since, true, 50)
			if err != nil {
				return toolErr(err), nil, nil
			}
			return nil, &securityOut{Days: days, Counts: counts, EstCostUSD: cost, MaxLatencyMs: maxLat,
				Flagged: asMaps(flagged)}, nil
		})

	mcp.AddTool(srv, &mcp.Tool{Name: "autopilot_leaderboard", Annotations: readOnly,
		Description: "Owner only: the season leaderboard. Per team: proposals, paper trades, total and average R after costs, " +
			"win rate, profit factor, drawdown, average blind judge score, rounds won, live results and the live-minus-paper " +
			"execution gap, cost and latency. Also whether the committee's picks beat a random pick and following the " +
			"champion. Few trades are noise: say so."},
		func(ctx context.Context, req *mcp.CallToolRequest, _ emptyIn) (*mcp.CallToolResult, *auto.Leaderboard, error) {
			uid, err := s.owner(ctx, req)
			if err != nil {
				return toolErr(err), nil, nil
			}
			lb, err := e.Leaderboard(ctx, uid)
			return toolErr(err), lb, nil
		})

	mcp.AddTool(srv, &mcp.Tool{Name: "autopilot_rounds", Annotations: readOnly,
		Description: "Owner only: recent rounds with every team's proposal (action, levels, thesis, judge and committee " +
			"scores, paper result) and the live outcome."},
		func(ctx context.Context, req *mcp.CallToolRequest, in roundsIn) (*mcp.CallToolResult, *roundsOut, error) {
			uid, err := s.owner(ctx, req)
			if err != nil {
				return toolErr(err), nil, nil
			}
			n := in.Limit
			if n <= 0 {
				n = 5
			}
			rs, err := e.RecentRounds(ctx, uid, min(n, 20))
			if err != nil {
				return toolErr(err), nil, nil
			}
			return nil, &roundsOut{Rounds: asMaps(rs)}, nil
		})
}
