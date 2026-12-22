package live

import (
	"encoding/json"

	"github.com/EfraHdz-git/tradingbud/internal/store"
)

// refreshers are domain events after which the account must be read again.
var refreshers = map[string]bool{
	store.EvExecutionCompleted: true, store.EvExecutionFailed: true, store.EvExecutionReconcile: true,
	store.EvPositionOpened: true, store.EvPositionClosed: true, store.EvPositionProtection: true,
}

// ownerOnly events carry money, sizes or security detail.
var ownerOnly = map[string]bool{
	store.EvExecutionStarted: true, store.EvExecutionCompleted: true, store.EvExecutionFailed: true,
	store.EvExecutionReconcile: true, store.EvRiskValidated: true, store.EvRiskException: true,
	store.EvSecurityViolation: true, store.EvBudgetThreshold: true,
}

// FromStore turns a committed domain event into UI events: a public one
// (team, role, market and outcome only) and, where it carries money or
// security detail, a private one for the owner. refresh says whether the
// account cache should be read again.
func FromStore(e store.OutboxEvent) (out []Event, refresh bool) {
	var p map[string]any
	_ = json.Unmarshal(e.Payload, &p)
	pick := func(keys ...string) map[string]any {
		m := map[string]any{}
		for _, k := range keys {
			if v, ok := p[k]; ok {
				m[k] = v
			}
		}
		return m
	}
	refresh = refreshers[e.Type]
	switch {
	case e.Type == store.EvModelInvocation:
		// The floor moves a step: this agent finished its part of the round.
		out = append(out, Event{Type: "agent.done", At: e.CreatedAt, Public: true,
			Data: pick("round_id", "team", "role", "provider", "model", "status")})
	case e.Type == store.EvPositionOpened:
		out = append(out, Event{Type: "position.opened", At: e.CreatedAt, Public: true, Data: withID(pick("epic", "team"), e)})
	case e.Type == store.EvPositionClosed:
		d := withID(pick("epic", "team"), e)
		if r, ok := p["r"].(float64); ok {
			d["outcome"] = outcome(r)
		}
		out = append(out, Event{Type: "position.closed", At: e.CreatedAt, Public: true, Data: d})
	case e.Type == store.EvPositionProtection || e.Type == store.EvPositionMilestone || e.Type == store.EvPositionCloseRequested:
		out = append(out, Event{Type: "position.update", At: e.CreatedAt, Public: true,
			Data: withID(map[string]any{"epic": p["epic"], "team": p["team"], "change": e.Type}, e)})
	case len(e.Type) > 10 && e.Type[:10] == "candidate.":
		out = append(out, Event{Type: "candidate", At: e.CreatedAt, Public: true,
			Data: withID(map[string]any{"epic": p["epic"], "team": p["team"], "change": e.Type[10:]}, e)})
	case e.Type == store.EvScanCompleted:
		out = append(out, Event{Type: "scan", At: e.CreatedAt, Public: true, Data: pick("markets", "picked")})
	case e.Type == store.EvModelEvaluation:
		out = append(out, Event{Type: "evaluation", At: e.CreatedAt, Public: true, Data: pick("round_id", "team", "evaluator")})
	}
	if ownerOnly[e.Type] {
		out = append(out, Event{Type: "owner." + e.Type, At: e.CreatedAt, Data: p})
	}
	return out, refresh
}

func withID(m map[string]any, e store.OutboxEvent) map[string]any {
	m["id"] = e.AggregateID
	return m
}

func outcome(r float64) string {
	switch {
	case r > 0.05:
		return "win"
	case r < -0.05:
		return "loss"
	}
	return "flat"
}
