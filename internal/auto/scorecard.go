package auto

import (
	"context"
	"encoding/json"
	"sort"
	"time"

	"github.com/EfraHdz-git/tradingbud/internal/store"
)

// The money scorecard: each team in plain money, no trading terms. A team's
// ideas are paper trades, so their money is "what it would have made or lost
// if its ideas had been real", at the size the Risk Engine would have used;
// the committee's picks that went live also have real money.

// TeamMoney is one team's card.
type TeamMoney struct {
	Team       string    `json:"team"`
	Kind       string    `json:"kind"` // team, chatgpt or benchmark (no AI)
	Week       float64   `json:"week"` // would-be money, last 7 days
	Month      float64   `json:"month"`
	Total      float64   `json:"total"`
	Settled    int       `json:"settled"` // ideas with a result
	Won        int       `json:"won"`
	Open       int       `json:"open"`
	Picked     int       `json:"picked"`               // rounds the committee chose this team
	RealMoney  float64   `json:"real_money,omitempty"` // live trades' realized money (owner only)
	RealTrades int       `json:"real_trades,omitempty"`
	RealWon    int       `json:"real_won,omitempty"`
	RealOpen   int       `json:"real_open,omitempty"`
	RealCurve  []float64 `json:"real_curve,omitempty"` // cumulative realized money per day, last 30 days
	Champion   bool      `json:"champion,omitempty"`
	Curve      []float64 `json:"curve"` // cumulative would-be money per day, last 30 days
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
		sc.Teams = append(sc.Teams, *c)
	}
	sc.CommitteeMoney = round(sc.CommitteeMoney, 2)
	order := map[string]int{"team": 0, "chatgpt": 1, "benchmark": 2}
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
