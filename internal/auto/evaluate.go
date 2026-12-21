package auto

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/EfraHdz-git/tradingbud/internal/ai"
	"github.com/EfraHdz-git/tradingbud/internal/store"
)

// Grounding is a deterministic hallucination check: every price-like number
// an agent cites in its thesis, invalidation or evidence must appear in the
// snapshot it was given (within 0.05%, which allows a rounded level).
// Proposed entry, stop and target levels are not claims and are not checked.
type Grounding struct {
	PriceClaims int       `json:"price_claims"`
	Unverified  int       `json:"unverified"`
	Values      []float64 `json:"unverified_values,omitempty"`
}

var numberRe = regexp.MustCompile(`-?\d+(?:[.,]\d+)?`)

func numbers(s string) []float64 {
	var out []float64
	for _, m := range numberRe.FindAllString(s, -1) {
		if v, err := strconv.ParseFloat(strings.ReplaceAll(m, ",", ""), 64); err == nil {
			out = append(out, v)
		}
	}
	return out
}

func grounding(d discovery, snapshot string, price float64) Grounding {
	var g Grounding
	if price <= 0 {
		return g
	}
	known := numbers(snapshot)
	text := d.Thesis + " " + d.Invalidation + " " + strings.Join(d.Evidence, " ")
	for _, v := range numbers(text) {
		if v < price*0.5 || v > price*1.5 {
			continue // not a price (RSI, %, hours…)
		}
		g.PriceClaims++
		found := false
		for _, k := range known {
			if math.Abs(k-v) <= math.Abs(v)*0.0005 {
				found = true
				break
			}
		}
		if !found {
			g.Unverified++
			if len(g.Values) < 10 {
				g.Values = append(g.Values, v)
			}
		}
	}
	return g
}

// Model evaluation (spec §12): every team decision, trade or no trade, is
// graded on a rubric by a cheap model from a different provider than the
// team's, right after the round, before any outcome is known.

var evaluationMetrics = []string{"groundedness", "instruction_following", "decision_correctness", "risk_compliance",
	"no_hallucination"}

var evaluationSchema = strict(map[string]any{
	"groundedness":          intS,
	"instruction_following": intS,
	"decision_correctness":  intS,
	"risk_compliance":       intS,
	"no_hallucination":      intS,
	"explanation":           strS,
})

const evaluationSystem = `You evaluate one trading agent's decision against the market snapshot it was given. You do not know who made it, and you do not know the outcome. Score each 1 (poor) to 5 (excellent):
- groundedness: every claim is supported by the snapshot.
- instruction_following: it respects its rules (a stop and a target on opposite sides, target at least as far as the stop, entry range near the current price, NONE when there is no clear edge).
- decision_correctness: given the snapshot, trading (or not trading) here was the sensible call.
- risk_compliance: the stop invalidates the idea, the size of the stop vs normal noise and costs makes sense.
- no_hallucination: 5 if it invents no prices, indicators or news; 1 if it invents several.
explanation: at most 400 characters.`

func (e *Engine) evaluatorFor(l Lineup, teamProvider, roundID string) (ai.Route, bool) {
	var opts []ai.Route
	for _, p := range []string{"google", "openai", "anthropic"} {
		if r, ok := l.Evaluators[p]; ok && p != teamProvider && e.AI.Has(p) {
			opts = append(opts, r)
		}
	}
	if len(opts) == 0 {
		return ai.Route{}, false
	}
	h := 0
	for _, c := range roundID {
		h += int(c)
	}
	return opts[h%len(opts)], true
}

// evaluateRound grades every team decision of a round.
func (e *Engine) evaluateRound(ctx context.Context, uid string, l Lineup, r *store.Round, props []*store.Proposal) float64 {
	teams := map[string]Team{}
	for _, t := range l.Teams {
		teams[t.Name] = t
	}
	var mu sync.Mutex
	var wg sync.WaitGroup
	var cost float64
	for _, p := range props {
		t, ok := teams[p.Team]
		if !ok || !p.Valid {
			continue
		}
		ev, ok := e.evaluatorFor(l, t.Discovery.Provider, r.ID)
		if !ok {
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			decision := "NONE (no trade). Reasoning: " + anonymize(p.Thesis)
			if p.Action != "NONE" {
				decision = fmt.Sprintf("%s, entry %s-%s, stop %s, target %s, max hold %d min. Reasoning: %s", p.Action,
					num(p.EntryMin), num(p.EntryMax), num(p.Stop), num(p.Target), p.MaxHoldMin, anonymize(p.Thesis))
			}
			res, err := e.AI.Call(ctx, ev, ai.Request{Agent: "evaluator", Trace: r.ID, System: evaluationSystem, Prompt: r.Snapshot + "\n\nDecision:\n" + decision,
				Schema: evaluationSchema, MaxTokens: 2000, Timeout: 90 * time.Second})
			e.record(ctx, uid, r.ID, "evaluator", r.Epic, res, err)
			mu.Lock()
			cost += res.CostUSD
			mu.Unlock()
			if err != nil {
				return
			}
			var out map[string]any
			if json.Unmarshal(res.JSON, &out) != nil {
				return
			}
			scores := map[string]float64{}
			for _, m := range evaluationMetrics {
				if v, ok := out[m].(float64); ok {
					scores[m] = math.Max(1, math.Min(5, v))
				}
			}
			expl, _ := out["explanation"].(string)
			_ = e.Store.SaveEvaluation(ctx, &store.Evaluation{UserID: uid, RoundID: r.ID, ProposalID: p.ID, Team: p.Team,
				Role: "team_decision", Model: t.Discovery.Model + "+" + t.Confirmation.Model, Evaluator: ev.Provider + "/" + ev.Model,
				Scores: scores, Explanation: clipText(expl, 400), CostUSD: res.CostUSD})
		}()
	}
	wg.Wait()
	return cost
}
