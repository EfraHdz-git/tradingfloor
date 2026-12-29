package mcpserver

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/EfraHdz-git/tradingbud/internal/auto"
	"github.com/EfraHdz-git/tradingbud/internal/store"
)

// The candidate pipeline and supervision tools (spec §16). Pausing and
// resuming automated trading is autopilot_set_mode.

type proposeIn struct {
	Epic             string  `json:"epic" jsonschema:"market epic, e.g. OIL_CRUDE"`
	Direction        string  `json:"direction" jsonschema:"BUY or SELL"`
	EntryMin         float64 `json:"entry_min" jsonschema:"lowest acceptable entry price"`
	EntryMax         float64 `json:"entry_max" jsonschema:"highest acceptable entry price"`
	Stop             float64 `json:"stop_loss" jsonschema:"proposed stop-loss price"`
	Target           float64 `json:"take_profit" jsonschema:"proposed take-profit price"`
	MaxHoldMinutes   int     `json:"max_hold_minutes,omitempty" jsonschema:"15 to 1440 (default 240)"`
	ExpiresInMinutes int     `json:"expires_in_minutes,omitempty" jsonschema:"how long the candidate may wait for entry (default 240)"`
	Strategy         string  `json:"strategy,omitempty" jsonschema:"short label, e.g. TREND_PULLBACK"`
	Rationale        string  `json:"rationale" jsonschema:"why, grounded in market data"`
	Size             float64 `json:"size,omitempty" jsonschema:"your own position size (season 2); omit to use the owner's size for the market"`
	Trigger          string  `json:"trigger,omitempty" jsonschema:"entry condition: price (default: enter when the price is inside entry_min..entry_max) or candle_close (also wait for a completed candle to close beyond trigger_level)"`
	Timeframe        string  `json:"timeframe,omitempty" jsonschema:"candle_close only: 5m, 15m or 1h"`
	TriggerSide      string  `json:"trigger_side,omitempty" jsonschema:"candle_close only: above or below (default: above for BUY, below for SELL)"`
	TriggerLevel     float64 `json:"trigger_level,omitempty" jsonschema:"candle_close only: the price the candle must close beyond"`
}

type candidateIn struct {
	ID string `json:"candidate_id"`
}

type candidateUpdateIn struct {
	ID        string   `json:"candidate_id"`
	EntryMin  *float64 `json:"entry_min,omitempty"`
	EntryMax  *float64 `json:"entry_max,omitempty"`
	Stop      *float64 `json:"stop_loss,omitempty"`
	Target    *float64 `json:"take_profit,omitempty"`
	Rationale *string  `json:"rationale,omitempty"`
}

type cancelIn struct {
	ID     string `json:"candidate_id"`
	Reason string `json:"reason,omitempty"`
}

type listCandidatesIn struct {
	Status string `json:"status,omitempty" jsonschema:"filter: queued, in_round, waiting_for_price, under_review, open, expired, invalidated, cancelled, not_chosen…"`
	Limit  int    `json:"limit,omitempty"`
}

type scanIn struct {
	Epic string `json:"epic,omitempty" jsonschema:"one market to look at; omit to screen and scout all markets now"`
	Note string `json:"note,omitempty"`
}

type reviewPosIn struct {
	ID string `json:"round_id" jsonschema:"the autopilot round whose position to review (see autopilot_dashboard)"`
}

type daysIn struct {
	Days  int    `json:"days,omitempty" jsonschema:"period in days (default 7)"`
	Team  string `json:"team,omitempty"`
	Role  string `json:"role,omitempty"`
	Limit int    `json:"limit,omitempty"`
}

type listOut struct {
	Items []map[string]any `json:"items"`
	Note  string           `json:"note,omitempty"`
}

type objOut struct {
	Item map[string]any `json:"item"`
	Note string         `json:"note,omitempty"`
}

func asMap(v any) map[string]any {
	m := asMaps([]any{v})
	if len(m) == 0 {
		return map[string]any{}
	}
	return m[0]
}

func days(n int) int {
	if n <= 0 {
		return 7
	}
	return min(n, 365)
}

func (s *Server) addPipelineTools(srv *mcp.Server) {
	e := s.autopilot
	readOnly := &mcp.ToolAnnotations{ReadOnlyHint: true}
	change := &mcp.ToolAnnotations{DestructiveHint: ptr(false)}
	owner := func(ctx context.Context, req *mcp.CallToolRequest) (string, *mcp.CallToolResult) {
		uid, err := s.owner(ctx, req)
		if err != nil {
			return "", toolErr(err)
		}
		return uid, nil
	}

	entryOrder := func(ctx context.Context, req *mcp.CallToolRequest, in proposeIn) (*mcp.CallToolResult, *objOut, error) {
		uid, bad := owner(ctx, req)
		if bad != nil {
			return bad, nil, nil
		}
		var trig *store.EntryTrigger
		if strings.TrimSpace(in.Trigger) != "" {
			trig = &store.EntryTrigger{Kind: in.Trigger, Timeframe: in.Timeframe, Side: in.TriggerSide, Level: in.TriggerLevel}
		}
		c, err := e.ProposeTrade(ctx, uid, auto.ProposalInput{Epic: in.Epic, Direction: in.Direction, Strategy: in.Strategy,
			Rationale: in.Rationale, EntryMin: in.EntryMin, EntryMax: in.EntryMax, Stop: in.Stop, Target: in.Target,
			MaxHoldMinutes: in.MaxHoldMinutes, ExpiresInMinutes: in.ExpiresInMinutes, Size: in.Size, Trigger: trig})
		if err != nil {
			return toolErr(err), nil, nil
		}
		note := "Queued for the next 15-minute pass (during broker hours). The outcome arrives as an update; follow it with get_candidate."
		if c.Status == auto.CandWaitingPrice {
			note = "Checked every minute: " + c.LastReason + ". When the condition is met the order goes out by itself. " +
				"The outcome arrives as an update; follow it with get_candidate."
		}
		return nil, &objOut{Item: asMap(c), Note: note}, nil
	}
	const entryOrderHelp = "From season 2 it trades directly, like the owner's manual trades: checked every minute until its " +
		"expiry, the order goes out by itself at your size (or the owner's size for the market), with your stop and target, as " +
		"soon as its condition is met. Conditions: trigger 'price' (default): the price is inside entry_min..entry_max; trigger " +
		"'candle_close': a completed candle of timeframe 5m, 15m or 1h closed above/below trigger_level after the order was " +
		"placed AND the price is still inside entry_min..entry_max (set the range to how far you accept to chase). It never " +
		"enters rounds, judges or committees; the limits are recorded but not enforced. In paper mode it is tracked on paper. " +
		"Its result is tracked on the leaderboard as the chatgpt team. Only when the user asks to place or submit a setup."
	mcp.AddTool(srv, &mcp.Tool{Name: "place_entry_order", Annotations: change,
		Description: "Owner only: the alert that places the trade. Use this, not set_alert, when the user wants a trade " +
			"entered automatically when a price or candle condition hits. " + entryOrderHelp}, entryOrder)
	mcp.AddTool(srv, &mcp.Tool{Name: "propose_trade", Annotations: change,
		Description: "Owner only: submit your own setup (same as place_entry_order). " + entryOrderHelp +
			" In season 1 it competed in the next round as the 'chatgpt' contender."}, entryOrder)

	mcp.AddTool(srv, &mcp.Tool{Name: "list_candidates", Annotations: readOnly,
		Description: "Owner only: the autopilot's trade candidates (ChatGPT submissions and round winners waiting for entry " +
			"or re-confirmation), newest first, with status and last reason."},
		func(ctx context.Context, req *mcp.CallToolRequest, in listCandidatesIn) (*mcp.CallToolResult, *listOut, error) {
			uid, bad := owner(ctx, req)
			if bad != nil {
				return bad, nil, nil
			}
			var st []string
			if in.Status != "" {
				st = []string{strings.ToLower(in.Status)}
			}
			n := in.Limit
			if n <= 0 {
				n = 20
			}
			cs, err := s.store.Candidates(ctx, uid, st, min(n, 100))
			if err != nil {
				return toolErr(err), nil, nil
			}
			return nil, &listOut{Items: asMaps(cs)}, nil
		})

	mcp.AddTool(srv, &mcp.Tool{Name: "get_candidate", Annotations: readOnly,
		Description: "Owner only: one candidate with its full history (every state change and review)."},
		func(ctx context.Context, req *mcp.CallToolRequest, in candidateIn) (*mcp.CallToolResult, *objOut, error) {
			uid, bad := owner(ctx, req)
			if bad != nil {
				return bad, nil, nil
			}
			c, err := s.store.Candidate(ctx, in.ID)
			if err != nil || c.UserID != uid {
				return toolErr(errors.New("candidate not found")), nil, nil
			}
			return nil, &objOut{Item: asMap(c)}, nil
		})

	mcp.AddTool(srv, &mcp.Tool{Name: "update_candidate", Annotations: change,
		Description: "Owner only: revise a candidate you submitted while it is still queued or waiting (entry range, stop, " +
			"target, rationale). It still needs the same confirmation and risk checks."},
		func(ctx context.Context, req *mcp.CallToolRequest, in candidateUpdateIn) (*mcp.CallToolResult, *objOut, error) {
			uid, bad := owner(ctx, req)
			if bad != nil {
				return bad, nil, nil
			}
			c, err := s.store.Candidate(ctx, in.ID)
			if err != nil || c.UserID != uid {
				return toolErr(errors.New("candidate not found")), nil, nil
			}
			if c.Source != "chatgpt" || (c.Status != auto.CandQueued && c.Status != auto.CandWaitingPrice && c.Status != auto.CandUnderReview) {
				return toolErr(errors.New("only your own candidates that are queued or waiting can be revised")), nil, nil
			}
			for _, f := range []struct {
				dst *float64
				v   *float64
			}{{&c.EntryMin, in.EntryMin}, {&c.EntryMax, in.EntryMax}, {&c.Stop, in.Stop}, {&c.Target, in.Target}} {
				if f.v != nil {
					*f.dst = *f.v
				}
			}
			if in.Rationale != nil {
				c.Rationale = *in.Rationale
			}
			sign := 1.0
			if c.Direction == "SELL" {
				sign = -1
			}
			mid := (c.EntryMin + c.EntryMax) / 2
			if c.EntryMax < c.EntryMin || (mid-c.Stop)*sign <= 0 || (c.Target-mid)*sign <= 0 {
				return toolErr(errors.New("the stop and target must be on opposite sides of the entry range")), nil, nil
			}
			c.Log(time.Now(), c.Status, "revised by the owner")
			if err := s.store.UpdateCandidate(ctx, c); err != nil {
				return toolErr(err), nil, nil
			}
			return nil, &objOut{Item: asMap(c)}, nil
		})

	mcp.AddTool(srv, &mcp.Tool{Name: "cancel_candidate", Annotations: change,
		Description: "Owner only: invalidate a candidate that hasn't been executed (queued or waiting)."},
		func(ctx context.Context, req *mcp.CallToolRequest, in cancelIn) (*mcp.CallToolResult, *objOut, error) {
			uid, bad := owner(ctx, req)
			if bad != nil {
				return bad, nil, nil
			}
			c, err := s.store.Candidate(ctx, in.ID)
			if err != nil || c.UserID != uid {
				return toolErr(errors.New("candidate not found")), nil, nil
			}
			switch c.Status {
			case auto.CandQueued, auto.CandWaitingPrice, auto.CandUnderReview:
			default:
				return toolErr(errors.New("this candidate can't be cancelled now (" + c.Status + ")")), nil, nil
			}
			reason := "cancelled by the owner"
			if in.Reason != "" {
				reason += ": " + in.Reason
			}
			c.Log(time.Now(), auto.CandCancelled, reason)
			c.NextAt = nil
			if err := s.store.UpdateCandidate(ctx, c); err != nil {
				return toolErr(err), nil, nil
			}
			if c.RoundID != "" {
				if r, err := s.store.Round(ctx, c.RoundID); err == nil && r.LiveStatus == "candidate" {
					r.LiveStatus, r.LiveNote = auto.CandCancelled, reason
					_ = s.store.SaveRound(ctx, r)
				}
			}
			return nil, &objOut{Item: asMap(c)}, nil
		})

	mcp.AddTool(srv, &mcp.Tool{Name: "request_market_scan", Annotations: change,
		Description: "Owner only: trigger discovery at the next 15-minute pass (during broker hours, even outside the entry " +
			"window): with an epic, the teams run a round on that market; without, the screener and scout check all markets."},
		func(ctx context.Context, req *mcp.CallToolRequest, in scanIn) (*mcp.CallToolResult, *msgOut, error) {
			uid, bad := owner(ctx, req)
			if bad != nil {
				return bad, nil, nil
			}
			if in.Epic != "" {
				if err := e.Queue(ctx, uid, strings.ToUpper(strings.TrimSpace(in.Epic)), in.Note); err != nil {
					return toolErr(err), nil, nil
				}
				return nil, &msgOut{Message: "Round queued for " + strings.ToUpper(in.Epic) + " at the next pass."}, nil
			}
			if err := s.store.PutSetting(ctx, uid, "autopilot_force_scan", true); err != nil {
				return toolErr(err), nil, nil
			}
			return nil, &msgOut{Message: "Full scan (screener and scout) at the next pass."}, nil
		})

	mcp.AddTool(srv, &mcp.Tool{Name: "request_position_review", Annotations: change,
		Description: "Owner only: ask the owning team's manager agent to review an open autopilot position at the next pass " +
			"(HOLD, MOVE_STOP or CLOSE; the Risk Engine checks any change)."},
		func(ctx context.Context, req *mcp.CallToolRequest, in reviewPosIn) (*mcp.CallToolResult, *msgOut, error) {
			uid, bad := owner(ctx, req)
			if bad != nil {
				return bad, nil, nil
			}
			var q []string
			_, _ = s.store.Setting(ctx, uid, "autopilot_review_queue", &q)
			if err := s.store.PutSetting(ctx, uid, "autopilot_review_queue", append(q, in.ID)); err != nil {
				return toolErr(err), nil, nil
			}
			return nil, &msgOut{Message: "Review queued for the next pass; the decision arrives as an update."}, nil
		})

	mcp.AddTool(srv, &mcp.Tool{Name: "get_decision_history", Annotations: readOnly,
		Description: "Owner only: audit of agent decisions (every model call): team, role, provider, model, effort, verdict " +
			"output, tokens, cost, latency, schema and security verdicts. Filter by team and role."},
		func(ctx context.Context, req *mcp.CallToolRequest, in daysIn) (*mcp.CallToolResult, *listOut, error) {
			uid, bad := owner(ctx, req)
			if bad != nil {
				return bad, nil, nil
			}
			n := in.Limit
			if n <= 0 {
				n = 50
			}
			ds, err := s.store.Decisions(ctx, uid, time.Now().Add(-time.Duration(days(in.Days))*24*time.Hour), 5000)
			if err != nil {
				return toolErr(err), nil, nil
			}
			var out []store.AgentDecision
			for _, d := range ds {
				if (in.Team == "" || d.Team == in.Team) && (in.Role == "" || d.Role == in.Role) && len(out) < min(n, 200) {
					out = append(out, d)
				}
			}
			return nil, &listOut{Items: asMaps(out)}, nil
		})

	mcp.AddTool(srv, &mcp.Tool{Name: "get_execution_history", Annotations: readOnly,
		Description: "Owner only: every broker operation by the autopilot's Execution Service: action, idempotency key, " +
			"requested and executed price, slippage, broker latency, status (done, failed, unknown) and errors."},
		func(ctx context.Context, req *mcp.CallToolRequest, in daysIn) (*mcp.CallToolResult, *listOut, error) {
			uid, bad := owner(ctx, req)
			if bad != nil {
				return bad, nil, nil
			}
			n := in.Limit
			if n <= 0 {
				n = 50
			}
			xs, err := s.store.Executions(ctx, uid, min(n, 500))
			if err != nil {
				return toolErr(err), nil, nil
			}
			return nil, &listOut{Items: asMaps(xs)}, nil
		})

	mcp.AddTool(srv, &mcp.Tool{Name: "get_agent_performance", Annotations: readOnly,
		Description: "Owner only: agent effectiveness per role and model (discovery hit rate and idea R, confirmation value " +
			"and correct rejections, judge grade-outcome correlation, manager value vs unmanaged twins), per-team results " +
			"and the non-AI baselines. Small samples are noise: say so."},
		func(ctx context.Context, req *mcp.CallToolRequest, _ emptyIn) (*mcp.CallToolResult, *objOut, error) {
			uid, bad := owner(ctx, req)
			if bad != nil {
				return bad, nil, nil
			}
			lb, err := e.Leaderboard(ctx, uid)
			if err != nil {
				return toolErr(err), nil, nil
			}
			return nil, &objOut{Item: map[string]any{"roles": asMaps(lb.Roles), "teams": asMaps(lb.Teams),
				"baselines": asMaps(lb.Baselines), "committee": asMap(lb.Committee)}}, nil
		})

	mcp.AddTool(srv, &mcp.Tool{Name: "get_model_evaluations", Annotations: readOnly,
		Description: "Owner only: rubric scores (1-5: groundedness, instruction following, decision correctness, risk " +
			"compliance, no hallucination) per team from cross-provider evaluators, how many decisions were evaluated, and " +
			"the deterministic grounding check."},
		func(ctx context.Context, req *mcp.CallToolRequest, in daysIn) (*mcp.CallToolResult, *objOut, error) {
			uid, bad := owner(ctx, req)
			if bad != nil {
				return bad, nil, nil
			}
			avg, n, err := s.store.EvaluationAverages(ctx, uid, time.Now().Add(-time.Duration(days(in.Days))*24*time.Hour))
			if err != nil {
				return toolErr(err), nil, nil
			}
			item := map[string]any{"averages": avg, "evaluated": n}
			if lb, err := e.Leaderboard(ctx, uid); err == nil {
				var g []map[string]any
				for _, r := range lb.Roles {
					if r.Role == "discovery" {
						g = append(g, map[string]any{"team": r.Team, "model": r.Model, "unverified_price_claims_pct": r.UnverifiedPctMax})
					}
				}
				item["grounding"] = g
			}
			return nil, &objOut{Item: item}, nil
		})

	mcp.AddTool(srv, &mcp.Tool{Name: "get_ai_costs", Annotations: readOnly,
		Description: "Owner only: AI operating cost by provider, role, model and market, Model Armor screening cost, cost " +
			"per round, per closed trade and per live trade, and month-to-date spend against each provider's budget."},
		func(ctx context.Context, req *mcp.CallToolRequest, in daysIn) (*mcp.CallToolResult, *auto.CostReport, error) {
			uid, bad := owner(ctx, req)
			if bad != nil {
				return bad, nil, nil
			}
			r, err := e.Costs(ctx, uid, days(in.Days))
			return toolErr(err), r, nil
		})

	mcp.AddTool(srv, &mcp.Tool{Name: "get_latency_metrics", Annotations: readOnly,
		Description: "Owner only: p50/p95/p99 latency per component: each provider's models, Model Armor input and output " +
			"screening, the Risk Engine, Capital.com, a round from trigger to decision and trigger to execution, plus the " +
			"model error/timeout rate."},
		func(ctx context.Context, req *mcp.CallToolRequest, in daysIn) (*mcp.CallToolResult, *auto.LatencyReport, error) {
			uid, bad := owner(ctx, req)
			if bad != nil {
				return bad, nil, nil
			}
			r, err := e.Latency(ctx, uid, days(in.Days))
			return toolErr(err), r, nil
		})

	mcp.AddTool(srv, &mcp.Tool{Name: "get_orchestration_status", Annotations: readOnly,
		Description: "Owner only: autopilot health: mode, last screening, queued rounds, active candidates by status, open " +
			"autopilot positions, AI spend vs budgets."},
		func(ctx context.Context, req *mcp.CallToolRequest, _ emptyIn) (*mcp.CallToolResult, *objOut, error) {
			uid, bad := owner(ctx, req)
			if bad != nil {
				return bad, nil, nil
			}
			st, err := e.Status(ctx, uid)
			if err != nil {
				return toolErr(err), nil, nil
			}
			cs, _ := s.store.Candidates(ctx, uid, []string{auto.CandQueued, auto.CandInRound, auto.CandWaitingPrice,
				auto.CandUnderReview, auto.CandAwaiting}, 100)
			counts := map[string]int{}
			for _, c := range cs {
				counts[c.Status]++
			}
			return nil, &objOut{Item: map[string]any{"status": asMap(st), "active_candidates": counts}}, nil
		})

	mcp.AddTool(srv, &mcp.Tool{Name: "get_risk_exceptions", Annotations: readOnly,
		Description: "Owner only: autopilot trades waiting for your passkey (margin or daily-loss overrides) and recent Risk " +
			"Engine refusals with their reasons."},
		func(ctx context.Context, req *mcp.CallToolRequest, in daysIn) (*mcp.CallToolResult, *objOut, error) {
			uid, bad := owner(ctx, req)
			if bad != nil {
				return bad, nil, nil
			}
			pending, _ := s.store.Rounds(ctx, uid, time.Time{}, "awaiting_approval", 50)
			refused, err := s.store.RiskChecks(ctx, uid, time.Now().Add(-time.Duration(days(in.Days))*24*time.Hour), true, 50)
			if err != nil {
				return toolErr(err), nil, nil
			}
			var p []map[string]any
			for _, r := range pending {
				p = append(p, map[string]any{"round_id": r.ID, "epic": r.Epic, "team": r.WinnerTeam, "note": r.LiveNote,
					"at": r.UpdatedAt})
			}
			return nil, &objOut{Item: map[string]any{"awaiting_approval": p, "refused": refused}}, nil
		})
}
