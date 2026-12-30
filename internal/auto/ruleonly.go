package auto

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"

	"github.com/EfraHdz-git/tradingbud/internal/store"
)

// Rule-only mode (structure 3, the owner's decision of 2026-12-29), switched
// on with the passkey: the AI teams stop, the screener rule trades live at
// the owner's sizes (the risk-per-trade limit goes to 0), and the shadow
// manager manages paper copies of the rule's trades so its calls can be
// judged before it is ever given a live trade.

// RuleOnlyAction is the passkey approval that switches rule-only mode on.
const RuleOnlyAction = "autopilot_rule_only"

// RequestRuleOnly asks for the passkey to switch to rule-only mode.
func (e *Engine) RequestRuleOnly(ctx context.Context, uid string) (string, error) {
	if e.Approve == nil {
		return "", errors.New("approvals are not available")
	}
	if loadLineup(ctx, e.Store, uid).RuleOnly() {
		return "", errors.New("rule-only mode is already on")
	}
	p, err := e.Approve.RequestAction(ctx, uid, RuleOnlyAction, "Switch to rule-only trading",
		[]string{"The AI teams stop: no more AI rounds.", "The screener rule's trades go live at your sizes for each market.",
			"The risk-per-trade limit is removed (sizes are never reduced); the daily loss limit only stops new trades for the day.",
			"A shadow manager manages paper copies of the rule's trades, never the live ones.",
			"The entry window is removed: new trades at any broker trading hour (Sunday 23:00 UTC to Friday 19:00 UTC).",
			"ChatGPT's entry orders and your manual trades go on as before."},
		[]string{"Every rule signal in the entry window can open a live trade at your full size."}, map[string]any{"structure": 3})
	if err != nil {
		return "", err
	}
	return p.ApprovalURL, nil
}

// ApproveRuleOnly switches rule-only mode on (after the passkey).
func (e *Engine) ApproveRuleOnly(ctx context.Context, uid string, _ json.RawMessage) (string, error) {
	l := loadLineup(ctx, e.Store, uid)
	l.Structure = 3
	if err := e.Store.PutSetting(ctx, uid, "autopilot_lineup", l); err != nil {
		return "", err
	}
	pol, err := loadPolicy(ctx, e.Store, uid)
	if err != nil {
		return "", err
	}
	pol.MaxRiskPerTradePct = 0
	// With no AI teams a round costs almost nothing: trade all market hours
	// (the owner's decision of 2026-12-29); the broker's hours still apply.
	pol.EntryWindowStart, pol.EntryWindowEnd = "", ""
	if err := e.Store.PutSetting(ctx, uid, "autopilot_policy", pol); err != nil {
		return "", err
	}
	_ = e.Store.Audit(ctx, uid, "user:"+uid, "autopilot.rule_only", map[string]any{"structure": 3})
	msg := "Rule-only trading is on: the screener rule trades at your sizes at any market hour, the AI teams have stopped, and " +
		"the shadow manager manages paper copies of the rule's trades."
	e.publish(ctx, uid, "autopilot_rule_only", "Rule-only trading on", msg, "")
	return msg, nil
}

// ActionScore is the shadow manager's record for one kind of call.
type ActionScore struct {
	Action string  `json:"action"`  // closed_early, widened_stop, extended_time, moved_stop, moved_target, left_alone
	Pairs  int     `json:"pairs"`   // settled pairs (copy and rule trade both closed)
	Value  float64 `json:"value_r"` // copy R minus the untouched rule trade's R
	Hits   int     `json:"hits"`    // pairs where the call helped
}

// ShadowScore is how the shadow manager's calls compare with leaving the
// rule's trades alone.
type ShadowScore struct {
	Pairs      int           `json:"pairs"`
	Value      float64       `json:"value_r"`
	Hits       int           `json:"hits"`
	Reviews    int           `json:"reviews"`
	Actions    []ActionScore `json:"actions"`
	Promotable bool          `json:"promotable"` // 30+ settled pairs and positive value
}

// ShadowManager scores the shadow manager over the season's settled pairs.
func (e *Engine) ShadowManager(ctx context.Context, uid string) (*ShadowScore, error) {
	var s Season
	_, _ = e.Store.Setting(ctx, uid, "autopilot_season", &s)
	ps, err := e.Store.Proposals(ctx, store.ProposalFilter{UserID: uid, Season: s.Number})
	if err != nil {
		return nil, err
	}
	rule := map[string]*store.Proposal{}
	var copies []*store.Proposal
	for _, p := range ps {
		switch p.Kind {
		case store.KindRule:
			rule[p.RoundID] = p
		case store.KindRuleManaged:
			var d struct {
				Shadow bool `json:"shadow"`
			}
			if json.Unmarshal(p.Detail, &d) == nil && d.Shadow {
				copies = append(copies, p)
			}
		}
	}
	out := &ShadowScore{}
	by := map[string]*ActionScore{}
	kinds := []string{"closed_early", "widened_stop", "extended_time", "moved_stop", "moved_target", "left_alone"}
	for _, a := range kinds {
		by[a] = &ActionScore{Action: a}
	}
	for _, c := range copies {
		out.Reviews += c.Reviews
		r := rule[c.RoundID]
		if r == nil || c.PaperStatus != "closed" || r.PaperStatus != "closed" || c.R == nil || r.R == nil {
			continue
		}
		var flags struct {
			Extended bool `json:"guardian_extended"`
			Widened  bool `json:"guardian_widened"`
		}
		_ = json.Unmarshal(c.Detail, &flags)
		action := "left_alone"
		switch {
		case c.ExitReason == "closed by manager" || c.ExitReason == "closed by guardian":
			action = "closed_early"
		case flags.Widened:
			action = "widened_stop"
		case flags.Extended:
			action = "extended_time"
		case c.InitStop != 0 && math.Abs(c.Stop-c.InitStop) > 1e-9:
			action = "moved_stop"
		case c.InitTarget != 0 && math.Abs(c.Target-c.InitTarget) > 1e-9:
			action = "moved_target"
		}
		v := *c.R - *r.R
		a := by[action]
		a.Pairs++
		a.Value += v
		out.Pairs++
		out.Value += v
		if v > 0 {
			a.Hits++
			out.Hits++
		}
	}
	for _, k := range kinds {
		a := by[k]
		a.Value = round(a.Value, 3)
		out.Actions = append(out.Actions, *a)
	}
	out.Value = round(out.Value, 3)
	out.Promotable = out.Pairs >= 30 && out.Value > 0
	return out, nil
}

// String is a one-line summary for notifications and logs.
func (s *ShadowScore) String() string {
	return fmt.Sprintf("%d settled pairs, %+.2fR against leaving trades alone, %d helped", s.Pairs, s.Value, s.Hits)
}
