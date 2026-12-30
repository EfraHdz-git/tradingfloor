package auto

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/EfraHdz-git/tradingbud/internal/store"
)

// The public scoreboard shows how the teams compare, in R only: no account
// balance, sizes, money P&L, deal ids or reasoning text. Rounds appear only
// when settled and at least a day old, so it never reveals an open position.

type PublicRound struct {
	Date    string            `json:"date"` // UTC day
	Epic    string            `json:"market"`
	Trigger string            `json:"trigger"`
	Winner  string            `json:"winner,omitempty"`
	Teams   map[string]string `json:"teams"` // team -> "BUY +1.20R", "NONE", "SELL missed"
	LiveR   *float64          `json:"live_r,omitempty"`
}

type PublicBoard struct {
	Season       int            `json:"season"`
	StartedAt    string         `json:"started"`
	Champion     string         `json:"historical_champion"`
	ChampionRule string         `json:"champion_rule"`
	Rounds       int            `json:"rounds"`
	MaxRounds    int            `json:"max_rounds"`
	Phase        string         `json:"phase,omitempty"` // "evaluating" or "ready" once the season has ended
	Teams        []TeamStats    `json:"teams"`
	Committee    CommitteeStats `json:"committee"`
	Recent       []PublicRound  `json:"recent_rounds"`
	UpdatedAt    time.Time      `json:"updated_at"`
	Note         string         `json:"note"`
}

type publicCache struct {
	mu  sync.Mutex
	at  time.Time
	val *PublicBoard
}

var pubCache publicCache

// Public returns the owner's current season scoreboard (cached 5 minutes).
func (e *Engine) Public(ctx context.Context) (*PublicBoard, error) {
	pubCache.mu.Lock()
	defer pubCache.mu.Unlock()
	if pubCache.val != nil && time.Since(pubCache.at) < 5*time.Minute {
		return pubCache.val, nil
	}
	owners, err := e.Store.Owners(ctx)
	if err != nil || len(owners) == 0 {
		return nil, fmt.Errorf("no owner")
	}
	uid := owners[0]
	lb, err := e.Leaderboard(ctx, uid)
	if err != nil {
		return nil, err
	}
	var s Season
	_, _ = e.Store.Setting(ctx, uid, "autopilot_season", &s)
	out := &PublicBoard{Season: lb.Season, StartedAt: s.StartedAt.Format("2006-01-02"), Champion: lb.Champion,
		ChampionRule: lb.ChampionRule, Rounds: lb.Rounds, MaxRounds: s.Rounds(), Phase: s.Phase, Teams: lb.Teams, Committee: lb.Committee, UpdatedAt: e.now().UTC(),
		Note: "Results are in R (multiples of the risk at the initial stop) after spread and funding; paper trades for every " +
			"team, live trades for round winners. Rounds appear once settled and at least a day old. Small samples are noise."}
	// Empty lists, never null, so readers can always iterate them.
	out.Recent = []PublicRound{}
	if out.Teams == nil {
		out.Teams = []TeamStats{}
	}
	rs, err := e.RecentRounds(ctx, uid, 60)
	if err != nil {
		return nil, err
	}
	cutoff := e.now().Add(-24 * time.Hour)
	for _, r := range rs {
		if r.CreatedAt.After(cutoff) || r.Status != "decided" || r.LiveStatus == "open" || len(out.Recent) >= 20 {
			continue
		}
		pr := PublicRound{Date: r.CreatedAt.Format("2006-01-02"), Epic: r.Epic, Trigger: r.Trigger, Winner: r.WinnerTeam,
			Teams: map[string]string{}, LiveR: r.LiveR}
		settled := true
		for _, p := range r.Proposals {
			if !shown(p) {
				continue
			}
			pr.Teams[p.Team] = publicResult(p)
			if p.PaperStatus == "open" {
				settled = false
			}
		}
		if settled {
			out.Recent = append(out.Recent, pr)
		}
	}
	pubCache.val, pubCache.at = out, time.Now()
	return out, nil
}

// shown: team ideas and baselines appear in round lists; counterfactuals and
// unmanaged twins feed the evaluation only.
func shown(p *store.Proposal) bool {
	return p.Kind == store.KindTeam || p.Kind == store.KindRule || p.Kind == store.KindRandom || p.Kind == ""
}

func publicResult(p *store.Proposal) string {
	switch {
	case p.Action == "NONE":
		return "no trade"
	case p.PaperStatus == "missed":
		return p.Action + " missed entry"
	case p.R != nil:
		return fmt.Sprintf("%s %+.2fR", p.Action, *p.R)
	}
	return p.Action
}

// Weekly sends the owner the week's champion review (Sunday job).
func (e *Engine) Weekly(ctx context.Context, publicURL string) error {
	owners, err := e.Store.Owners(ctx)
	if err != nil || len(owners) == 0 {
		return err
	}
	uid := owners[0]
	lb, err := e.Leaderboard(ctx, uid)
	if err != nil {
		return nil // no season yet: nothing to report
	}
	if _, err := e.Review(ctx, uid, 7); err != nil && e.Log != nil {
		e.Log.Warn("performance review", "err", err)
	}
	week, _ := e.Store.Rounds(ctx, uid, e.now().Add(-7*24*time.Hour), "", 10000)
	var lines []string
	champ := lb.Champion
	if champ == "" {
		champ = "none yet"
	}
	lines = append(lines, fmt.Sprintf("Season %d, %d rounds so far (%d this week). Historical champion: %s (%s).",
		lb.Season, lb.Rounds, len(week), champ, lb.ChampionRule))
	for _, t := range lb.Teams {
		lines = append(lines, fmt.Sprintf("%s: %d closed paper trades, %+.2fR total (avg %+.2fR, win %.0f%%, PF %.2f, max DD %.2fR), "+
			"judges %.1f, rounds won %d, live %d trades %+.2fR, cost $%.2f.", t.Team, t.Closed, t.TotalR, t.AvgR, t.WinRatePct,
			t.ProfitFactor, t.MaxDrawdownR, t.AvgJudge, t.RoundsWon, t.LiveTrades, t.LiveR, t.CostUSD))
	}
	c := lb.Committee
	verdict := "not enough settled rounds yet"
	if c.Rounds > 0 {
		verdict = fmt.Sprintf("%+.2fR from its picks vs %+.2fR random and %+.2fR following the champion over %d settled rounds",
			c.CommitteeR, c.RandomPickR, c.ChampionR, c.Rounds)
	}
	lines = append(lines, "Committee: "+verdict+".")
	lines = append(lines, "AI cost this season: $"+fmt.Sprintf("%.2f", lb.CostUSD)+". Public scoreboard: "+
		strings.TrimRight(publicURL, "/")+"/scoreboard")
	e.publish(ctx, uid, "autopilot_weekly", "Autopilot weekly champion review", strings.Join(lines, "\n"), "")
	return nil
}

// Dashboard is everything the chat needs in one call.
type Dashboard struct {
	Status      *StatusOut       `json:"status"`
	Leaderboard *Leaderboard     `json:"leaderboard,omitempty"`
	Recent      []map[string]any `json:"recent_rounds"`
	Week        WeekStats        `json:"last_7_days"`
}

type WeekStats struct {
	Rounds      int     `json:"rounds"`
	TradeIdeas  int     `json:"trade_ideas"`
	PaperClosed int     `json:"paper_closed"`
	PaperR      float64 `json:"paper_total_r"`
	LiveTrades  int     `json:"live_trades"`
	LiveR       float64 `json:"live_total_r"`
	CostUSD     float64 `json:"ai_cost_usd"`
}

func (e *Engine) Dashboard(ctx context.Context, uid string) (*Dashboard, error) {
	st, err := e.Status(ctx, uid)
	if err != nil {
		return nil, err
	}
	d := &Dashboard{Status: st}
	d.Leaderboard, _ = e.Leaderboard(ctx, uid)
	rs, err := e.RecentRounds(ctx, uid, 50)
	if err != nil {
		return nil, err
	}
	since := e.now().Add(-7 * 24 * time.Hour)
	for i, r := range rs {
		if r.CreatedAt.Before(since) {
			continue
		}
		d.Week.Rounds++
		d.Week.CostUSD += r.CostUSD
		if r.LiveR != nil {
			d.Week.LiveTrades++
			d.Week.LiveR += *r.LiveR
		}
		teams := map[string]string{}
		for _, p := range r.Proposals {
			if !shown(p) {
				continue
			}
			if p.Kind == store.KindTeam && p.Action != "NONE" {
				d.Week.TradeIdeas++
			}
			if p.Kind == store.KindTeam && p.R != nil {
				d.Week.PaperClosed++
				d.Week.PaperR += *p.R
			}
			teams[p.Team] = publicResult(p)
			if p.PaperStatus == "open" {
				teams[p.Team] = p.Action + " open"
			}
		}
		if i < 8 {
			d.Recent = append(d.Recent, map[string]any{"round_id": r.ID, "at": r.CreatedAt, "market": r.Epic,
				"trigger": r.Trigger, "winner": r.WinnerTeam, "teams": teams, "live": r.LiveStatus, "live_note": r.LiveNote})
		}
	}
	d.Week.PaperR, d.Week.LiveR, d.Week.CostUSD = round(d.Week.PaperR, 3), round(d.Week.LiveR, 3), round(d.Week.CostUSD, 4)
	return d, nil
}

// Console is the owner's web dashboard data (spec §19), one section per area.
func (e *Engine) Console(ctx context.Context, uid string) (map[string]any, error) {
	st, err := e.Status(ctx, uid)
	if err != nil {
		return nil, err
	}
	out := map[string]any{"generated_at": e.now().UTC(), "mode": st.Mode}
	var reg Regimes
	_, _ = e.Store.Setting(ctx, uid, "autopilot_regime", &reg)
	d, _ := e.Dashboard(ctx, uid)
	recent := []map[string]any{}
	if d != nil {
		recent = d.Recent
	}
	out["discovery"] = map[string]any{"regimes": reg.Markets, "regime_at": reg.At, "last_screen_at": st.LastScreenAt,
		"queued": st.Queued, "recent_rounds": recent}
	cands, _ := e.Store.Candidates(ctx, uid, nil, 30)
	out["candidates"] = cands
	execs, _ := e.Store.Executions(ctx, uid, 30)
	out["executions"] = execs
	open, _ := e.Store.Proposals(ctx, store.ProposalFilter{UserID: uid, PaperStatus: "open", Kind: store.KindTeam})
	var paper []map[string]any
	for _, p := range open {
		paper = append(paper, map[string]any{"team": p.Team, "epic": p.Epic, "action": p.Action, "entry": p.Entry, "stop": p.Stop,
			"target": p.Target, "winner": p.Winner, "reviews": p.Reviews, "milestone": p.Milestone, "opened": p.CreatedAt})
	}
	out["positions"] = map[string]any{"live": st.OpenLive, "paper": paper}
	decs, _ := e.Store.Decisions(ctx, uid, e.now().Add(-48*time.Hour), 40)
	var activity []map[string]any
	for _, x := range decs {
		activity = append(activity, map[string]any{"at": x.CreatedAt, "agent": x.Agent, "model": x.Provider + "/" + x.Model,
			"effort": x.Effort, "status": x.Status, "schema": x.SchemaStatus, "security": x.Security, "cost_usd": x.CostUSD,
			"latency_ms": x.LatencyMs, "retries": x.Retries, "fallback": x.FallbackUsed})
	}
	out["activity"] = activity
	if lb, err := e.Leaderboard(ctx, uid); err == nil {
		out["evaluation"] = lb
	}
	since := e.now().Add(-7 * 24 * time.Hour)
	counts, armorCost, maxLat, _ := e.Store.SecurityStats(ctx, since)
	flagged, _ := e.Store.SecurityEvents(ctx, since, true, 30)
	out["security"] = map[string]any{"verdicts_7d": counts, "estimated_cost_usd": armorCost, "max_latency_ms": maxLat,
		"flagged": flagged}
	out["finops"], _ = e.Costs(ctx, uid, 30)
	out["observability"], _ = e.Latency(ctx, uid, 7)
	pending, _ := e.Store.Rounds(ctx, uid, time.Time{}, "awaiting_approval", 20)
	refused, _ := e.Store.RiskChecks(ctx, uid, since, true, 30)
	out["risk"] = map[string]any{"policy": st.Policy, "mode": st.Mode, "since": st.Since, "reason": st.Reason,
		"pilot_start_equity": st.PilotEquity, "awaiting_approval": pending, "refused_7d": refused, "spend": st.Spend}
	return out, nil
}
