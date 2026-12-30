package auto

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"time"

	"github.com/EfraHdz-git/tradingbud/internal/ai"
	"github.com/EfraHdz-git/tradingbud/internal/store"
)

// The money scorecard: each team in plain money, no trading terms. A team's
// ideas are paper trades, so their money is "what it would have made or lost
// if its ideas had been real", at the size the Risk Engine would have used;
// the committee's picks that went live also have real money.

// TeamMoney is one team's card.
type TeamMoney struct {
	Team    string  `json:"team"`
	Kind    string  `json:"kind"` // team, chatgpt or benchmark (no AI)
	Week    float64 `json:"week"` // would-be money, last 7 days
	Month   float64 `json:"month"`
	Total   float64 `json:"total"`
	Settled int     `json:"settled"` // ideas with a result
	Won     int     `json:"won"`
	Open    int     `json:"open"`
	Picked  int     `json:"picked"` // rounds the committee chose this team
	// Settled paper trades in R (every card; the strategy league is scored this way).
	RTrades    int       `json:"r_trades,omitempty"`
	RWon       int       `json:"r_won,omitempty"`
	TotalR     float64   `json:"total_r,omitempty"`
	RealMoney  float64   `json:"real_money,omitempty"` // live trades' realized money (owner only)
	RealTrades int       `json:"real_trades,omitempty"`
	RealWon    int       `json:"real_won,omitempty"`
	RealOpen   int       `json:"real_open,omitempty"`
	RealCurve  []float64 `json:"real_curve,omitempty"` // cumulative realized money per day, last 30 days
	Champion   bool      `json:"champion,omitempty"`
	Curve      []float64 `json:"curve"`            // cumulative would-be money per day, last 30 days
	Agents     []Agent   `json:"agents,omitempty"` // the team's roles now, with what each has added
}

// Agent is one role of a team: the model that plays it now and the evidence
// of what it adds (from the season's per-role results).
type Agent struct {
	Role     string   `json:"role"` // discovery, confirmation, judge, manager
	Provider string   `json:"provider"`
	Model    string   `json:"model"`
	Effort   string   `json:"effort"`
	Calls    int      `json:"calls"`
	CostUSD  float64  `json:"cost_usd"`
	Measure  string   `json:"measure"`         // what Value is
	Value    *float64 `json:"value,omitempty"` // in Unit
	Unit     string   `json:"unit"`            // "R" or "corr"
	Sample   int      `json:"sample"`          // settled cases behind Value
	Detail   string   `json:"detail,omitempty"`
	Note     string   `json:"note,omitempty"` // why there is no value yet
}

// agentsOf matches a team's current routes with their role results.
func agentsOf(t Team, roles []RoleStats) []Agent {
	find := func(role string, r ai.Route) *RoleStats {
		var loose *RoleStats
		for i := range roles {
			x := &roles[i]
			if x.Team != t.Name || x.Role != role || x.Model != r.Model {
				continue
			}
			if x.Effort == r.Effort {
				return x
			}
			loose = x
		}
		return loose
	}
	fp := func(v float64) *float64 { return &v }
	var out []Agent
	for _, rr := range []struct {
		role string
		r    ai.Route
	}{{"discovery", t.Discovery}, {"confirmation", t.Confirmation}, {"judge", t.Judge}, {"manager", t.Manager}} {
		a := Agent{Role: rr.role, Provider: rr.r.Provider, Model: rr.r.Model, Effort: rr.r.Effort, Unit: "R"}
		x := find(rr.role, rr.r)
		switch rr.role {
		case "discovery":
			a.Measure = "its own ideas, before confirmation"
		case "confirmation":
			a.Measure = "added by its confirmations, changes and rejections"
		case "judge":
			a.Measure, a.Unit = "how well its grades predicted results", "corr"
		case "manager":
			a.Measure = "added by managing, against leaving trades alone"
		}
		if x != nil {
			a.Calls, a.CostUSD = x.Calls, round(x.CostUSD, 4)
			switch rr.role {
			case "discovery":
				a.Sample = x.IdeasSettled
				a.Detail = fmt.Sprintf("proposes a trade in %.0f%% of rounds", x.TradeRatePct)
				switch {
				case x.IdeasSettled > 0:
					a.Value = fp(x.IdeasR)
				case x.ForcedSettled > 0:
					// It said "no trade": measure the trade it would have taken.
					a.Value, a.Sample = fp(x.ForcedR), x.ForcedSettled
					a.Measure = "the trades it would have taken when it said no trade (forced setups)"
					a.Detail += "; shown: its forced setups"
				}
			case "confirmation":
				// its changes and rejections, plus its waits against entering at once
				a.Sample = x.SettledComparison + x.WaitPairs
				if a.Sample > 0 {
					a.Value = fp(round(x.ValueR+x.WaitValueR, 3))
				}
				a.Detail = verdictMix(*x)
			case "judge":
				a.Sample, a.Value = x.GradedSettled, x.ScoreOutcomeCorr
			case "manager":
				a.Sample = x.ManagedVsNo
				if x.ManagedVsNo > 0 {
					a.Value = fp(x.ValueR)
				}
				a.Detail = fmt.Sprintf("%d reviews, %d stop moves, %d closes", x.Reviews, x.StopMoves, x.Closes)
			}
		}
		if a.Value == nil {
			a.Note = agentNote(rr.role, a, x)
		}
		out = append(out, a)
	}
	return out
}

// verdictMix is a confirmer's answers, e.g. "5 confirmed, 2 adjusted, 1 waited".
func verdictMix(x RoleStats) string {
	s := fmt.Sprintf("%d confirmed, %d adjusted, %d rejected", x.Confirms, x.Adjusts, x.Rejects)
	if x.Waits > 0 {
		s += fmt.Sprintf(", %d waited for the entry", x.Waits)
	}
	if x.WaitPairs > 0 {
		s += fmt.Sprintf("; waiting %+.2fR against entering at once (%d settled)", x.WaitValueR, x.WaitPairs)
	}
	return s
}

// agentNote says why an agent has no measured value yet.
func agentNote(role string, a Agent, x *RoleStats) string {
	if x == nil || a.Calls == 0 {
		switch role {
		case "confirmation":
			return "nothing to confirm yet: its team proposed no trades"
		case "manager":
			return "nothing to manage yet: its team has no trades"
		}
		return "no calls yet this season"
	}
	switch role {
	case "discovery":
		return "it proposed no trades that settled"
	case "confirmation":
		if x.Confirms+x.Adjusts+x.Rejects+x.Waits == 0 {
			return fmt.Sprintf("no verdicts recorded from its %d calls yet (failed or unusable answers)", a.Calls)
		}
		if x.Waits > 0 && x.Confirms+x.Adjusts+x.Rejects == 0 {
			return fmt.Sprintf("it answered WAIT on all %d ideas; their \"enter now\" copies have not settled yet", x.Waits)
		}
		if x.Adjusts+x.Rejects == 0 {
			return fmt.Sprintf("it confirmed all %d ideas unchanged, so there is no difference to measure", x.Confirms)
		}
		return "the trades it changed have not settled yet"
	case "judge":
		return fmt.Sprintf("%d graded trades settled; at least 3 with different results are needed", a.Sample)
	case "manager":
		return "none of the trades it managed has settled against its unmanaged twin yet"
	}
	return ""
}

// Scorecard is every team's card.
type Scorecard struct {
	Currency  string      `json:"currency"`
	Teams     []TeamMoney `json:"teams"`
	Rounds    int         `json:"rounds"`
	Since     time.Time   `json:"since"`
	UpdatedAt time.Time   `json:"updated_at"`
	// The committee's picks as paper trades: what following the committee
	// would have made or lost.
	CommitteeMoney   float64 `json:"committee_money"`
	CommitteeSettled int     `json:"committee_settled"`
	CommitteeWon     int     `json:"committee_won"`
	// RuleOnly: only the simple rule (and ChatGPT) trade; the stopped AI
	// teams are hidden from the standings.
	RuleOnly bool `json:"rule_only,omitempty"`
	// ExitVariants compare the rule's own exits with its exit variants, on
	// the rounds that have variants.
	ExitVariants []VariantRow `json:"exit_variants,omitempty"`
}

// Scorecard builds the money cards. With owner false, real money is left out
// (the public version).
func (e *Engine) Scorecard(ctx context.Context, owner bool) (*Scorecard, error) {
	uid, _, err := e.owner(ctx)
	if err != nil {
		return nil, err
	}
	now := e.now().UTC()
	// This season's standings: a new season starts from zero.
	var season Season
	_, _ = e.Store.Setting(ctx, uid, "autopilot_season", &season)
	all, err := e.Store.Proposals(ctx, store.ProposalFilter{UserID: uid, Season: season.Number})
	if err != nil {
		return nil, err
	}
	sc := &Scorecard{Currency: "MXN", UpdatedAt: now}
	cards := map[string]*TeamMoney{}
	card := func(team, kind string) *TeamMoney {
		c := cards[team]
		if c == nil {
			c = &TeamMoney{Team: team, Kind: kind}
			cards[team] = c
		}
		return c
	}
	const days = 30
	daily := map[string][]float64{}
	start := now.Truncate(24*time.Hour).AddDate(0, 0, -(days - 1))
	for _, p := range all {
		kind := ""
		switch p.Kind {
		case store.KindTeam, "":
			kind = "team"
			if p.Team == ChatGPTTeam {
				kind = "chatgpt"
			}
		case store.KindRule, store.KindRandom:
			kind = "benchmark"
		case store.KindRuleConfirmed, store.KindRuleManaged:
			kind = "benchmark" // the rule's AI-checked and AI-managed versions
		case store.KindStrategy:
			kind = "strategy" // the paper-only strategy league
		default:
			continue
		}
		if sc.Since.IsZero() || p.CreatedAt.Before(sc.Since) {
			sc.Since = p.CreatedAt
		}
		team := p.Team
		switch p.Kind {
		case store.KindRuleConfirmed:
			team = BaselineRule + "+check"
		case store.KindRuleManaged:
			team = BaselineRule + "+manager"
		}
		c := card(team, kind)
		if p.Winner {
			c.Picked++
		}
		if p.PaperStatus == "open" || p.PaperStatus == "waiting" {
			c.Open++
		}
		if p.PaperStatus == "closed" && p.R != nil {
			c.RTrades++
			c.TotalR += *p.R
			if *p.R > 0 {
				c.RWon++
			}
		}
		m, ok := Money(p)
		if !ok {
			continue
		}
		var d struct {
			Ccy string `json:"account_currency"`
		}
		if json.Unmarshal(p.Detail, &d) == nil && d.Ccy != "" {
			sc.Currency = d.Ccy
		}
		at := p.CreatedAt
		if p.ClosedAt != nil {
			at = *p.ClosedAt
		}
		c.Settled++
		if m > 0 {
			c.Won++
		}
		if p.Winner {
			sc.CommitteeMoney += m
			sc.CommitteeSettled++
			if m > 0 {
				sc.CommitteeWon++
			}
		}
		c.Total += m
		if now.Sub(at) <= 7*24*time.Hour {
			c.Week += m
		}
		if now.Sub(at) <= 30*24*time.Hour {
			c.Month += m
		}
		if daily[p.Team] == nil {
			daily[p.Team] = make([]float64, days)
		}
		if i := int(at.Sub(start) / (24 * time.Hour)); i >= 0 && i < days {
			daily[p.Team][i] += m
		}
	}
	all2, err := e.Store.Rounds(ctx, uid, time.Time{}, "", 100000)
	if err != nil {
		return nil, err
	}
	var rounds []*store.Round
	for _, r := range all2 {
		if r.Trigger == TriggerStrategy {
			continue // the strategy league's records are not rounds
		}
		if season.Number == 0 || r.Season == season.Number {
			rounds = append(rounds, r)
		}
	}
	sc.Rounds = len(rounds)
	realDaily := map[string][]float64{}
	if owner {
		for _, r := range rounds {
			c := cards[r.WinnerTeam]
			if c == nil {
				continue
			}
			if r.LiveStatus == "open" {
				c.RealOpen++
			}
			if r.LivePnL == nil {
				continue
			}
			c.RealMoney += *r.LivePnL
			c.RealTrades++
			if *r.LivePnL > 0 {
				c.RealWon++
			}
			at := r.CreatedAt
			if r.LiveClosedAt != nil {
				at = *r.LiveClosedAt
			}
			if realDaily[r.WinnerTeam] == nil {
				realDaily[r.WinnerTeam] = make([]float64, days)
			}
			if i := int(at.Sub(start) / (24 * time.Hour)); i >= 0 && i < days {
				realDaily[r.WinnerTeam][i] += *r.LivePnL
			}
		}
	}
	if lb, err := e.Leaderboard(ctx, uid); err == nil && lb != nil {
		if c := cards[lb.Champion]; c != nil {
			c.Champion = true
		}
	}
	for team, c := range cards {
		cum := 0.0
		c.Curve = make([]float64, days)
		for i, v := range daily[team] {
			cum += v
			c.Curve[i] = round(cum, 2)
		}
		if rd := realDaily[team]; rd != nil {
			cum, c.RealCurve = 0, make([]float64, days)
			for i, v := range rd {
				cum += v
				c.RealCurve[i] = round(cum, 2)
			}
		}
		c.Week, c.Month, c.Total, c.RealMoney = round(c.Week, 2), round(c.Month, 2), round(c.Total, 2), round(c.RealMoney, 2)
		c.TotalR = round(c.TotalR, 3)
		sc.Teams = append(sc.Teams, *c)
	}
	sc.CommitteeMoney = round(sc.CommitteeMoney, 2)
	// Each team's agents (not the retired teams: they no longer play).
	var roles []RoleStats
	if lb, err := e.Board(ctx, uid, season); err == nil {
		roles = lb.Roles
	}
	lineup := map[string]Team{}
	for _, t := range loadLineup(ctx, e.Store, uid).Teams { // the playing teams
		lineup[t.Name] = t
	}
	l := loadLineup(ctx, e.Store, uid)
	sc.RuleOnly = l.RuleOnly()
	sc.ExitVariants = exitVariantRows(all)
	for i := range sc.Teams {
		if t, ok := lineup[sc.Teams[i].Team]; ok {
			sc.Teams[i].Agents = agentsOf(t, roles)
		} else if sc.Teams[i].Team == ChatGPTTeam {
			sc.Teams[i].Agents = chatgptAgents(l, roles)
		}
	}
	order := map[string]int{"team": 0, "chatgpt": 1, "benchmark": 2, "strategy": 3}
	sort.Slice(sc.Teams, func(i, j int) bool {
		a, b := sc.Teams[i], sc.Teams[j]
		if order[a.Kind] != order[b.Kind] {
			return order[a.Kind] < order[b.Kind]
		}
		return a.Total > b.Total
	})
	return sc, nil
}

// BackfillPaperRisk records the would-be risk of paper trades opened before
// risk was recorded, using today's balance and exchange rates (an
// approximation for those early trades). It returns how many it updated.
func (e *Engine) BackfillPaperRisk(ctx context.Context) (int, error) {
	uid, b, err := e.owner(ctx)
	if err != nil {
		return 0, err
	}
	pol, err := loadPolicy(ctx, e.Store, uid)
	if err != nil {
		return 0, err
	}
	all, err := e.Store.Proposals(ctx, store.ProposalFilter{UserID: uid})
	if err != nil {
		return 0, err
	}
	bases := map[string]*riskBasis{}
	n := 0
	for _, p := range all {
		if p.Action == "NONE" || p.PaperStatus == "none" || p.PaperStatus == "missed" || p.PaperStatus == "" {
			continue
		}
		var d struct {
			Risk float64 `json:"risk_account"`
		}
		if json.Unmarshal(p.Detail, &d); d.Risk > 0 {
			continue
		}
		rb := bases[p.Epic]
		if rb == nil {
			m, err := b.Market(ctx, p.Epic)
			if err != nil {
				continue
			}
			if rb, err = newRiskBasis(ctx, b, m); err != nil {
				continue
			}
			bases[p.Epic] = rb
		}
		stop := p.InitStop
		if stop == 0 {
			stop = p.Stop
		}
		entry := p.Entry
		if entry == 0 {
			entry = (p.EntryMin + p.EntryMax) / 2
		}
		if risk := rb.risk(pol, p.Epic, entry, stop); risk > 0 {
			setRisk(p, risk, rb.ccy)
			if e.Store.SetProposalDetail(ctx, p.ID, p.Detail) == nil {
				n++
			}
		}
	}
	return n, nil
}

// chatgptAgents: ChatGPT's setups come from the chat; the rotating
// confirmers (other providers) check them.
func chatgptAgents(l Lineup, roles []RoleStats) []Agent {
	if l.V2() {
		return []Agent{{Role: "discovery", Provider: "openai", Model: "ChatGPT, in the chat", Unit: "R",
			Measure: "its setups, traded directly at its own size",
			Note:    "trades directly at its own entry and size, like your manual trades (no rounds, no confirmer)"}}
	}
	out := []Agent{{Role: "discovery", Provider: "openai", Model: "ChatGPT, in the chat", Unit: "R",
		Measure: "its setups, submitted from the chat", Note: "its ideas are the team's result above"}}
	for _, r := range l.ChatGPTConfirmers {
		a := Agent{Role: "confirmation", Provider: r.Provider, Model: r.Model, Effort: r.Effort, Unit: "R",
			Measure: "added by its confirmations, changes and rejections"}
		for _, x := range roles {
			if x.Team == ChatGPTTeam && x.Role == "confirmation" && x.Model == r.Model {
				a.Calls, a.CostUSD, a.Sample = x.Calls, round(x.CostUSD, 4), x.SettledComparison
				if x.SettledComparison > 0 {
					v := x.ValueR
					a.Value = &v
				}
				a.Detail = verdictMix(x)
			}
		}
		if a.Value == nil {
			a.Note = "the setups it checked have not settled yet"
			if a.Calls == 0 {
				a.Note = "no setups to check yet"
			}
		}
		out = append(out, a)
	}
	return out
}

// VariantRow is one exit's paper record.
type VariantRow struct {
	Variant string  `json:"variant"` // "rule" for the rule's own exits
	Trades  int     `json:"trades"`
	Won     int     `json:"won"`
	TotalR  float64 `json:"total_r"`
	Open    int     `json:"open"`
}

// exitVariantRows compares the rule's own exits with each exit variant over
// the rounds that have variants (the same trades, other exits).
func exitVariantRows(all []*store.Proposal) []VariantRow {
	withVariants := map[string]bool{}
	for _, p := range all {
		if p.Kind == store.KindExitVariant {
			withVariants[p.RoundID] = true
		}
	}
	if len(withVariants) == 0 {
		return nil
	}
	rows := map[string]*VariantRow{}
	order := []string{"rule", "stop_1_5atr", "stop_2atr", "stop_beyond_swing", "hold_8h"}
	for _, k := range order {
		rows[k] = &VariantRow{Variant: k}
	}
	for _, p := range all {
		if !withVariants[p.RoundID] {
			continue
		}
		key := ""
		switch p.Kind {
		case store.KindRule:
			key = "rule"
		case store.KindExitVariant:
			var d struct {
				Variant string `json:"variant"`
			}
			_ = json.Unmarshal(p.Detail, &d)
			key = d.Variant
		default:
			continue
		}
		row := rows[key]
		if row == nil {
			row = &VariantRow{Variant: key}
			rows[key] = row
			order = append(order, key)
		}
		switch {
		case p.PaperStatus == "closed" && p.R != nil:
			row.Trades++
			row.TotalR += *p.R
			if *p.R > 0 {
				row.Won++
			}
		case p.PaperStatus == "open" || p.PaperStatus == "waiting":
			row.Open++
		}
	}
	var out []VariantRow
	for _, k := range order {
		r := rows[k]
		r.TotalR = round(r.TotalR, 3)
		out = append(out, *r)
	}
	return out
}
