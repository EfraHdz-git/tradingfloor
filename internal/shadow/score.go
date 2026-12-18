package shadow

import (
	"context"
	"math"
	"math/rand"
	"sort"

	"github.com/EfraHdz-git/tradingbud/internal/store"
)

type ArmStats struct {
	Trades  int     `json:"trades"`
	Wins    int     `json:"wins"`
	WinRate float64 `json:"win_rate_pct"`
	MeanR   float64 `json:"mean_r"`
	TotalR  float64 `json:"total_r"`
	PF      float64 `json:"profit_factor"`
}

type Scorecard struct {
	Decisions        int                 `json:"decisions"`
	NoTrade          int                 `json:"no_trade_decisions"`
	Open             int                 `json:"open_simulated_trades"`
	Agent            ArmStats            `json:"agent"`
	Control          ArmStats            `json:"random_control"`
	ProbAgentBetter  float64             `json:"probability_agent_beats_control"`
	ByMarket         map[string]ArmStats `json:"agent_by_market"`
	CostUSD          float64             `json:"model_cost_usd_total"`
	CostThisMonthUSD float64             `json:"model_cost_usd_this_month"`
	Verdict          string              `json:"verdict"`
	Recent           []store.ShadowTrade `json:"recent_agent_decisions"`
	Rule             string              `json:"pass_rule"`
}

func stats(rs []float64) ArmStats {
	a := ArmStats{Trades: len(rs)}
	var win, loss float64
	for _, r := range rs {
		a.TotalR += r
		if r > 0 {
			a.Wins++
			win += r
		} else {
			loss -= r
		}
	}
	if a.Trades > 0 {
		a.MeanR = a.TotalR / float64(a.Trades)
		a.WinRate = math.Round(1000*float64(a.Wins)/float64(a.Trades)) / 10
	}
	if loss > 0 {
		a.PF = math.Round(100*win/loss) / 100
	}
	a.MeanR, a.TotalR = math.Round(a.MeanR*1000)/1000, math.Round(a.TotalR*100)/100
	return a
}

// probBetter is the bootstrap probability that the agent's mean R beats the
// control's on the paired trades.
func probBetter(pairs [][2]float64, rnd *rand.Rand) float64 {
	n := len(pairs)
	if n < 5 {
		return 0
	}
	better := 0
	const draws = 2000
	for d := 0; d < draws; d++ {
		var diff float64
		for i := 0; i < n; i++ {
			p := pairs[rnd.Intn(n)]
			diff += p[0] - p[1]
		}
		if diff > 0 {
			better++
		}
	}
	return math.Round(1000*float64(better)/draws) / 1000
}

func (t *Trader) Scorecard(ctx context.Context) (*Scorecard, error) {
	all, err := t.store.ShadowTrades(ctx, "", 5000)
	if err != nil {
		return nil, err
	}
	sc := &Scorecard{ByMarket: map[string]ArmStats{}, CostThisMonthUSD: math.Round(t.monthCost(ctx)*100) / 100,
		Rule: "Judged once at 100 agent trades: mean >= +0.10R after costs, positive in at least 3 of 5 markets, and >= 90% " +
			"probability of beating the random control. Simulated on live prices; no orders."}
	byID := map[string]store.ShadowTrade{}
	for _, s := range all {
		byID[s.ID] = s
	}
	var agent, control []float64
	var pairs [][2]float64
	perMarket := map[string][]float64{}
	var u Usage
	for _, s := range all {
		if s.Arm == "agent" {
			sc.Decisions++
			u.In += s.InTokens
			u.Out += s.OutTokens
			if s.Status == "none" {
				sc.NoTrade++
			}
			if len(sc.Recent) < 10 {
				sc.Recent = append(sc.Recent, s)
			}
		}
		if s.Status == "open" {
			sc.Open++
		}
		if s.Status != "closed" || s.R == nil {
			continue
		}
		if s.Arm == "agent" {
			agent = append(agent, *s.R)
			perMarket[s.Epic] = append(perMarket[s.Epic], *s.R)
			if tw, ok := byID[s.TwinID]; ok && tw.Status == "closed" && tw.R != nil {
				pairs = append(pairs, [2]float64{*s.R, *tw.R})
			}
		} else {
			control = append(control, *s.R)
		}
	}
	sc.CostUSD = math.Round(u.CostUSD()*100) / 100
	sc.Agent, sc.Control = stats(agent), stats(control)
	markets := make([]string, 0, len(perMarket))
	for m := range perMarket {
		markets = append(markets, m)
	}
	sort.Strings(markets)
	positive := 0
	for _, m := range markets {
		st := stats(perMarket[m])
		sc.ByMarket[m] = st
		if st.TotalR > 0 {
			positive++
		}
	}
	sc.ProbAgentBetter = probBetter(pairs, t.rnd)
	if sc.Agent.Trades < 100 {
		sc.Verdict = "In progress: " + itoa(sc.Agent.Trades) + " of 100 agent trades closed. Early numbers are noise."
		return sc, nil
	}
	// The verdict is fixed on the first 100 closed agent trades, as registered.
	first := firstClosed(all, 100)
	var fr []float64
	var fp [][2]float64
	fm := map[string]float64{}
	for _, s := range first {
		fr = append(fr, *s.R)
		fm[s.Epic] += *s.R
		if tw, ok := byID[s.TwinID]; ok && tw.Status == "closed" && tw.R != nil {
			fp = append(fp, [2]float64{*s.R, *tw.R})
		}
	}
	pos := 0
	for _, v := range fm {
		if v > 0 {
			pos++
		}
	}
	fs, prob := stats(fr), probBetter(fp, rand.New(rand.NewSource(17)))
	if fs.MeanR >= 0.10 && pos >= 3 && prob >= 0.90 {
		sc.Verdict = "PASS on the first 100 agent trades: the agent beat costs and the random control under the pre-registered rule."
	} else {
		sc.Verdict = "FAIL on the first 100 agent trades: it did not meet the pre-registered rule; its reasoning showed no edge after costs."
	}
	return sc, nil
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	s := ""
	for n > 0 {
		s = string(rune('0'+n%10)) + s
		n /= 10
	}
	return s
}

func firstClosed(all []store.ShadowTrade, n int) []store.ShadowTrade {
	var c []store.ShadowTrade
	for _, s := range all {
		if s.Arm == "agent" && s.Status == "closed" && s.R != nil && s.ClosedAt != nil {
			c = append(c, s)
		}
	}
	sort.Slice(c, func(i, j int) bool { return c[i].ClosedAt.Before(*c[j].ClosedAt) })
	if len(c) > n {
		c = c[:n]
	}
	return c
}
