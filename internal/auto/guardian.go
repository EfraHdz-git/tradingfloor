package auto

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/EfraHdz-git/tradingbud/internal/ai"
	"github.com/EfraHdz-git/tradingbud/internal/store"
)

// The trade guardian (rule-only mode, the owner's decision of 2026-12-30):
// it manages the paper copy of each rule trade the way the owner saved
// trades by hand: when the copy has used 75% of its time limit, or the price
// is within 25% of the stop distance from the stop, it judges from the
// hourly and 4-hour picture whether to give the trade time or room. It never
// tightens; it can extend the time limit once, widen the stop once (just
// beyond the nearest swing, at most half an hourly ATR further) or close a
// clearly broken setup. Paper only: its calls are scored against the
// untouched rule trade before it could ever manage a live one.

var guardianSchema = strict(map[string]any{
	"action":   enumS("HOLD", "EXTEND_TIME", "WIDEN_STOP", "CLOSE"),
	"new_stop": numS,
	"reason":   strS,
})

const guardianSystem = `You guard one open trade of a simple rule-based strategy (a breakout or bounce at an hourly swing, stop 1 hourly ATR, target 1.5 ATR, 4-hour limit). You are asked only at two moments: the trade has used most of its time limit, or the price is close to its stop.

Decide from the hourly and 4-hour picture given (trend, swing structure, momentum) whether the trade still has a sound reason to work:
- HOLD: nothing to change.
- EXTEND_TIME: the move is still developing in the trade's favour or the bigger trend supports it; give it its original time again (once per trade).
- WIDEN_STOP: the price is near the stop but the bigger trend and structure still support the trade; give the stop room to just beyond the nearest swing (new_stop). It may be at most half an hourly ATR further than the current stop, once per trade. Never move the stop closer.
- CLOSE: only if the setup is clearly broken (the structure it relied on has failed and the trend has turned against it).
Do not tighten stops and do not take profit early. Use only the numbers given. reason: at most 300 characters. For every action other than WIDEN_STOP set new_stop to 0.`

type guardianDecision struct {
	Action  string  `json:"action"`
	NewStop float64 `json:"new_stop"`
	Reason  string  `json:"reason"`
}

// isShadowCopy says whether a proposal is the guardian's paper copy of a
// rule trade.
func isShadowCopy(p *store.Proposal) bool {
	if p.Kind != store.KindRuleManaged {
		return false
	}
	var d struct {
		Shadow bool `json:"shadow"`
	}
	return json.Unmarshal(p.Detail, &d) == nil && d.Shadow
}

func hasTrigger(p *store.Proposal, key string) bool {
	return strings.Contains(","+p.Triggers+",", ","+key+",")
}

// guardTrigger says whether the guardian should be asked about its copy now:
// once when 75% of the time limit is used, once when the price comes within
// 25% of the stop distance from the stop.
func guardTrigger(p *store.Proposal, exitPx float64, now time.Time) (key, why string) {
	if p.HoldUntil != nil && p.MaxHoldMin > 0 && !hasTrigger(p, "guard:time") {
		hold := time.Duration(p.MaxHoldMin) * time.Minute
		opened := p.HoldUntil.Add(-hold)
		if used := now.Sub(opened); used >= hold*3/4 {
			return "guard:time", fmt.Sprintf("it has used %.0f%% of its %s time limit", 100*used.Minutes()/hold.Minutes(), hold)
		}
	}
	sign := 1.0
	if p.Action == "SELL" {
		sign = -1
	}
	dist := math.Abs(p.Entry - p.Stop)
	if from := (exitPx - p.Stop) * sign; dist > 0 && from > 0 && from <= 0.25*dist && !hasTrigger(p, "guard:stop") {
		return "guard:stop", fmt.Sprintf("the price is %.0f%% of the stop distance away from the stop", 100*from/dist)
	}
	return "", ""
}

// applyGuardian applies the guardian's decision to its paper copy within its
// bounds: one time extension, one stop widening of at most half an hourly
// ATR (never closer), and a close. It returns a note when something changed.
func applyGuardian(p *store.Proposal, d guardianDecision, atrH, exitPx float64, now time.Time) string {
	var flags struct {
		Extended bool `json:"guardian_extended"`
		Widened  bool `json:"guardian_widened"`
	}
	_ = json.Unmarshal(p.Detail, &flags)
	sign := 1.0
	if p.Action == "SELL" {
		sign = -1
	}
	who := fmt.Sprintf("guardian %s %s (paper)", p.Action, p.Epic)
	switch d.Action {
	case "EXTEND_TIME":
		if flags.Extended || p.HoldUntil == nil || p.MaxHoldMin <= 0 {
			return ""
		}
		h := p.HoldUntil.Add(time.Duration(p.MaxHoldMin) * time.Minute)
		p.HoldUntil = &h
		setDetail(p, "guardian_extended", true)
		return fmt.Sprintf("%s: time limit extended to %s. %s", who, h.Format("15:04 MST"), clipText(d.Reason, 200))
	case "WIDEN_STOP":
		if flags.Widened || atrH <= 0 || d.NewStop <= 0 {
			return ""
		}
		if (p.Stop-d.NewStop)*sign <= 0 {
			return "" // closer or equal: the guardian never tightens
		}
		stop := d.NewStop
		if limit := p.Stop - sign*0.5*atrH; (stop-limit)*sign < 0 {
			stop = limit // at most half an hourly ATR further
		}
		if (exitPx-stop)*sign <= 0 {
			return ""
		}
		old := p.Stop
		p.Stop = stop
		setDetail(p, "guardian_widened", true)
		return fmt.Sprintf("%s: stop %s -> %s. %s", who, num(old), num(stop), clipText(d.Reason, 200))
	case "CLOSE":
		closePaper(p, exitPx, "closed by guardian", now)
		return fmt.Sprintf("%s: closed. %s", who, clipText(d.Reason, 200))
	}
	return ""
}

// guard asks the guardian about its copy and applies the answer.
func (e *Engine) guard(ctx context.Context, uid string, r ai.Route, v *marketView, p *store.Proposal, exitPx float64,
	why string, now time.Time) (float64, string) {
	sign := 1.0
	if p.Action == "SELL" {
		sign = -1
	}
	risk := math.Abs(p.Entry - initialStop(p))
	rNow := 0.0
	if risk > 0 {
		rNow = (exitPx - p.Entry) * sign / risk
	}
	left := "no time limit"
	if p.HoldUntil != nil {
		left = fmt.Sprintf("%s left", p.HoldUntil.Sub(now).Round(time.Minute))
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "Trade (paper): %s %s, entry %s, stop %s (initially %s), target %s, %s. Now %s: %+.2fR.\nWhy it was opened: %s\nWHY YOU ARE ASKED NOW: %s.\n",
		p.Action, p.Epic, num(p.Entry), num(p.Stop), num(initialStop(p)), num(p.Target), left, num(exitPx), rNow, p.Thesis, why)
	atrH := 0.0
	if v != nil {
		atrH = v.ATRH
		fmt.Fprintf(&sb, "Hourly: ATR %s, RSI %.0f, last swing high %s, last swing low %s.\n", num(v.ATRH), v.RSIH, num(v.SwingHi), num(v.SwingLo))
		if n := len(v.Hourly); n > 0 {
			// The hourly trend: price against its 50-hour average; the 4-hour
			// picture: the last six 4-hour closes.
			from := max(0, n-51)
			var sum float64
			for _, c := range v.Hourly[from : n-1] {
				sum += c.Close
			}
			if k := n - 1 - from; k > 0 {
				fmt.Fprintf(&sb, "Hourly close %s against its %d-hour average %s.\n", num(v.Hourly[n-2].Close), k, num(sum/float64(k)))
			}
			var fours []string // every fourth completed hourly close, oldest first
			for k := 5; k >= 0; k-- {
				if i := n - 2 - 4*k; i >= 0 {
					fours = append(fours, num(v.Hourly[i].Close))
				}
			}
			if len(fours) > 0 {
				fmt.Fprintf(&sb, "Last 4-hour closes (oldest first): %s.\n", strings.Join(fours, " "))
			}
		}
	}
	agent := ShadowTeam + ":rule_manager"
	res, err := e.AI.Call(ctx, r, ai.Request{Agent: agent, Trace: p.RoundID, System: guardianSystem, Prompt: sb.String(),
		Schema: guardianSchema, MaxTokens: 2000, Timeout: 60 * time.Second})
	e.record(ctx, uid, p.RoundID, agent, p.Epic, res, err)
	var cost float64
	if res != nil {
		cost = res.CostUSD
	}
	p.Reviews++
	p.LastReviewAt = &now
	if err != nil {
		return cost, ""
	}
	var d guardianDecision
	if json.Unmarshal(res.JSON, &d) != nil {
		return cost, ""
	}
	return cost, applyGuardian(p, d, atrH, exitPx, now)
}
