package auto

import (
	"context"
	"encoding/json"
	"math"
	"sort"

	"github.com/EfraHdz-git/tradingbud/internal/store"
)

// RoleStats evaluates one agent role run by one model at one effort, using
// every model call it made and the paper outcomes of what it decided.
type RoleStats struct {
	Role     string `json:"role"` // discovery, confirmation, judge, manager, committee, scout, reviewer
	Team     string `json:"team,omitempty"`
	Provider string `json:"provider"`
	Model    string `json:"model"`
	Effort   string `json:"effort"`

	Calls        int     `json:"calls"`
	SchemaOKPct  float64 `json:"schema_ok_pct"`
	ErrorPct     float64 `json:"error_pct"`            // provider errors, schema failures, timeouts
	BudgetPct    float64 `json:"budget_blocked_pct"`   // refused because a budget was spent
	SecurityPct  float64 `json:"security_blocked_pct"` // stopped by Model Armor (or screening unavailable)
	CostUSD      float64 `json:"cost_usd"`
	CostPerCall  float64 `json:"cost_per_call_usd"`
	LatencyP50Ms int64   `json:"latency_p50_ms"`
	LatencyP95Ms int64   `json:"latency_p95_ms"`
	LatencyP99Ms int64   `json:"latency_p99_ms"`
	AvgReasonTok float64 `json:"avg_reasoning_tokens"`

	// Discovery: how often it proposes a trade, how its own ideas did before
	// confirmation touched them, and how many price claims weren't in the snapshot.
	TradeRatePct float64 `json:"trade_rate_pct,omitempty"`
	IdeasSettled int     `json:"ideas_settled,omitempty"`
	IdeasR       float64 `json:"ideas_total_r,omitempty"`
	// Forced setups: the trade it would have taken on the rounds it said NONE.
	ForcedSettled    int     `json:"forced_settled,omitempty"`
	ForcedR          float64 `json:"forced_total_r,omitempty"`
	UnverifiedPctMax float64 `json:"unverified_price_claims_pct,omitempty"`

	// Confirmation: verdict mix; value = final R minus the discovery idea's R
	// (positive: its rejections and adjustments helped); correct rejections =
	// rejected ideas that would have lost.
	Confirms int `json:"confirms,omitempty"`
	Adjusts  int `json:"adjusts,omitempty"`
	Rejects  int `json:"rejects,omitempty"`
	Waits    int `json:"waits,omitempty"` // valid idea, entry not ready yet
	// Waits against entering at once: the team trade's R (0 if it never
	// entered) minus its "enter now" copy's R, over settled pairs.
	WaitPairs         int     `json:"wait_pairs_settled,omitempty"`
	WaitValueR        float64 `json:"wait_value_r,omitempty"`
	ValueR            float64 `json:"value_added_r,omitempty"`
	CorrectRejectPct  float64 `json:"correct_reject_pct,omitempty"`
	SettledComparison int     `json:"settled_comparisons,omitempty"`

	// Judge: correlation of its grades with the graded proposals' results.
	ScoreOutcomeCorr *float64 `json:"score_outcome_corr,omitempty"`
	GradedSettled    int      `json:"graded_settled,omitempty"`

	// Manager: actions taken and value = managed R minus the unmanaged twin's R.
	Reviews     int `json:"reviews,omitempty"`
	StopMoves   int `json:"stop_moves,omitempty"`
	Closes      int `json:"closes,omitempty"`
	ManagedVsNo int `json:"managed_pairs_settled,omitempty"`
}

func pearson(xs, ys []float64) *float64 {
	n := float64(len(xs))
	if len(xs) < 3 || len(xs) != len(ys) {
		return nil
	}
	var sx, sy, sxx, syy, sxy float64
	for i := range xs {
		sx, sy = sx+xs[i], sy+ys[i]
		sxx, syy, sxy = sxx+xs[i]*xs[i], syy+ys[i]*ys[i], sxy+xs[i]*ys[i]
	}
	d := math.Sqrt((n*sxx - sx*sx) * (n*syy - sy*sy))
	if d == 0 {
		return nil
	}
	c := round((n*sxy-sx*sy)/d, 3)
	return &c
}

type roleKey struct{ role, team, provider, model, effort string }

func (e *Engine) roleStats(ctx context.Context, uid string, s Season, props []*store.Proposal) []RoleStats {
	decs, err := e.Store.Decisions(ctx, uid, s.StartedAt, 1000000)
	if err != nil {
		return nil
	}
	acc := map[roleKey]*RoleStats{}
	lat := map[roleKey][]int64{}
	reason := map[roleKey]int{}
	ok := map[roleKey]int{}
	errs, budget, security := map[roleKey]int{}, map[roleKey]int{}, map[roleKey]int{}
	who := map[string]roleKey{} // round|team|role -> the route that played it
	verdicts := map[string]string{}
	for _, d := range decs {
		k := roleKey{d.Role, d.Team, d.Provider, d.Model, d.Effort}
		if d.Role == "" || d.Role == "check" {
			continue
		}
		a := acc[k]
		if a == nil {
			a = &RoleStats{Role: d.Role, Team: d.Team, Provider: d.Provider, Model: d.Model, Effort: d.Effort}
			acc[k] = a
		}
		a.Calls++
		a.CostUSD += d.CostUSD
		lat[k] = append(lat[k], d.LatencyMs)
		reason[k] += d.ReasonTokens
		if d.SchemaStatus == "PASS" {
			ok[k]++
		}
		switch d.Status {
		case "ok":
		case "blocked":
			budget[k]++
		case "security_blocked":
			security[k]++
		default:
			errs[k]++
		}
		who[d.CandidateID+"|"+d.Team+"|"+d.Role] = k
		if out, _ := d.Output.(map[string]any); out != nil {
			if v, _ := out["verdict"].(string); v != "" && d.Role == "confirmation" {
				verdicts[d.CandidateID+"|"+d.Team] = v
				switch v {
				case "CONFIRM":
					a.Confirms++
				case "ADJUST":
					a.Adjusts++
				case "REJECT":
					a.Rejects++
				case "WAIT":
					a.Waits++
				}
			}
			if d.Role == "manager" {
				a.Reviews++
				switch out["action"] {
				case "MOVE_STOP", "MODIFY_PROTECTION":
					a.StopMoves++
				case "CLOSE":
					a.Closes++
				}
			}
		}
	}

	byRoundTeam := map[string]map[string]*store.Proposal{} // round|team -> kind -> proposal
	for _, p := range props {
		key := p.RoundID + "|" + p.Team
		if byRoundTeam[key] == nil {
			byRoundTeam[key] = map[string]*store.Proposal{}
		}
		byRoundTeam[key][p.Kind] = p
	}
	settled := func(p *store.Proposal) (float64, bool) { return rOf(p) }

	disc := map[roleKey]*struct{ ideas, trades, claims, unverified int }{}
	judgeX, judgeY := map[roleKey][]float64{}, map[roleKey][]float64{}
	for key, kinds := range byRoundTeam {
		team := kinds[store.KindTeam]
		if team == nil {
			continue
		}
		var detail map[string]any
		_ = json.Unmarshal(team.Detail, &detail)

		// Discovery.
		if k, found := who[key+"|discovery"]; found {
			st := disc[k]
			if st == nil {
				st = &struct{ ideas, trades, claims, unverified int }{}
				disc[k] = st
			}
			st.ideas++
			idea := team
			if o := kinds[store.KindDiscovery]; o != nil {
				idea = o
			}
			if d, _ := detail["discovery"].(map[string]any); d != nil && d["action"] != "NONE" {
				st.trades++
				if r, ok := settled(idea); ok {
					acc[k].IdeasSettled++
					acc[k].IdeasR += r
				}
			}
			if f := kinds[store.KindForced]; f != nil {
				if r, ok := settled(f); ok {
					acc[k].ForcedSettled++
					acc[k].ForcedR += r
				}
			}
			if g, _ := detail["grounding"].(map[string]any); g != nil {
				c, _ := g["price_claims"].(float64)
				u, _ := g["unverified"].(float64)
				st.claims += int(c)
				st.unverified += int(u)
			}
		}

		// Confirmation: compare the final decision with the discovery idea.
		if k, found := who[key+"|confirmation"]; found {
			if now := kinds[store.KindEnterNow]; now != nil {
				rn, okN := settled(now)
				rw, okW := settled(team)
				if team.PaperStatus == "missed" {
					rw, okW = 0, true // the wait kept it out: no trade
				}
				if okN && okW {
					acc[k].WaitPairs++
					acc[k].WaitValueR += rw - rn
				}
			}
			if o := kinds[store.KindDiscovery]; o != nil {
				rf, ok1 := settled(team)
				ro, ok2 := settled(o)
				if ok1 && ok2 {
					a := acc[k]
					a.SettledComparison++
					a.ValueR += rf - ro
					if verdicts[key] == "REJECT" && ro < 0 {
						a.CorrectRejectPct++ // count; turned into % below
					}
				}
			}
		}

		// Manager: managed R minus the unmanaged twin's R.
		if u := kinds[store.KindUnmanaged]; u != nil {
			rm, ok1 := settled(team)
			ru, ok2 := settled(u)
			if ok1 && ok2 {
				if k, found := who[key+"|manager"]; found {
					acc[k].ManagedVsNo++
					acc[k].ValueR += rm - ru
				}
			}
		}

		// Judges: this team's proposal as graded by each other team's judge.
		rj, _ := detail["round_judges"].(map[string]any)
		judges, _ := rj["judges"].(map[string]any)
		r, isSettled := settled(team)
		if !isSettled || team.Action == "NONE" || team.PaperStatus == "missed" {
			continue
		}
		for judgeTeam, raw := range judges {
			scores, _ := raw.([]any)
			for _, sc := range scores {
				m, _ := sc.(map[string]any)
				if m["label"] != team.Label {
					continue
				}
				g := 0.0
				for _, f := range []string{"groundedness", "logic", "risk_discipline", "consistency"} {
					v, _ := m[f].(float64)
					g += v / 4
				}
				if k, found := who[team.RoundID+"|"+judgeTeam+"|judge"]; found {
					judgeX[k] = append(judgeX[k], g)
					judgeY[k] = append(judgeY[k], r)
				}
			}
		}
	}

	out := make([]RoleStats, 0, len(acc))
	for k, a := range acc {
		if a.Calls > 0 {
			a.SchemaOKPct = round(100*float64(ok[k])/float64(a.Calls), 1)
			a.ErrorPct = round(100*float64(errs[k])/float64(a.Calls), 1)
			a.BudgetPct = round(100*float64(budget[k])/float64(a.Calls), 1)
			a.SecurityPct = round(100*float64(security[k])/float64(a.Calls), 1)
			a.CostPerCall = round(a.CostUSD/float64(a.Calls), 5)
			a.AvgReasonTok = round(float64(reason[k])/float64(a.Calls), 0)
		}
		a.CostUSD = round(a.CostUSD, 4)
		a.LatencyP50Ms, a.LatencyP95Ms, a.LatencyP99Ms = pct(lat[k], 0.5), pct(lat[k], 0.95), pct(lat[k], 0.99)
		if st := disc[k]; st != nil {
			if st.ideas > 0 {
				a.TradeRatePct = round(100*float64(st.trades)/float64(st.ideas), 1)
			}
			if st.claims > 0 {
				a.UnverifiedPctMax = round(100*float64(st.unverified)/float64(st.claims), 1)
			}
		}
		if a.Role == "confirmation" && a.Rejects > 0 {
			a.CorrectRejectPct = round(100*a.CorrectRejectPct/float64(a.Rejects), 1)
		}
		a.IdeasR, a.ValueR, a.ForcedR = round(a.IdeasR, 3), round(a.ValueR, 3), round(a.ForcedR, 3)
		a.WaitValueR = round(a.WaitValueR, 3)
		if xs := judgeX[k]; len(xs) > 0 {
			a.GradedSettled = len(xs)
			a.ScoreOutcomeCorr = pearson(xs, judgeY[k])
		}
		out = append(out, *a)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Role != out[j].Role {
			return out[i].Role < out[j].Role
		}
		return out[i].Team+out[i].Model+out[i].Effort < out[j].Team+out[j].Model+out[j].Effort
	})
	return out
}
