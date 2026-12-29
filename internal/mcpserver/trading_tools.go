package mcpserver

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/EfraHdz-git/tradingbud/internal/store"
	"github.com/EfraHdz-git/tradingbud/internal/trading"
)

func userID(req *mcp.CallToolRequest) string {
	if req != nil && req.Extra != nil && req.Extra.TokenInfo != nil {
		return req.Extra.TokenInfo.UserID
	}
	return ""
}

func ptr[T any](v T) *T { return &v }

type placeIn struct {
	Epic        string   `json:"epic" jsonschema:"market epic or common name, e.g. NATURALGAS"`
	Direction   string   `json:"direction" jsonschema:"BUY (long) or SELL (short)"`
	Size        float64  `json:"size" jsonschema:"deal size in units, as on Capital.com"`
	StopLevel   *float64 `json:"stop_level,omitempty" jsonschema:"optional stop-loss price; only if the user asks for one"`
	ProfitLevel *float64 `json:"profit_level,omitempty" jsonschema:"optional take-profit price; only if the user asks for one"`
	Override    bool     `json:"override_limits,omitempty" jsonschema:"true only when the user explicitly asks to trade despite a limit; the approval then shows the limits overridden for this one trade"`
}

type dealIn struct {
	DealID string `json:"deal_id" jsonschema:"the position's deal_id from list_positions"`
}

type stopIn struct {
	DealID    string  `json:"deal_id" jsonschema:"the position's deal_id from list_positions"`
	StopLevel float64 `json:"stop_level" jsonschema:"stop-loss price"`
}

type takeProfitIn struct {
	DealID string   `json:"deal_id" jsonschema:"the position's deal_id from list_positions"`
	Level  *float64 `json:"level,omitempty" jsonschema:"take-profit price"`
	Pct    *float64 `json:"pct,omitempty" jsonschema:"or: price move in the position's favour, as % of its entry price"`
}

type autoTPIn struct {
	Pct float64 `json:"pct" jsonschema:"price move in the position's favour, as % of entry, at which to take profit (0 turns it off)"`
}

type trailIn struct {
	DealID   string   `json:"deal_id" jsonschema:"the position's deal_id from list_positions"`
	Distance *float64 `json:"distance,omitempty" jsonschema:"trailing distance in price units, e.g. 0.06"`
	ATR      *float64 `json:"atr,omitempty" jsonschema:"or: trailing distance in multiples of the hourly ATR, e.g. 1.5"`
	Pct      *float64 `json:"pct,omitempty" jsonschema:"or: trailing distance as % of the current price, e.g. 2"`
}

type breakevenIn struct {
	DealID     string  `json:"deal_id" jsonschema:"the position's deal_id from list_positions"`
	TriggerPct float64 `json:"trigger_pct" jsonschema:"profit (price move from entry, %) at which the stop moves to the entry"`
}

type stopRulesOut struct {
	Rules []trading.BreakevenRule `json:"rules"`
}

type approvalIn struct {
	ApprovalID string `json:"approval_id"`
}

// approvalOut is get_approval's result: plain objects, so the declared
// output schema matches what is returned.
type approvalOut struct {
	ID        string         `json:"id"`
	Action    string         `json:"action"`
	Status    string         `json:"status"`
	Title     string         `json:"title,omitempty"`
	Summary   []string       `json:"summary,omitempty"`
	Warnings  []string       `json:"warnings,omitempty"`
	Result    map[string]any `json:"result,omitempty"`
	ExpiresAt time.Time      `json:"expires_at"`
	DecidedAt *time.Time     `json:"decided_at,omitempty"`
	CreatedAt time.Time      `json:"created_at"`
}

type haltIn struct {
	Reason string `json:"reason,omitempty" jsonschema:"why, in the user's words"`
}

type emptyIn struct{}

type limitsIn struct {
	MaxOpenPositions  *int     `json:"max_open_positions,omitempty" jsonschema:"most positions open at once (0 = off); omit to keep"`
	MaxTradesPerDay   *int     `json:"max_trades_per_day,omitempty" jsonschema:"most trades opened per UTC day (0 = off); omit to keep"`
	DailyLossLimitPct *float64 `json:"daily_loss_limit_pct,omitempty" jsonschema:"block new trades after losing this % of balance today (0 = off); omit to keep"`
	MaxMarginPct      *float64 `json:"max_margin_pct,omitempty" jsonschema:"largest margin for one trade as % of available funds (0 = off); omit to keep"`
	Timezone          *string  `json:"timezone,omitempty" jsonschema:"IANA time zone whose midnight resets the daily limits, e.g. America/Mexico_City; omit to keep"`
}

type limitsOut struct {
	Limits         trading.Limits         `json:"limits"`
	Halt           trading.HaltState      `json:"halt"`
	AutoTakeProfit trading.AutoTakeProfit `json:"auto_take_profit"`
}

type alertIn struct {
	DealID    string  `json:"deal_id,omitempty" jsonschema:"position deal_id (needed for profit_pct, loss_pct, pnl_above, pnl_below)"`
	Epic      string  `json:"epic,omitempty" jsonschema:"market for price alerts without a position"`
	Kind      string  `json:"kind" jsonschema:"profit_pct, loss_pct, pnl_above, pnl_below, price_above or price_below"`
	Threshold float64 `json:"threshold" jsonschema:"percent, amount in account currency, or price, depending on kind"`
	Note      string  `json:"note,omitempty" jsonschema:"short reminder included in the notification"`
}

type alertsIn struct {
	Status string `json:"status,omitempty" jsonschema:"active (default), fired, cancelled or all"`
}

type alertsOut struct {
	Alerts []store.Alert `json:"alerts"`
}

type updatesIn struct {
	Hours int `json:"hours,omitempty" jsonschema:"how far back, in hours (default 24, max 720)"`
}

type updatesOut struct {
	Count   int                  `json:"count"`
	Updates []store.StoredUpdate `json:"updates"`
}

type alertIDIn struct {
	AlertID string `json:"alert_id"`
}

type okOut struct {
	OK      bool   `json:"ok"`
	Message string `json:"message"`
}

const approvalNote = " Creates a request only: nothing happens until the user approves it with their passkey on the approval " +
	"link (also pushed to their phone if notifications are set up). Show the user the summary and the link."

func (s *Server) addTradingTools(srv *mcp.Server) {
	t := s.trading
	risky := &mcp.ToolAnnotations{DestructiveHint: ptr(true), OpenWorldHint: ptr(true)}
	change := &mcp.ToolAnnotations{DestructiveHint: ptr(false)}
	readOnly := &mcp.ToolAnnotations{ReadOnlyHint: true}

	mcp.AddTool(srv, &mcp.Tool{Name: "place_trade", Annotations: risky,
		Description: "Prepare a market order on the user's Capital.com account after checking size, price and the user's limits." +
			approvalNote + " Only when the user explicitly asks to open a trade with a direction and size; never on your own initiative."},
		func(ctx context.Context, req *mcp.CallToolRequest, in placeIn) (*mcp.CallToolResult, *trading.Pending, error) {
			p, err := t.RequestTrade(ctx, userID(req), normalizeEpic(in.Epic), in.Direction, in.Size, in.StopLevel, in.ProfitLevel, in.Override)
			return toolErr(err), p, nil
		})

	mcp.AddTool(srv, &mcp.Tool{Name: "close_position", Annotations: risky,
		Description: "Prepare closing a whole open position at market." + approvalNote},
		func(ctx context.Context, req *mcp.CallToolRequest, in dealIn) (*mcp.CallToolResult, *trading.Pending, error) {
			p, err := t.RequestClose(ctx, userID(req), in.DealID)
			return toolErr(err), p, nil
		})

	mcp.AddTool(srv, &mcp.Tool{Name: "set_stop", Annotations: risky,
		Description: "Prepare setting or moving the stop-loss of an open position (take-profit is kept)." + approvalNote},
		func(ctx context.Context, req *mcp.CallToolRequest, in stopIn) (*mcp.CallToolResult, *trading.Pending, error) {
			p, err := t.RequestStop(ctx, userID(req), in.DealID, &in.StopLevel)
			return toolErr(err), p, nil
		})

	mcp.AddTool(srv, &mcp.Tool{Name: "remove_stop", Annotations: risky,
		Description: "Prepare removing the stop-loss of an open position." + approvalNote},
		func(ctx context.Context, req *mcp.CallToolRequest, in dealIn) (*mcp.CallToolResult, *trading.Pending, error) {
			p, err := t.RequestStop(ctx, userID(req), in.DealID, nil)
			return toolErr(err), p, nil
		})

	mcp.AddTool(srv, &mcp.Tool{Name: "set_take_profit", Annotations: risky,
		Description: "Prepare setting or moving the take-profit of one open position (a level, or a % price move from entry); " +
			"the stop is kept, and the automatic take-profit rule then leaves this position alone." + approvalNote},
		func(ctx context.Context, req *mcp.CallToolRequest, in takeProfitIn) (*mcp.CallToolResult, *trading.Pending, error) {
			level, err := t.TakeProfitLevel(ctx, userID(req), in.DealID, in.Level, in.Pct)
			if err != nil {
				return toolErr(err), nil, nil
			}
			p, err := t.RequestTakeProfit(ctx, userID(req), in.DealID, &level)
			return toolErr(err), p, nil
		})

	mcp.AddTool(srv, &mcp.Tool{Name: "remove_take_profit", Annotations: risky,
		Description: "Prepare removing the take-profit of one open position (the automatic rule then leaves it alone)." + approvalNote},
		func(ctx context.Context, req *mcp.CallToolRequest, in dealIn) (*mcp.CallToolResult, *trading.Pending, error) {
			p, err := t.RequestTakeProfit(ctx, userID(req), in.DealID, nil)
			return toolErr(err), p, nil
		})

	mcp.AddTool(srv, &mcp.Tool{Name: "set_auto_take_profit", Annotations: risky,
		Description: "Prepare the standing automatic take-profit rule: every open position without a take-profit (opened anywhere) " +
			"gets one at Capital.com at this % price move from entry; positions already past it are closed at market. " +
			"TradingFloor then reports each action and each closed position as an update." + approvalNote},
		func(ctx context.Context, req *mcp.CallToolRequest, in autoTPIn) (*mcp.CallToolResult, *trading.Pending, error) {
			p, err := t.RequestAutoTakeProfit(ctx, userID(req), in.Pct)
			return toolErr(err), p, nil
		})

	mcp.AddTool(srv, &mcp.Tool{Name: "set_trailing_stop", Annotations: risky,
		Description: "Prepare a Capital.com trailing stop on one open position: the stop follows the price at a fixed distance as " +
			"it moves in the position's favour, never back, and works even if TradingFloor is down. Give exactly one of: distance " +
			"(price units), atr (multiples of the hourly ATR, e.g. 1.5) or pct (% of price). Replaces a fixed stop; keeps the " +
			"take-profit. Only when the user asks." + approvalNote},
		func(ctx context.Context, req *mcp.CallToolRequest, in trailIn) (*mcp.CallToolResult, *trading.Pending, error) {
			p, err := t.RequestTrailingStop(ctx, userID(req), in.DealID, in.Distance, in.ATR, in.Pct)
			return toolErr(err), p, nil
		})

	mcp.AddTool(srv, &mcp.Tool{Name: "set_breakeven", Annotations: risky,
		Description: "Prepare a breakeven rule on one open position: once it is trigger_pct in profit (price move from entry), " +
			"TradingFloor moves its stop to the entry price and tells the user. One-time. Only when the user asks." + approvalNote},
		func(ctx context.Context, req *mcp.CallToolRequest, in breakevenIn) (*mcp.CallToolResult, *trading.Pending, error) {
			p, err := t.RequestBreakeven(ctx, userID(req), in.DealID, in.TriggerPct)
			return toolErr(err), p, nil
		})

	mcp.AddTool(srv, &mcp.Tool{Name: "list_stop_rules", Annotations: readOnly,
		Description: "The user's pending breakeven rules (trailing stops themselves show in list_positions)."},
		func(ctx context.Context, req *mcp.CallToolRequest, _ emptyIn) (*mcp.CallToolResult, *stopRulesOut, error) {
			rs, err := t.StopRules(ctx, userID(req))
			return toolErr(err), &stopRulesOut{Rules: rs}, nil
		})

	mcp.AddTool(srv, &mcp.Tool{Name: "cancel_breakeven", Annotations: change,
		Description: "Cancel a pending breakeven rule (no change at the broker)."},
		func(ctx context.Context, req *mcp.CallToolRequest, in dealIn) (*mcp.CallToolResult, *okOut, error) {
			if err := t.CancelBreakeven(ctx, userID(req), strings.TrimSpace(in.DealID)); err != nil {
				return toolErr(err), nil, nil
			}
			return nil, &okOut{OK: true, Message: "Breakeven rule cancelled."}, nil
		})

	mcp.AddTool(srv, &mcp.Tool{Name: "get_approval", Annotations: readOnly,
		Description: "Status of an approval request: pending, executed (with the fill), failed (with the reason), denied or expired."},
		func(ctx context.Context, req *mcp.CallToolRequest, in approvalIn) (*mcp.CallToolResult, *approvalOut, error) {
			a, err := s.store.Approval(ctx, strings.TrimSpace(in.ApprovalID))
			if err != nil || a.UserID != userID(req) {
				return toolErr(errors.New("approval not found")), nil, nil
			}
			var p struct {
				Title    string   `json:"title"`
				Summary  []string `json:"summary"`
				Warnings []string `json:"warnings"`
			}
			_ = json.Unmarshal(a.Payload, &p)
			out := &approvalOut{ID: a.ID, Action: a.Action, Status: a.Status, Title: p.Title, Summary: p.Summary,
				Warnings: p.Warnings, ExpiresAt: a.ExpiresAt, DecidedAt: a.DecidedAt, CreatedAt: a.CreatedAt}
			if len(a.Result) > 0 {
				_ = json.Unmarshal(a.Result, &out.Result)
			}
			return nil, out, nil
		})

	mcp.AddTool(srv, &mcp.Tool{Name: "halt_trading", Annotations: change,
		Description: "Kill switch: immediately block new trades, stop removals and limit changes (closing positions and adding stops still work). " +
			"No approval needed. Use when the user asks to stop or pause trading."},
		func(ctx context.Context, req *mcp.CallToolRequest, in haltIn) (*mcp.CallToolResult, *trading.HaltState, error) {
			h, err := t.HaltTrading(ctx, userID(req), in.Reason)
			return toolErr(err), &h, nil
		})

	mcp.AddTool(srv, &mcp.Tool{Name: "resume_trading", Annotations: change,
		Description: "Prepare lifting the kill switch." + approvalNote},
		func(ctx context.Context, req *mcp.CallToolRequest, _ emptyIn) (*mcp.CallToolResult, *trading.Pending, error) {
			p, err := t.RequestResume(ctx, userID(req))
			return toolErr(err), p, nil
		})

	mcp.AddTool(srv, &mcp.Tool{Name: "get_limits", Annotations: readOnly,
		Description: "The user's trading limits (max open positions, trades per day, daily loss limit, margin per trade), " +
			"the automatic take-profit rule, and whether trading is halted."},
		func(ctx context.Context, req *mcp.CallToolRequest, _ emptyIn) (*mcp.CallToolResult, *limitsOut, error) {
			l, err := t.Limits(ctx, userID(req))
			if err != nil {
				return toolErr(err), nil, nil
			}
			h, err := t.Halt(ctx, userID(req))
			if err != nil {
				return toolErr(err), nil, nil
			}
			a, err := t.AutoTP(ctx, userID(req))
			return toolErr(err), &limitsOut{Limits: l, Halt: h, AutoTakeProfit: a}, nil
		})

	mcp.AddTool(srv, &mcp.Tool{Name: "set_limits", Annotations: change,
		Description: "Prepare changing the trading limits; omitted fields keep their value." + approvalNote},
		func(ctx context.Context, req *mcp.CallToolRequest, in limitsIn) (*mcp.CallToolResult, *trading.Pending, error) {
			l, err := t.Limits(ctx, userID(req))
			if err != nil {
				return toolErr(err), nil, nil
			}
			if in.MaxOpenPositions != nil {
				l.MaxOpenPositions = *in.MaxOpenPositions
			}
			if in.MaxTradesPerDay != nil {
				l.MaxTradesPerDay = *in.MaxTradesPerDay
			}
			if in.DailyLossLimitPct != nil {
				l.DailyLossLimitPct = *in.DailyLossLimitPct
			}
			if in.MaxMarginPct != nil {
				l.MaxMarginPct = *in.MaxMarginPct
			}
			if in.Timezone != nil {
				l.Timezone = strings.TrimSpace(*in.Timezone)
			}
			p, err := t.RequestLimits(ctx, userID(req), l)
			return toolErr(err), p, nil
		})

	kinds := make([]string, 0, len(trading.AlertKinds))
	for k, v := range trading.AlertKinds {
		kinds = append(kinds, k+": "+v)
	}
	mcp.AddTool(srv, &mcp.Tool{Name: "set_alert", Annotations: change,
		Description: "Notify the user once when a condition is met (checked every minute; one-shot), as a TradingFloor update " +
			"to their assistant (ChatGPT event subscription or Claude routine). It only notifies and never trades: to have a " +
			"trade placed automatically when a price or candle condition hits, use place_entry_order. " +
			"No approval needed. Kinds: " + strings.Join(sortStrings(kinds), "; ") + "."},
		func(ctx context.Context, req *mcp.CallToolRequest, in alertIn) (*mcp.CallToolResult, *store.Alert, error) {
			epic := ""
			if in.Epic != "" {
				epic = normalizeEpic(in.Epic)
			}
			a, err := t.CreateAlert(ctx, userID(req), strings.TrimSpace(in.DealID), epic, in.Kind, in.Threshold, in.Note)
			return toolErr(err), a, nil
		})

	mcp.AddTool(srv, &mcp.Tool{Name: "list_alerts", Annotations: readOnly,
		Description: "The user's alerts."},
		func(ctx context.Context, req *mcp.CallToolRequest, in alertsIn) (*mcp.CallToolResult, *alertsOut, error) {
			st := strings.ToLower(strings.TrimSpace(in.Status))
			if st == "" {
				st = "active"
			}
			if st == "all" {
				st = ""
			}
			as, err := s.store.Alerts(ctx, userID(req), st)
			return toolErr(err), &alertsOut{Alerts: as}, nil
		})

	mcp.AddTool(srv, &mcp.Tool{Name: "get_updates", Annotations: readOnly,
		Description: "Recent TradingFloor updates, newest first: approval results, take-profits placed or taken, positions closed " +
			"(with realized P&L), alerts fired. Use it when checking in on the user's trading or when they ask what happened; " +
			"report new items in plain words."},
		func(ctx context.Context, req *mcp.CallToolRequest, in updatesIn) (*mcp.CallToolResult, *updatesOut, error) {
			h := in.Hours
			if h <= 0 {
				h = 24
			}
			if h > 720 {
				h = 720
			}
			us, err := s.store.Updates(ctx, userID(req), time.Now().Add(-time.Duration(h)*time.Hour), 200)
			return toolErr(err), &updatesOut{Count: len(us), Updates: us}, nil
		})

	mcp.AddTool(srv, &mcp.Tool{Name: "cancel_alert", Annotations: change,
		Description: "Cancel an active alert."},
		func(ctx context.Context, req *mcp.CallToolRequest, in alertIDIn) (*mcp.CallToolResult, *okOut, error) {
			ok, err := s.store.SetAlertStatus(ctx, userID(req), strings.TrimSpace(in.AlertID), "cancelled")
			if err == nil && !ok {
				err = errors.New("no active alert with that id")
			}
			return toolErr(err), &okOut{OK: ok, Message: "Alert cancelled."}, nil
		})
}

func sortStrings(s []string) []string {
	for i := 1; i < len(s); i++ {
		for j := i; j > 0 && s[j] < s[j-1]; j-- {
			s[j], s[j-1] = s[j-1], s[j]
		}
	}
	return s
}
