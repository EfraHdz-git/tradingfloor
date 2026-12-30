package auto

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/EfraHdz-git/tradingbud/internal/store"
)

// The round flow (owner only): a round's steps as they happen, from each
// team's discovery to the committee's pick and the trade, for the live
// round panel and the replay of past rounds. Every agent call is saved as it
// finishes, so reading the round again shows how far it has got.

// RoundStep is one agent call in a round.
type RoundStep struct {
	Team      string    `json:"team,omitempty"`
	Role      string    `json:"role"`
	Provider  string    `json:"provider"`
	Model     string    `json:"model"`
	Effort    string    `json:"effort,omitempty"`
	Status    string    `json:"status"` // ok, error, invalid, blocked, security_blocked
	At        time.Time `json:"at"`
	LatencyMs int64     `json:"latency_ms"`
	CostUSD   float64   `json:"cost_usd"`
	Summary   string    `json:"summary"`           // the answer in a line, e.g. "Buy GOLD 2649-2651, stop 2640, target 2670"
	Result    string    `json:"result,omitempty"`  // BUY, SELL, NONE; CONFIRM, ADJUST, REJECT, WAIT; the committee's pick
	Decides   bool      `json:"decides,omitempty"` // the committee whose decision counted
	Error     string    `json:"error,omitempty"`
}

// RoundDetail is a round with its steps and proposals.
type RoundDetail struct {
	Round     *store.Round      `json:"round"`
	Decider   string            `json:"decider,omitempty"` // the deciding committee's provider
	Teams     []string          `json:"teams"`             // contenders, in label order
	Steps     []RoundStep       `json:"steps"`
	Proposals []*store.Proposal `json:"proposals"`
}

// RoundSummary is one line of the rounds list.
type RoundSummary struct {
	ID         string    `json:"id"`
	Epic       string    `json:"epic"`
	Trigger    string    `json:"trigger"`
	Status     string    `json:"status"`
	WinnerTeam string    `json:"winner_team,omitempty"`
	LiveStatus string    `json:"live_status,omitempty"`
	LiveNote   string    `json:"live_note,omitempty"`
	LiveR      *float64  `json:"live_r,omitempty"`
	CostUSD    float64   `json:"cost_usd"`
	CreatedAt  time.Time `json:"created_at"`
}

// Rounds lists the latest rounds, newest first.
func (e *Engine) Rounds(ctx context.Context, uid string, limit int) ([]RoundSummary, error) {
	rs, err := e.Store.Rounds(ctx, uid, time.Time{}, "", limit)
	if err != nil {
		return nil, err
	}
	out := make([]RoundSummary, 0, len(rs))
	for _, r := range rs {
		if r.Trigger == TriggerStrategy {
			continue // the strategy league's paper trades are not rounds
		}
		out = append(out, RoundSummary{ID: r.ID, Epic: r.Epic, Trigger: r.Trigger, Status: r.Status, WinnerTeam: r.WinnerTeam,
			LiveStatus: r.LiveStatus, LiveNote: r.LiveNote, LiveR: r.LiveR, CostUSD: round(r.CostUSD, 4), CreatedAt: r.CreatedAt})
	}
	return out, nil
}

// RoundDetail is one round's flow.
func (e *Engine) RoundDetail(ctx context.Context, uid, id string) (*RoundDetail, error) {
	r, err := e.Store.Round(ctx, id)
	if err != nil {
		return nil, err
	}
	if r.UserID != uid {
		return nil, store.ErrNotFound
	}
	decs, err := e.Store.RoundDecisions(ctx, uid, id, r.CreatedAt.Add(-time.Minute), r.CreatedAt.Add(3*time.Hour))
	if err != nil {
		return nil, err
	}
	ps, err := e.Store.Proposals(ctx, store.ProposalFilter{RoundID: id})
	if err != nil {
		return nil, err
	}
	out := &RoundDetail{Round: r, Proposals: ps}
	var c struct {
		Decider string `json:"decider"`
	}
	_ = json.Unmarshal(r.Committee, &c)
	out.Decider = c.Decider
	// Contenders: the blind labels (A, B, ...) in order, then any team that
	// played without one.
	labels := make([]string, 0, len(r.Labels))
	for l := range r.Labels {
		labels = append(labels, l)
	}
	sort.Strings(labels)
	seen := map[string]bool{}
	for _, l := range labels {
		if t := r.Labels[l]; !seen[t] {
			seen[t] = true
			out.Teams = append(out.Teams, t)
		}
	}
	for _, d := range decs {
		if d.Team != "" && !seen[d.Team] && d.Role == "discovery" {
			seen[d.Team] = true
			out.Teams = append(out.Teams, d.Team)
		}
	}
	for _, d := range decs {
		st := RoundStep{Team: d.Team, Role: d.Role, Provider: d.Provider, Model: d.Model, Effort: d.Effort, Status: d.Status,
			At: d.CreatedAt, LatencyMs: d.LatencyMs, CostUSD: round(d.CostUSD, 5), Error: clipText(d.Error, 200)}
		out2, _ := d.Output.(map[string]any)
		st.Summary, st.Result = stepSummary(d.Role, out2, r)
		if d.Role == "committee" && d.Provider == c.Decider {
			st.Decides = true
		}
		if d.Status != "ok" && st.Summary == "" {
			st.Summary = map[string]string{"blocked": "skipped: budget spent", "security_blocked": "stopped by screening",
				"invalid": "answer could not be read"}[d.Status]
			if st.Summary == "" {
				st.Summary = "failed"
			}
		}
		out.Steps = append(out.Steps, st)
	}
	return out, nil
}

// stepSummary turns an agent's answer into a line and its key result.
func stepSummary(role string, o map[string]any, r *store.Round) (string, string) {
	if o == nil {
		return "", ""
	}
	str := func(k string) string { v, _ := o[k].(string); return v }
	num := func(k string) float64 { v, _ := o[k].(float64); return v }
	side := func(a string) string {
		switch a {
		case "BUY":
			return "Buy"
		case "SELL":
			return "Sell"
		}
		return a
	}
	team := func(label string) string {
		if t := r.Labels[label]; t != "" {
			return t
		}
		return label
	}
	switch role {
	case "discovery":
		a := str("action")
		if a == "NONE" || a == "" {
			why := clipText(str("thesis"), 120)
			if why != "" {
				return "No trade: " + why, "NONE"
			}
			return "No trade", "NONE"
		}
		return fmt.Sprintf("%s %s %s–%s, stop %s, target %s", side(a), r.Epic, fmtNum(num("entry_min")), fmtNum(num("entry_max")),
			fmtNum(num("stop")), fmtNum(num("target"))), a
	case "confirmation":
		v := str("verdict")
		label := map[string]string{"CONFIRM": "Confirmed", "ADJUST": "Adjusted", "REJECT": "Rejected", "WAIT": "Wait for the entry"}[v]
		if label == "" {
			label = v
		}
		if v == "ADJUST" {
			label += fmt.Sprintf(": stop %s, target %s", fmtNum(num("stop")), fmtNum(num("target")))
		}
		if why := clipText(str("reason"), 120); why != "" {
			label += " · " + why
		}
		return label, v
	case "judge":
		sc, _ := o["scores"].([]any)
		var parts []string
		for _, x := range sc {
			m, _ := x.(map[string]any)
			if m == nil {
				continue
			}
			l, _ := m["label"].(string)
			var sum float64
			for _, k := range []string{"groundedness", "logic", "risk_discipline", "consistency"} {
				v, _ := m[k].(float64)
				sum += v
			}
			parts = append(parts, fmt.Sprintf("%s %.1f", teamName(team(l)), sum/4))
		}
		if len(parts) == 0 {
			return "Nothing to grade", ""
		}
		return "Graded " + strings.Join(parts, ", "), ""
	case "committee":
		w := str("winner")
		why := clipText(str("reason"), 140)
		if w == "" || w == "NONE" {
			return strings.TrimSuffix("Picked no trade · "+why, " · "), "NONE"
		}
		return strings.TrimSuffix(fmt.Sprintf("Picked %s (%s) · %s", teamName(team(w)), w, why), " · "), team(w)
	case "manager":
		return strings.TrimSuffix(fmt.Sprintf("%v · %s", o["action"], clipText(str("reason"), 120)), " · "), str("action")
	case "evaluator":
		return clipText(str("explanation"), 140), ""
	}
	return "", ""
}

// fmtNum prints a price without trailing zeros.
func fmtNum(v float64) string {
	s := fmt.Sprintf("%.5f", v)
	s = strings.TrimRight(strings.TrimRight(s, "0"), ".")
	return s
}

// teamName is a team's display name in step summaries.
func teamName(t string) string {
	switch t {
	case "gemini":
		return "Gemini"
	case "openai":
		return "OpenAI"
	case "anthropic":
		return "Anthropic"
	case ChatGPTTeam:
		return "ChatGPT"
	case BaselineRule:
		return "Simple rule"
	}
	return t
}
