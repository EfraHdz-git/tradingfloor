package auto

import (
	"context"
	"sort"
	"time"

	"github.com/EfraHdz-git/tradingbud/internal/store"
)

// CostLine is AI spend for one group.
type CostLine struct {
	Key      string  `json:"key"`
	Calls    int     `json:"calls"`
	CostUSD  float64 `json:"cost_usd"`
	ArmorUSD float64 `json:"model_armor_usd"`
}

// CostReport is FinOps for the chat (spec §15).
type CostReport struct {
	Days             int             `json:"days"`
	TotalUSD         float64         `json:"total_ai_usd"`
	ArmorUSD         float64         `json:"model_armor_usd"`
	ByProvider       []CostLine      `json:"by_provider"`
	ByRole           []CostLine      `json:"by_role"`
	ByModel          []CostLine      `json:"by_model"`
	ByMarket         []CostLine      `json:"by_market"`
	Rounds           int             `json:"rounds"`
	CostPerRound     float64         `json:"cost_per_round_usd"`
	ClosedTrades     int             `json:"closed_team_trades"`
	CostPerClosed    float64         `json:"cost_per_closed_trade_usd"`
	LiveTrades       int             `json:"live_trades"`
	CostPerLiveTrade float64         `json:"cost_per_live_trade_usd"`
	MonthToDate      []ProviderSpend `json:"month_to_date"`
	Note             string          `json:"note"`
}

func addCost(m map[string]*CostLine, key string, d store.AgentDecision) {
	l := m[key]
	if l == nil {
		l = &CostLine{Key: key}
		m[key] = l
	}
	l.Calls++
	l.CostUSD += d.CostUSD
	l.ArmorUSD += d.ArmorCostUSD
}

func lines(m map[string]*CostLine) []CostLine {
	out := make([]CostLine, 0, len(m))
	for _, l := range m {
		l.CostUSD, l.ArmorUSD = round(l.CostUSD, 4), round(l.ArmorUSD, 5)
		out = append(out, *l)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CostUSD > out[j].CostUSD })
	return out
}

func (e *Engine) Costs(ctx context.Context, uid string, days int) (*CostReport, error) {
	since := e.now().Add(-time.Duration(days) * 24 * time.Hour)
	decs, err := e.Store.Decisions(ctx, uid, since, 1000000)
	if err != nil {
		return nil, err
	}
	rep := &CostReport{Days: days, Note: "Model Armor cost is an estimate at list price; its first 2M tokens a month are free. " +
		"Infrastructure (Cloud Run, Cloud SQL, BigQuery) is billed separately."}
	byP, byR, byM, byE := map[string]*CostLine{}, map[string]*CostLine{}, map[string]*CostLine{}, map[string]*CostLine{}
	for _, d := range decs {
		rep.TotalUSD += d.CostUSD
		rep.ArmorUSD += d.ArmorCostUSD
		addCost(byP, d.Provider, d)
		addCost(byR, d.Role, d)
		addCost(byM, d.Provider+"/"+d.Model+"@"+d.Effort, d)
		if d.Epic != "" {
			addCost(byE, d.Epic, d)
		}
	}
	rep.ByProvider, rep.ByRole, rep.ByModel, rep.ByMarket = lines(byP), lines(byR), lines(byM), lines(byE)
	rounds, _ := e.Store.Rounds(ctx, uid, since, "", 100000)
	rep.Rounds = len(rounds)
	for _, r := range rounds {
		if r.LiveDealID != "" {
			rep.LiveTrades++
		}
	}
	props, _ := e.Store.Proposals(ctx, store.ProposalFilter{UserID: uid, Kind: store.KindTeam, Since: since})
	for _, p := range props {
		if p.PaperStatus == "closed" {
			rep.ClosedTrades++
		}
	}
	total := rep.TotalUSD + rep.ArmorUSD
	if rep.Rounds > 0 {
		rep.CostPerRound = round(total/float64(rep.Rounds), 4)
	}
	if rep.ClosedTrades > 0 {
		rep.CostPerClosed = round(total/float64(rep.ClosedTrades), 4)
	}
	if rep.LiveTrades > 0 {
		rep.CostPerLiveTrade = round(total/float64(rep.LiveTrades), 4)
	}
	rep.TotalUSD, rep.ArmorUSD = round(rep.TotalUSD, 4), round(rep.ArmorUSD, 5)
	if st, err := e.Status(ctx, uid); err == nil {
		rep.MonthToDate = st.Spend
	}
	return rep, nil
}

// LatencyLine is p50/p95/p99 for one component.
type LatencyLine struct {
	Component string `json:"component"`
	Count     int    `json:"count"`
	P50Ms     int64  `json:"p50_ms"`
	P95Ms     int64  `json:"p95_ms"`
	P99Ms     int64  `json:"p99_ms"`
}

// LatencyReport measures each component (spec §14).
type LatencyReport struct {
	Days       int           `json:"days"`
	Components []LatencyLine `json:"components"`
	TimeoutPct float64       `json:"model_error_or_timeout_pct"`
}

func latencyLine(name string, xs []int64) LatencyLine {
	return LatencyLine{Component: name, Count: len(xs), P50Ms: pct(xs, 0.5), P95Ms: pct(xs, 0.95), P99Ms: pct(xs, 0.99)}
}

func (e *Engine) Latency(ctx context.Context, uid string, days int) (*LatencyReport, error) {
	since := e.now().Add(-time.Duration(days) * 24 * time.Hour)
	decs, err := e.Store.Decisions(ctx, uid, since, 1000000)
	if err != nil {
		return nil, err
	}
	rep := &LatencyReport{Days: days}
	model := map[string][]int64{}
	var armorIn, armorOut []int64
	errs := 0
	for _, d := range decs {
		model[d.Provider+"/"+d.Model] = append(model[d.Provider+"/"+d.Model], d.LatencyMs)
		if d.ArmorInMs > 0 {
			armorIn = append(armorIn, d.ArmorInMs)
		}
		if d.ArmorOutMs > 0 {
			armorOut = append(armorOut, d.ArmorOutMs)
		}
		if d.Status == "error" {
			errs++
		}
	}
	if len(decs) > 0 {
		rep.TimeoutPct = round(100*float64(errs)/float64(len(decs)), 1)
	}
	keys := make([]string, 0, len(model))
	for k := range model {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		rep.Components = append(rep.Components, latencyLine("model "+k, model[k]))
	}
	rep.Components = append(rep.Components, latencyLine("model armor input", armorIn), latencyLine("model armor output", armorOut))
	execs, _ := e.Store.Executions(ctx, uid, 1000)
	var broker []int64
	for _, x := range execs {
		if x.CreatedAt.After(since) && x.BrokerMs > 0 {
			broker = append(broker, x.BrokerMs)
		}
	}
	rep.Components = append(rep.Components, latencyLine("capital.com broker", broker))
	risk, _ := e.Store.RiskChecks(ctx, uid, since, false, 10000)
	var riskMs []int64
	for _, r := range risk {
		if us, ok := r["latency_us"].(int64); ok {
			riskMs = append(riskMs, us/1000)
		}
	}
	rep.Components = append(rep.Components, latencyLine("risk engine", riskMs))
	rounds, _ := e.Store.Rounds(ctx, uid, since, "", 100000)
	var roundMs, toExec []int64
	execAt := map[string]time.Time{}
	for _, x := range execs {
		if len(x.Key) > 6 && x.Key[:6] == "round:" {
			execAt[x.Key[6:]] = x.CreatedAt
		}
	}
	for _, r := range rounds {
		if r.Status == "decided" {
			roundMs = append(roundMs, r.UpdatedAt.Sub(r.CreatedAt).Milliseconds())
		}
		if t, ok := execAt[r.ID]; ok {
			toExec = append(toExec, t.Sub(r.CreatedAt).Milliseconds())
		}
	}
	rep.Components = append(rep.Components, latencyLine("round: trigger to decision", roundMs),
		latencyLine("trigger to execution", toExec))
	return rep, nil
}
