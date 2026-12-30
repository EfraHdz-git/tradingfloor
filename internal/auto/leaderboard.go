package auto

import (
	"context"
	"encoding/json"
	"math"
	"sort"

	"github.com/EfraHdz-git/tradingbud/internal/store"
)

// ChampionMinTrades is how many closed paper trades a team needs before it
// can be champion: the champion is the team whose ideas made the most money,
// and only while that money is positive. Until a team qualifies there is no
// champion.
const ChampionMinTrades = 30

type TeamStats struct {
	Team          string  `json:"team"`
	Proposals     int     `json:"proposals"`
	ValidPct      float64 `json:"valid_answer_pct"`
	TradeIdeas    int     `json:"trade_ideas"`
	Missed        int     `json:"missed_entries"`
	Open          int     `json:"open_paper"`
	Closed        int     `json:"closed_paper"`
	TotalR        float64 `json:"total_r"`
	AvgR          float64 `json:"avg_r"`
	WinRatePct    float64 `json:"win_rate_pct"`
	ProfitFactor  float64 `json:"profit_factor"`
	MaxDrawdownR  float64 `json:"max_drawdown_r"`
	AvgJudge      float64 `json:"avg_judge_score"`
	RoundsWon     int     `json:"rounds_won"`
	LiveTrades    int     `json:"live_trades"`
	LiveR         float64 `json:"live_total_r"`
	ExecutionGapR float64 `json:"avg_live_minus_paper_r"` // execution cost of the same decision
	CostUSD       float64 `json:"cost_usd"`
	CostPerIdea   float64 `json:"cost_per_proposal_usd"`
	LatencyP50Ms  int64   `json:"latency_p50_ms"`
	LatencyP95Ms  int64   `json:"latency_p95_ms"`
	// Abstentions: rounds where the team chose not to trade while others did.
	// Their value is the loss avoided (minus the average R of the trades the
	// others took that round): positive when staying out was right.
	Abstentions      int     `json:"abstentions"`
	AbstentionValueR float64 `json:"abstention_value_r"`
	DecisionR        float64 `json:"decision_r"` // total R plus abstention value
	// Forced setups: what the team would have traded on the rounds it said
	// NONE (paper only). Skill = their R; selectivity = AvgR minus ForcedAvgR
	// (positive: it stays out of the worse trades).
	ForcedClosed int     `json:"forced_closed,omitempty"`
	ForcedTotalR float64 `json:"forced_total_r,omitempty"`
	ForcedAvgR   float64 `json:"forced_avg_r,omitempty"`
}

// CommitteeStats measures whether the committee's picks beat the alternatives,
// over rounds whose paper trades have all finished.
type CommitteeStats struct {
	Rounds        int     `json:"settled_rounds"`
	Picks         int     `json:"picks"`
	CommitteeR    float64 `json:"committee_r"`        // R of its picks (no pick = 0)
	RandomPickR   float64 `json:"random_pick_r"`      // expected R picking any option, none included, at random
	ChampionR     float64 `json:"follow_champion_r"`  // always taking the seed/historical champion's proposal
	BestTeamR     float64 `json:"best_single_team_r"` // the best team on its own
	BeatsRandom   bool    `json:"beats_random"`
	BeatsChampion bool    `json:"beats_following_champion"`
	// Panel: every provider's committee on the same settled rounds (the
	// deciding one rotates; the others are shadows).
	Panel []PanelStats `json:"panel,omitempty"`
}

// PanelStats is one committee's record, whether or not its pick counted.
type PanelStats struct {
	Provider string  `json:"provider"`
	Model    string  `json:"model"`
	Rounds   int     `json:"settled_rounds"`
	Decided  int     `json:"rounds_it_decided"`
	PickR    float64 `json:"picks_r"`
	NoTrade  int     `json:"no_trade_picks"`
}

type Leaderboard struct {
	Season       int            `json:"season"`
	Seed         string         `json:"seed_champion"`
	Champion     string         `json:"historical_champion"`
	ChampionRule string         `json:"champion_rule"`
	Teams        []TeamStats    `json:"teams"`
	Committee    CommitteeStats `json:"committee"`
	Rounds       int            `json:"rounds"`
	CostUSD      float64        `json:"cost_usd"`
	// Baselines are non-AI contenders on the same rounds (screener rule, coin flip).
	Baselines []BaselineStats `json:"baselines"`
	// Roles break results down by agent role and model: the best discovery
	// model may not be the best confirmation or manager model.
	Roles []RoleStats `json:"roles"`
	// Evaluations are mean rubric scores (1-5) per team from cross-provider evaluators.
	Evaluations map[string]map[string]float64 `json:"evaluations,omitempty"`
	Evaluated   map[string]int                `json:"evaluated_decisions,omitempty"`
	// RuleStudy: the simple rule as a shadow contender, and its AI-checked and AI-managed versions.
	RuleStudy *RuleStudy `json:"rule_study,omitempty"`
}

// BaselineStats are a baseline's paper results.
type BaselineStats struct {
	Name         string  `json:"name"`
	Trades       int     `json:"trades"`
	Closed       int     `json:"closed"`
	TotalR       float64 `json:"total_r"`
	AvgR         float64 `json:"avg_r"`
	WinRatePct   float64 `json:"win_rate_pct"`
	ProfitFactor float64 `json:"profit_factor"`
	MaxDrawdownR float64 `json:"max_drawdown_r"`
}

// rStats summarizes a sequence of R results.
func rStats(rs []float64) (total, avg, winPct, pf, dd float64) {
	var wins int
	var gross, loss, peak, cum float64
	for _, r := range rs {
		total += r
		if r > 0 {
			wins++
			gross += r
		} else {
			loss -= r
		}
		cum += r
		peak = math.Max(peak, cum)
		dd = math.Max(dd, peak-cum)
	}
	if len(rs) > 0 {
		avg, winPct = total/float64(len(rs)), 100*float64(wins)/float64(len(rs))
	}
	if loss > 0 {
		pf = gross / loss
	}
	return round(total, 3), round(avg, 3), round(winPct, 1), round(pf, 2), round(dd, 3)
}

func baselineStats(base []*store.Proposal) []BaselineStats {
	by := map[string]*BaselineStats{}
	rs := map[string][]float64{}
	var names []string
	for _, p := range base {
		b := by[p.Team]
		if b == nil {
			b = &BaselineStats{Name: p.Team}
			by[p.Team] = b
			names = append(names, p.Team)
		}
		if p.PaperStatus != "missed" && p.PaperStatus != "none" {
			b.Trades++
		}
		if p.PaperStatus == "closed" && p.R != nil {
			b.Closed++
			rs[p.Team] = append(rs[p.Team], *p.R)
		}
	}
	sort.Strings(names)
	out := make([]BaselineStats, 0, len(names))
	for _, n := range names {
		b := *by[n]
		b.TotalR, b.AvgR, b.WinRatePct, b.ProfitFactor, b.MaxDrawdownR = rStats(rs[n])
		out = append(out, b)
	}
	return out
}

func pct(xs []int64, q float64) int64 {
	if len(xs) == 0 {
		return 0
	}
	s := append([]int64{}, xs...)
	sort.Slice(s, func(i, j int) bool { return s[i] < s[j] })
	return s[int(math.Min(float64(len(s)-1), math.Floor(q*float64(len(s)))))]
}

// rOf is a proposal's paper result, 0 for no trade or a missed entry; ok is
// false while it is still open.
func rOf(p *store.Proposal) (float64, bool) {
	switch {
	case p.Action == "NONE" || p.PaperStatus == "missed" || p.PaperStatus == "none":
		return 0, true
	case p.PaperStatus == "closed" && p.R != nil:
		return *p.R, true
	}
	return 0, false
}

// Board computes the season's leaderboard.
func (e *Engine) Board(ctx context.Context, uid string, s Season) (*Leaderboard, error) {
	all, err := e.Store.Proposals(ctx, store.ProposalFilter{UserID: uid, Season: s.Number})
	if err != nil {
		return nil, err
	}
	var props, base []*store.Proposal
	forcedN, forcedR := map[string]int{}, map[string]float64{}
	for _, p := range all {
		switch p.Kind {
		case store.KindTeam, "":
			props = append(props, p)
		case store.KindRule, store.KindRandom:
			base = append(base, p)
		case store.KindForced:
			if p.PaperStatus == "closed" && p.R != nil {
				forcedN[p.Team]++
				forcedR[p.Team] += *p.R
			}
		}
	}
	allRounds, err := e.Store.Rounds(ctx, uid, s.StartedAt.Add(-1), "", 100000)
	if err != nil {
		return nil, err
	}
	var rounds []*store.Round
	for _, r := range allRounds {
		if r.Trigger != TriggerStrategy { // the strategy league's records are not rounds
			rounds = append(rounds, r)
		}
	}
	lb := &Leaderboard{Season: s.Number, Seed: s.Seed, Rounds: len(rounds),
		ChampionRule: "the team whose ideas made the most money on paper, once it has 30 closed paper trades and only while that money is positive; none until a team qualifies"}
	roundByID := map[string]*store.Round{}
	for _, r := range rounds {
		roundByID[r.ID] = r
		lb.CostUSD += r.CostUSD
	}
	type acc struct {
		TeamStats
		valid, judged int
		judge         float64
		lat           []int64
		rs            []float64
		gaps          []float64
	}
	byTeam := map[string]*acc{}
	var order []string
	byRound := map[string][]*store.Proposal{}
	for _, p := range props {
		a := byTeam[p.Team]
		if a == nil {
			a = &acc{TeamStats: TeamStats{Team: p.Team}}
			byTeam[p.Team] = a
			order = append(order, p.Team)
		}
		byRound[p.RoundID] = append(byRound[p.RoundID], p)
		a.Proposals++
		a.CostUSD += p.CostUSD
		a.lat = append(a.lat, p.LatencyMs)
		if p.Valid {
			a.valid++
		}
		if p.JudgeScore != nil {
			a.judge += *p.JudgeScore
			a.judged++
		}
		if p.Action != "NONE" {
			a.TradeIdeas++
		}
		switch p.PaperStatus {
		case "missed":
			a.Missed++
		case "open":
			a.Open++
		case "closed":
			if p.R != nil {
				a.Closed++
				a.rs = append(a.rs, *p.R)
			}
		}
		if p.Winner {
			a.RoundsWon++
			if r := roundByID[p.RoundID]; r != nil && r.LiveR != nil {
				a.LiveTrades++
				a.LiveR += *r.LiveR
				if p.R != nil {
					a.gaps = append(a.gaps, *r.LiveR-*p.R)
				}
			}
		}
	}
	var champ string
	var champR float64 // the champion's money
	moneyOf := map[string]float64{}
	for _, p := range props {
		if m, ok := Money(p); ok {
			moneyOf[p.Team] += m
		}
	}
	for _, name := range order {
		a := byTeam[name]
		t := a.TeamStats
		if t.Proposals > 0 {
			t.ValidPct = round(100*float64(a.valid)/float64(t.Proposals), 1)
			t.CostPerIdea = round(t.CostUSD/float64(t.Proposals), 4)
		}
		if a.judged > 0 {
			t.AvgJudge = round(a.judge/float64(a.judged), 2)
		}
		var wins int
		var gross, loss, peak, cum float64
		for _, r := range a.rs {
			t.TotalR += r
			if r > 0 {
				wins++
				gross += r
			} else {
				loss -= r
			}
			cum += r
			peak = math.Max(peak, cum)
			t.MaxDrawdownR = math.Max(t.MaxDrawdownR, peak-cum)
		}
		if len(a.rs) > 0 {
			t.AvgR = round(t.TotalR/float64(len(a.rs)), 3)
			t.WinRatePct = round(100*float64(wins)/float64(len(a.rs)), 1)
		}
		if loss > 0 {
			t.ProfitFactor = round(gross/loss, 2)
		}
		if len(a.gaps) > 0 {
			var g float64
			for _, x := range a.gaps {
				g += x
			}
			t.ExecutionGapR = round(g/float64(len(a.gaps)), 3)
		}
		t.TotalR, t.MaxDrawdownR, t.LiveR = round(t.TotalR, 3), round(t.MaxDrawdownR, 3), round(t.LiveR, 3)
		t.CostUSD = round(t.CostUSD, 4)
		t.LatencyP50Ms, t.LatencyP95Ms = pct(a.lat, 0.5), pct(a.lat, 0.95)
		// The champion is the team whose ideas made the most money (paper, at
		// the size the system would have traded), once it has enough trades.
		if m := moneyOf[t.Team]; t.Closed >= ChampionMinTrades && m > 0 && (champ == "" || m > champR) {
			champ, champR = t.Team, m
		}
		lb.Teams = append(lb.Teams, t)
	}
	sort.Slice(lb.Teams, func(i, j int) bool { return lb.Teams[i].TotalR > lb.Teams[j].TotalR })
	lb.Champion = champ
	// "Follow the champion" compares the committee with always taking one
	// team's idea: the champion's, or the seed's while there is none.
	follow := champ
	if follow == "" {
		follow = s.Seed
	}
	lb.Baselines = baselineStats(base)
	lb.RuleStudy = ruleStudyStats(all, rounds)
	lb.Roles = e.roleStats(ctx, uid, s, all)
	lb.Evaluations, lb.Evaluated, _ = e.Store.EvaluationAverages(ctx, uid, s.StartedAt)

	// Judge the judge, on settled rounds only.
	c := &lb.Committee
	teamR := map[string]float64{}
	for _, r := range rounds {
		ps := byRound[r.ID]
		if r.Status != "decided" || len(ps) == 0 {
			continue
		}
		settled := true
		var opts []float64
		var pick, champPick float64
		for _, p := range ps {
			v, ok := rOf(p)
			if !ok {
				settled = false
				break
			}
			if p.Action != "NONE" && p.PaperStatus != "missed" {
				opts = append(opts, v)
			}
			// the committee's pick; when the simple rule won (paper only), the
			// AI proposal it ranked best without the rule
			if p.Winner || aiOnlyPick(p) {
				pick = v
			}
			if p.Team == follow {
				champPick = v
			}
		}
		if !settled {
			continue
		}
		c.Rounds++
		if r.WinnerTeam != "" && r.WinnerTeam != BaselineRule {
			c.Picks++
		}
		c.CommitteeR += pick
		c.ChampionR += champPick
		var sum float64
		for _, v := range opts {
			sum += v
		}
		c.RandomPickR += sum / float64(len(opts)+1) // "no trade" is an option too
		for _, p := range ps {
			v, _ := rOf(p)
			teamR[p.Team] += v
		}
	}
	// Abstention value and every committee's picks, on settled rounds.
	abst := map[string]float64{}
	abstN := map[string]int{}
	panel := map[string]*PanelStats{}
	var panelOrder []string
	for _, r := range rounds {
		ps := byRound[r.ID]
		if r.Status != "decided" || len(ps) == 0 {
			continue
		}
		settled := true
		var traded []float64
		byLabel := map[string]*store.Proposal{}
		for _, p := range ps {
			byLabel[p.Label] = p
			v, ok := rOf(p)
			if !ok {
				settled = false
				break
			}
			if p.Action != "NONE" && p.PaperStatus == "closed" {
				traded = append(traded, v)
			}
		}
		if !settled {
			continue
		}
		if len(traded) > 0 {
			var sum float64
			for _, v := range traded {
				sum += v
			}
			for _, p := range ps {
				if p.Action == "NONE" && p.Valid {
					abst[p.Team] += -sum / float64(len(traded))
					abstN[p.Team]++
				}
			}
		}
		var cj struct {
			Panel []struct {
				Route struct {
					Provider string `json:"provider"`
					Model    string `json:"model"`
				} `json:"route"`
				Winner  string `json:"winner"`
				Decides bool   `json:"decides"`
				Error   string `json:"error"`
			} `json:"panel"`
		}
		if json.Unmarshal(r.Committee, &cj) != nil {
			continue
		}
		for _, pk := range cj.Panel {
			if pk.Error != "" {
				continue
			}
			ps := panel[pk.Route.Provider]
			if ps == nil {
				ps = &PanelStats{Provider: pk.Route.Provider, Model: pk.Route.Model}
				panel[pk.Route.Provider] = ps
				panelOrder = append(panelOrder, pk.Route.Provider)
			}
			ps.Rounds++
			if pk.Decides {
				ps.Decided++
			}
			if p := byLabel[pk.Winner]; p != nil {
				v, _ := rOf(p)
				ps.PickR += v
				if p.Action == "NONE" {
					ps.NoTrade++
				}
			} else {
				ps.NoTrade++
			}
		}
	}
	for i := range lb.Teams {
		t := &lb.Teams[i]
		t.Abstentions, t.AbstentionValueR = abstN[t.Team], round(abst[t.Team], 3)
		t.DecisionR = round(t.TotalR+t.AbstentionValueR, 3)
		if n := forcedN[t.Team]; n > 0 {
			t.ForcedClosed, t.ForcedTotalR, t.ForcedAvgR = n, round(forcedR[t.Team], 3), round(forcedR[t.Team]/float64(n), 3)
		}
	}
	for _, k := range panelOrder {
		ps := *panel[k]
		ps.PickR = round(ps.PickR, 3)
		c.Panel = append(c.Panel, ps)
	}
	first := true
	for _, v := range teamR {
		if first || v > c.BestTeamR {
			c.BestTeamR, first = v, false
		}
	}
	c.CommitteeR, c.RandomPickR, c.ChampionR, c.BestTeamR = round(c.CommitteeR, 3), round(c.RandomPickR, 3),
		round(c.ChampionR, 3), round(c.BestTeamR, 3)
	c.BeatsRandom, c.BeatsChampion = c.Rounds > 0 && c.CommitteeR > c.RandomPickR, c.Rounds > 0 && c.CommitteeR > c.ChampionR
	lb.CostUSD = round(lb.CostUSD, 4)
	return lb, nil
}

// champion is the historical champion (for committee ties).
func (e *Engine) champion(ctx context.Context, uid string, s Season) string {
	lb, err := e.Board(ctx, uid, s)
	if err != nil {
		return "" // no tie-break rather than a guess
	}
	return lb.Champion
}

// aiOnlyPick: the AI proposal the committee would have picked had the
// simple rule not been in the round.
func aiOnlyPick(p *store.Proposal) bool {
	var d struct {
		Pick bool `json:"ai_only_pick"`
	}
	_ = json.Unmarshal(p.Detail, &d)
	return d.Pick
}
