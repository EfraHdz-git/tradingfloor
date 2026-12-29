package auto

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
)

// The owner's risk limits, changed from the dashboard with the passkey
// (2026-12-29: the owner sets them directly; 0 turns a limit off).

// RiskLimitsAction is the passkey approval that changes the risk limits.
const RiskLimitsAction = "autopilot_risk_limits"

// RiskLimits are the portfolio limits the owner can set (percent; 0 = off).
type RiskLimits struct {
	DailyLoss     *float64 `json:"max_daily_loss_pct,omitempty"`
	Margin        *float64 `json:"max_margin_pct,omitempty"`
	OpenRisk      *float64 `json:"max_aggregate_risk_pct,omitempty"`
	Correlated    *float64 `json:"max_correlated_risk_pct,omitempty"`
	PilotDrawdown *float64 `json:"max_pilot_drawdown_pct,omitempty"`
}

func (in RiskLimits) apply(p *Policy) []string {
	var lines []string
	set := func(name string, dst *float64, v *float64) {
		if v == nil || *v == *dst {
			return
		}
		show := func(x float64) string {
			if x == 0 {
				return "off"
			}
			return fmt.Sprintf("%g%%", x)
		}
		lines = append(lines, fmt.Sprintf("%s: %s -> %s", name, show(*dst), show(*v)))
		*dst = *v
	}
	set("Daily loss limit", &p.MaxDailyLossPct, in.DailyLoss)
	set("Margin limit", &p.MaxMarginPct, in.Margin)
	set("Open risk limit", &p.MaxAggregateRiskPct, in.OpenRisk)
	set("Same-direction risk limit", &p.MaxCorrelatedRiskPct, in.Correlated)
	set("Pilot drawdown pause", &p.MaxPilotDrawdownPct, in.PilotDrawdown)
	return lines
}

// RequestRiskLimits asks for the passkey to change the risk limits.
func (e *Engine) RequestRiskLimits(ctx context.Context, uid string, in RiskLimits) (string, error) {
	if e.Approve == nil {
		return "", errors.New("approvals are not available")
	}
	pol, err := loadPolicy(ctx, e.Store, uid)
	if err != nil {
		return "", err
	}
	lines := in.apply(&pol)
	if len(lines) == 0 {
		return "", errors.New("nothing changes")
	}
	if err := pol.Validate(); err != nil {
		return "", err
	}
	var warn []string
	if pol.MaxDailyLossPct == 0 && pol.MaxPilotDrawdownPct == 0 {
		warn = append(warn, "With the daily loss limit and the pilot drawdown pause off, nothing stops trading after losses.")
	}
	p, err := e.Approve.RequestAction(ctx, uid, RiskLimitsAction, "Change the autopilot's risk limits", lines, warn, in)
	if err != nil {
		return "", err
	}
	return p.ApprovalURL, nil
}

// ApproveRiskLimits applies the limits (after the passkey).
func (e *Engine) ApproveRiskLimits(ctx context.Context, uid string, data json.RawMessage) (string, error) {
	var in RiskLimits
	if err := json.Unmarshal(data, &in); err != nil {
		return "", err
	}
	pol, err := loadPolicy(ctx, e.Store, uid)
	if err != nil {
		return "", err
	}
	lines := in.apply(&pol)
	if err := pol.Validate(); err != nil {
		return "", err
	}
	if err := e.Store.PutSetting(ctx, uid, "autopilot_policy", pol); err != nil {
		return "", err
	}
	_ = e.Store.Audit(ctx, uid, "user:"+uid, "autopilot.risk_limits", in)
	msg := "Risk limits updated"
	if len(lines) > 0 {
		msg += ": " + fmt.Sprint(lines)
	}
	e.publish(ctx, uid, "autopilot_policy", "Autopilot risk limits updated", msg, "")
	return msg, nil
}
