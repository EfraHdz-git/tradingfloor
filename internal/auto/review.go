package auto

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/EfraHdz-git/tradingbud/internal/ai"
	"github.com/EfraHdz-git/tradingbud/internal/store"
)

// The Performance Review Agent reads the period's evidence (leaderboard,
// per-role results, baselines, closed trades and missed opportunities) and
// recommends concrete actions. It recommends; the owner decides.

var reviewSchema = strict(map[string]any{
	"summary": strS,
	"findings": map[string]any{"type": "array", "items": strict(map[string]any{
		"topic":    strS,
		"evidence": strS,
		"severity": enumS("info", "watch", "act"),
	})},
	"recommendations": map[string]any{"type": "array", "items": strict(map[string]any{
		"action":          enumS("change_model", "change_effort", "change_prompt", "change_policy", "pause_team", "keep"),
		"team":            strS,
		"role":            strS,
		"detail":          strS,
		"expected_effect": strS,
		"confidence":      enumS("low", "medium", "high"),
	})},
	"teams": map[string]any{"type": "array", "items": strict(map[string]any{
		"team": strS, "assessment": strS,
	})},
	"sample_size_warning": strS,
})

const reviewSystem = `You are the performance reviewer of an AI trading competition. Teams (each a provider's models in roles: discovery, confirmation, judge, manager) trade CFDs; a committee picks one idea per round for real money; every idea is paper-traded. Non-AI baselines (the screener rule's direction and a coin flip) trade the same rounds.

From the evidence only, explain why each team and role is doing better or worse, and recommend specific actions (change a role's model or reasoning effort, revise a prompt, change a policy, pause a team, or keep). Rules:
- Separate decision quality from outcome: a profitable trade does not prove a good decision. Use the baselines, counterfactuals (confirmation value, manager value), judge-grade correlations and grounding as evidence.
- Small samples are noise: say how much evidence supports each finding and put a sample_size_warning when results rest on few trades.
- Weigh cost and latency against quality.
- Never recommend raising risk limits to recover losses.
summary: at most 800 characters; each finding and recommendation at most 400.`

// Review runs the Performance Review Agent over the last `days` days.
func (e *Engine) Review(ctx context.Context, uid string, days int) (*store.Review, error) {
	var s Season
	if ok, err := e.Store.Setting(ctx, uid, "autopilot_season", &s); err != nil || !ok {
		return nil, errors.New("no season yet")
	}
	end := e.now().UTC()
	return e.reviewPeriod(ctx, uid, s, end.Add(-time.Duration(days)*24*time.Hour), end, "autopilot_review", "Autopilot performance review")
}

// reviewPeriod runs the Performance Review Agent over [start, end] of the
// season and tells the owner.
func (e *Engine) reviewPeriod(ctx context.Context, uid string, s Season, start, end time.Time, kind, title string) (*store.Review, error) {
	l := loadLineup(ctx, e.Store, uid)
	if !e.AI.Has(l.Reviewer.Provider) {
		return nil, fmt.Errorf("the reviewer's provider %s is not configured", l.Reviewer.Provider)
	}
	lb, err := e.Board(ctx, uid, s)
	if err != nil {
		return nil, err
	}
	days := max(1, int(end.Sub(start).Hours()/24+0.5))
	all, err := e.Store.Proposals(ctx, store.ProposalFilter{UserID: uid, Season: s.Number, Since: start})
	if err != nil {
		return nil, err
	}
	var closed, missed []string
	for _, p := range all {
		if p.PaperStatus != "closed" || p.R == nil {
			continue
		}
		line := fmt.Sprintf("%s %s %s %s entry %s stop %s target %s -> %s %+.2fR (%s)", p.CreatedAt.Format("01-02 15:04"), p.Kind,
			p.Team, p.Action+" "+p.Epic, num(p.Entry), num(initialStop(p)), num(p.Target), p.ExitReason, *p.R,
			clipText(anonymize(p.Thesis), 160))
		switch {
		case p.Kind == store.KindTeam && len(closed) < 80:
			closed = append(closed, line)
		case (p.Kind == store.KindDiscovery || p.Kind == store.KindRule) && *p.R > 0 && len(missed) < 40:
			missed = append(missed, line)
		}
	}
	board, _ := json.Marshal(lb)
	prompt := fmt.Sprintf("Period: %s to %s (%d days).\n\nLeaderboard, baselines and per-role results (JSON):\n%s\n\n"+
		"Closed team trades:\n%s\n\nWinning ideas that were not traded (rejected discovery ideas, rule baseline):\n%s\n",
		start.Format("2006-01-02"), end.Format("2006-01-02"), days, board, strings.Join(closed, "\n"), strings.Join(missed, "\n"))
	res, err := e.AI.Call(ctx, l.Reviewer, ai.Request{Agent: "reviewer", Trace: "", System: reviewSystem, Prompt: prompt, Schema: reviewSchema,
		MaxTokens: 12000, Timeout: 5 * time.Minute})
	e.record(ctx, uid, "", "reviewer", "", res, err)
	if err != nil {
		return nil, err
	}
	rv := &store.Review{UserID: uid, Season: s.Number, PeriodStart: start, PeriodEnd: end, Provider: l.Reviewer.Provider,
		Model: l.Reviewer.Model, Output: res.JSON, CostUSD: res.CostUSD}
	if err := e.Store.SaveReview(ctx, rv); err != nil {
		return nil, err
	}
	var out struct {
		Summary         string `json:"summary"`
		Recommendations []struct {
			Action, Team, Role, Detail string
		} `json:"recommendations"`
		Warning string `json:"sample_size_warning"`
	}
	_ = json.Unmarshal(res.JSON, &out)
	lines := []string{out.Summary}
	for _, r := range out.Recommendations {
		if r.Action != "keep" {
			lines = append(lines, fmt.Sprintf("- %s %s %s: %s", r.Action, r.Team, r.Role, r.Detail))
		}
	}
	if out.Warning != "" {
		lines = append(lines, "Note: "+out.Warning)
	}
	e.publish(ctx, uid, kind, title, strings.Join(lines, "\n"), "")
	return rv, nil
}
