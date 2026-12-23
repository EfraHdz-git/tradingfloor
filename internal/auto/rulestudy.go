package auto

import (
	"context"
	"encoding/json"
	"math"

	"github.com/EfraHdz-git/tradingbud/internal/ai"
	"github.com/EfraHdz-git/tradingbud/internal/capital"
	"github.com/EfraHdz-git/tradingbud/internal/store"
)

// The simple rule's study (decided 2026-12-23): does AI improve a
// deterministic strategy, or make it worse? Each round the rule's idea is
//   - the original: paper-traded as is, never touched (kind rule);
//   - AI-checked: a team's confirmation agent (rotating by round) confirms,
//     adjusts, holds back or rejects it (kind rule_confirmed);
//   - AI-managed: a copy a team's manager (the same team) manages like its own
//     trades (kind rule_managed).
// All three use the same paper fills, spread and costs. The rule also
// competes blind in the committee, paper only.

// ruleStudy returns the rule's AI-checked and AI-managed versions for a round.
func (e *Engine) ruleStudy(ctx context.Context, uid string, r *store.Round, l Lineup, rule *store.Proposal, snap string,
	m *capital.MarketRules) []*store.Proposal {
	if rule == nil || len(l.Teams) == 0 {
		return nil
	}
	t := l.Teams[rotation(r.ID+":rule", len(l.Teams))]
	copyOf := func(kind string) *store.Proposal {
		c := *rule
		c.ID, c.Kind, c.Label, c.Winner, c.Detail = "", kind, "", false, nil
		setDetail(&c, "study_team", t.Name)
		return &c
	}
	managed := copyOf(store.KindRuleManaged)
	if !e.AI.Has(t.Confirmation.Provider) {
		return []*store.Proposal{managed}
	}
	checked := copyOf(store.KindRuleConfirmed)
	d := discovery{idea: idea{Action: rule.Action, EntryMin: rule.EntryMin, EntryMax: rule.EntryMax, Stop: rule.Stop,
		Target: rule.Target, MaxHold: rule.MaxHoldMin, Confidence: 0.5, Thesis: rule.Thesis}}
	prop, _ := json.Marshal(d)
	res, err := e.AI.Call(ctx, t.Confirmation, ai.Request{Agent: t.Name + ":rule_check", Trace: r.ID, System: confirmationSystem,
		Prompt: snap + "\n\nYour colleague's proposal (JSON):\n" + string(prop) + levelsLine(d.idea, m.Bid, m.Offer),
		Schema: confirmationSchema, MaxTokens: 8000})
	e.record(ctx, uid, r.ID, t.Name+":rule_check", r.Epic, res, err)
	if res != nil {
		r.CostUSD += res.CostUSD
	}
	var c confirmation
	if err != nil || json.Unmarshal(res.JSON, &c) != nil {
		return []*store.Proposal{managed} // no AI check this round: nothing to compare
	}
	setDetail(checked, "verdict", c.Verdict)
	setDetail(checked, "reason", clipText(c.Reason, 300))
	switch c.Verdict {
	case "REJECT":
		checked.Action, checked.PaperStatus = "NONE", "none" // the AI said no: this version doesn't trade
	case "ADJUST", "WAIT":
		if c.EntryMin > 0 && c.Stop > 0 && c.Target > 0 {
			adj := idea{Action: rule.Action, EntryMin: c.EntryMin, EntryMax: c.EntryMax, Stop: c.Stop, Target: c.Target}
			if levelsOK(adj, m.Bid, m.Offer) == nil {
				checked.EntryMin, checked.EntryMax, checked.Stop, checked.Target = c.EntryMin, c.EntryMax, c.Stop, c.Target
			}
		}
		if c.MaxHold > 0 {
			checked.MaxHoldMin = int(math.Min(math.Max(float64(c.MaxHold), 15), 1440))
		}
		if c.Verdict == "WAIT" {
			setDetail(checked, "wait_minutes", min(max(c.RetryAfter, 5), 120))
		}
	}
	return []*store.Proposal{checked, managed}
}

// RuleStudy compares the rule's three versions and the committee's picks of it.
type RuleStudy struct {
	Original       VersionStats `json:"original"`
	AIChecked      VersionStats `json:"ai_checked"`
	AIManaged      VersionStats `json:"ai_managed"`
	CommitteeShown int          `json:"rounds_in_committee"`
	CommitteePicks int          `json:"committee_picks"`
	PickedR        float64      `json:"picked_total_r"` // the rule's result in the rounds the committee picked it
	Note           string       `json:"note"`
}

// VersionStats is one version's closed paper results.
type VersionStats struct {
	Closed int     `json:"closed"`
	TotalR float64 `json:"total_r"`
	AvgR   float64 `json:"avg_r"`
	Won    int     `json:"won"`
	Money  float64 `json:"money"`
}

func ruleStudyStats(all []*store.Proposal, rounds []*store.Round) *RuleStudy {
	rs := &RuleStudy{Note: "paper only: the rule doesn't trade live before 100 closed trades and an owner decision"}
	add := func(v *VersionStats, p *store.Proposal) {
		if p.PaperStatus != "closed" || p.R == nil {
			return
		}
		v.Closed++
		v.TotalR += *p.R
		if *p.R > 0 {
			v.Won++
		}
		if m, ok := Money(p); ok {
			v.Money += m
		}
	}
	ruleR := map[string]float64{}
	for _, p := range all {
		switch p.Kind {
		case store.KindRule:
			add(&rs.Original, p)
			if p.Label != "" {
				rs.CommitteeShown++
			}
			if p.R != nil && p.PaperStatus == "closed" {
				ruleR[p.RoundID] = *p.R
			}
		case store.KindRuleConfirmed:
			add(&rs.AIChecked, p)
		case store.KindRuleManaged:
			add(&rs.AIManaged, p)
		}
	}
	for _, r := range rounds {
		if r.WinnerTeam == BaselineRule {
			rs.CommitteePicks++
			rs.PickedR += ruleR[r.ID]
		}
	}
	for _, v := range []*VersionStats{&rs.Original, &rs.AIChecked, &rs.AIManaged} {
		v.TotalR, v.Money = round(v.TotalR, 3), round(v.Money, 2)
		if v.Closed > 0 {
			v.AvgR = round(v.TotalR/float64(v.Closed), 3)
		}
	}
	rs.PickedR = round(rs.PickedR, 3)
	return rs
}
