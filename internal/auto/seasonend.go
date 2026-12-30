package auto

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/EfraHdz-git/tradingbud/internal/ai"
	"github.com/EfraHdz-git/tradingbud/internal/store"
)

// The end of a season (the owner's decision, 2026-12-26): after SeasonRounds
// rounds no new rounds start, so no new live trades; open trades are still
// managed. The evaluation then runs by itself, one step per pass: the
// Performance Review over the whole season, then the Season Planner, which
// studies the season's evidence and proposes the next lineup (mixed teams
// allowed). The next season starts only when the owner approves, with the
// passkey, either the proposed lineup or the current one.

// TriggerChatGPTDirect marks the record of a ChatGPT trade made outside the
// rounds (season 2): it is not a round of the season.
const TriggerChatGPTDirect = "chatgpt_direct"

// SeasonRounds is how many rounds a season lasts (500 until 2026-12-28,
// then 200: the owner's decision, so the teams are recalibrated sooner).
const SeasonRounds = 200

// NewSeasonAction is the passkey approval that starts the next season.
const NewSeasonAction = "autopilot_new_season"

// planAttempts is how many times each evaluation step is tried before the
// owner is offered the current lineup only.
const planAttempts = 3

// SeasonPlan is the evaluation of an ended season and the proposed lineup
// for the next (stored in settings, "autopilot_season_plan").
type SeasonPlan struct {
	Season     int             `json:"season"`
	ReviewID   string          `json:"review_id,omitempty"`
	Review     json.RawMessage `json:"review,omitempty"`
	Plan       json.RawMessage `json:"plan,omitempty"` // the planner's answer, as given
	Teams      []Team          `json:"teams,omitempty"`
	Committees []ai.Route      `json:"committees,omitempty"`
	Rejected   []string        `json:"rejected,omitempty"` // parts of the plan that failed validation
	Attempts   int             `json:"attempts"`
	Error      string          `json:"error,omitempty"`
	CostUSD    float64         `json:"cost_usd"`
	UpdatedAt  time.Time       `json:"updated_at"`
}

// Usable says whether the plan has a lineup to approve.
func (p *SeasonPlan) Usable() bool { return p != nil && len(p.Teams) >= 2 }

var plannerRoute = strict(map[string]any{
	"provider": enumS("google", "openai", "anthropic"),
	"model":    strS,
	"effort":   enumS(ai.EffortLow, ai.EffortMedium, ai.EffortHigh),
})

var plannerSchema = strict(map[string]any{
	"summary":          strS,
	"evidence_quality": enumS("low", "medium", "high"),
	"teams": map[string]any{"type": "array", "items": strict(map[string]any{
		"name":         strS,
		"discovery":    plannerRoute,
		"confirmation": plannerRoute,
		"judge":        plannerRoute,
		"manager":      plannerRoute,
		"rationale":    strS,
	})},
	"committees": map[string]any{"type": "array", "items": plannerRoute},
	"dropped": map[string]any{"type": "array", "items": strict(map[string]any{
		"team": strS, "reason": strS,
	})},
	"tests_next_season":   map[string]any{"type": "array", "items": strS},
	"sample_size_warning": strS,
})

const plannerSystem = `You are the season planner of an AI trading competition. A season has ended. Teams are made of roles: discovery (proposes a trade or none), confirmation (confirms, adjusts or rejects it), judge (grades the other teams' proposals, blind) and manager (manages the team's open trades). A committee picks one proposal per round to trade with real money; every proposal is paper-traded.

Using only the evidence given (leaderboard with per-role results, counterfactuals for confirmation and management, forced setups for discovery skill, the committee against its alternatives, costs, and the season review), propose the lineup for the next season.
How the next season works (decided by the owner): every team's discovery always proposes its best setup and its confirmer decides whether to take it; the live trade follows the champion team's confirmed idea (no judges or committees: fill judge with the team's cheapest model and give one committee, they are kept only for the record); managers act on triggers only. So what matters is each discovery model's skill (its own ideas and forced setups together), each confirmer's value (rejections and waits that saved money) and each manager's value against leaving trades alone.
Rules:
- Drop a discovery model whose ideas (own and forced together) did worse than the coin-flip baseline per trade; say so in dropped.
- A manager that lost value against unmanaged trades should be replaced by a cheaper model or one that did better.
- Build teams by role: put the models that did best in each role together, across providers when the evidence supports it (mixed teams). Keep a team unchanged when the evidence is too thin to justify a change, and say so.
- 2 to 5 teams. Names: lowercase letters, digits and dashes; keep an existing team's name only if its roles are unchanged.
- Use only the listed models, each with its own provider. Effort is low, medium or high.
- Propose 1 to 3 committee models. If the committee did worse than its alternatives, say what to change.
- Weigh cost against quality. Never recommend more risk; risk limits are not yours to change.
- List what the next season should test to settle open questions.
summary: at most 1000 characters; each rationale and reason at most 400.`

func (e *Engine) loadPlan(ctx context.Context, uid string, season int) *SeasonPlan {
	var p SeasonPlan
	if ok, _ := e.Store.Setting(ctx, uid, "autopilot_season_plan", &p); !ok || p.Season != season {
		return &SeasonPlan{Season: season}
	}
	return &p
}

func (e *Engine) savePlan(ctx context.Context, uid string, p *SeasonPlan) {
	p.UpdatedAt = e.now().UTC()
	_ = e.Store.PutSetting(ctx, uid, "autopilot_season_plan", p)
}

// seasonRounds counts the season's rounds.
func (e *Engine) seasonRounds(ctx context.Context, uid string, s Season) (int, error) {
	rs, err := e.Store.Rounds(ctx, uid, s.StartedAt.Add(-time.Second), "", 100000)
	if err != nil {
		return 0, err
	}
	n := 0
	for _, r := range rs {
		if r.Season == s.Number && r.Trigger != TriggerChatGPTDirect && r.Trigger != TriggerStrategy {
			n++
		}
	}
	return n, nil
}

// seasonGate says how many rounds the season has left; when it has ended it
// advances the evaluation by one step and says why no rounds start.
func (e *Engine) seasonGate(ctx context.Context, uid string, l Lineup) (left int, why string, cost float64) {
	s, err := e.season(ctx, uid, l)
	if err != nil {
		return 0, "season: " + err.Error(), 0
	}
	if s.Phase == "" {
		n, err := e.seasonRounds(ctx, uid, s)
		if err != nil {
			return 0, "season: " + err.Error(), 0
		}
		if n < s.Rounds() {
			return s.Rounds() - n, "", 0
		}
		s.Phase, s.EndedAt = "evaluating", e.now().UTC()
		if err := e.Store.PutSetting(ctx, uid, "autopilot_season", s); err != nil {
			return 0, "season: " + err.Error(), 0
		}
		e.publish(ctx, uid, "autopilot_season_ended", fmt.Sprintf("TradingFloor season %d ended", s.Number),
			fmt.Sprintf("Season %d ended after %d rounds. No new rounds or live trades start; open trades are still managed. "+
				"The evaluation runs now, and the next season starts when you approve it.", s.Number, n), "")
	}
	if s.Phase == "evaluating" {
		cost = e.evaluateStep(ctx, uid, &s)
	}
	if s.Phase == "ready" {
		return 0, fmt.Sprintf("season %d ended: waiting for your approval of the next season", s.Number), cost
	}
	return 0, fmt.Sprintf("season %d ended: evaluation in progress", s.Number), cost
}

// evaluateStep runs the next evaluation step: the season review, then the
// planner. After planAttempts failures of a step the season is ready anyway,
// with only the current lineup to approve.
func (e *Engine) evaluateStep(ctx context.Context, uid string, s *Season) float64 {
	p := e.loadPlan(ctx, uid, s.Number)
	before := p.CostUSD
	ready := func() {
		s.Phase = "ready"
		_ = e.Store.PutSetting(ctx, uid, "autopilot_season", *s)
		msg := "The evaluation and a proposed lineup are ready on the dashboard. Approve it, or keep the current lineup, to start season " +
			fmt.Sprint(s.Number+1) + "."
		if !p.Usable() {
			msg = "The evaluation could not produce a usable lineup (" + p.Error + "). You can start season " + fmt.Sprint(s.Number+1) +
				" with the current lineup from the dashboard."
		}
		e.publish(ctx, uid, "autopilot_season_ready", fmt.Sprintf("Season %d evaluation ready", s.Number), msg, "")
	}
	switch {
	case p.ReviewID == "":
		rv, err := e.reviewPeriod(ctx, uid, *s, s.StartedAt, s.EndedAt, "autopilot_season_review",
			fmt.Sprintf("Season %d performance review", s.Number))
		if err != nil {
			p.Attempts++
			p.Error = "review: " + err.Error()
			if p.Attempts >= planAttempts {
				p.ReviewID, p.Attempts = "failed", 0 // go on to the planner without it
			}
			e.savePlan(ctx, uid, p)
			return 0
		}
		p.ReviewID, p.Review, p.CostUSD, p.Attempts, p.Error = rv.ID, rv.Output, p.CostUSD+rv.CostUSD, 0, ""
		e.savePlan(ctx, uid, p)
	case len(p.Plan) == 0:
		cost, err := e.planNext(ctx, uid, *s, p)
		p.CostUSD += cost
		if err != nil {
			p.Attempts++
			p.Error = "planner: " + err.Error()
			e.savePlan(ctx, uid, p)
			if p.Attempts >= planAttempts {
				ready()
			}
			return p.CostUSD - before
		}
		p.Attempts, p.Error = 0, ""
		e.savePlan(ctx, uid, p)
		ready()
	default:
		ready()
	}
	return p.CostUSD - before
}

// planNext asks the Season Planner for the next lineup and validates it.
func (e *Engine) planNext(ctx context.Context, uid string, s Season, p *SeasonPlan) (float64, error) {
	l := loadLineup(ctx, e.Store, uid)
	if !e.AI.Has(l.Reviewer.Provider) {
		return 0, fmt.Errorf("the planner's provider %s is not configured", l.Reviewer.Provider)
	}
	lb, err := e.Board(ctx, uid, s)
	if err != nil {
		return 0, err
	}
	days := max(1, int(s.EndedAt.Sub(s.StartedAt).Hours()/24+0.5))
	costs, _ := e.Costs(ctx, uid, days+1)
	type team struct {
		Name                                    string
		Discovery, Confirmation, Judge, Manager string
	}
	route := func(r ai.Route) string { return r.Provider + "/" + r.Model + "@" + r.Effort }
	var current []team
	for _, t := range l.Teams {
		current = append(current, team{t.Name, route(t.Discovery), route(t.Confirmation), route(t.Judge), route(t.Manager)})
	}
	var committees []string
	for _, c := range l.Committees {
		committees = append(committees, route(c))
	}
	var models []string
	for m, pr := range ai.Prices {
		if prov := modelProvider(m); prov != "" && e.AI.Has(prov) {
			models = append(models, fmt.Sprintf("%s (%s, $%.2f in / $%.2f out per million tokens)", m, prov, pr.In, pr.Out))
		}
	}
	sort.Strings(models)
	j := func(v any) string { b, _ := json.Marshal(v); return string(b) }
	review := string(p.Review)
	if review == "" {
		review = "(the season review failed; plan from the leaderboard)"
	}
	prompt := fmt.Sprintf("Season %d: %s to %s, %d rounds.\n\nCurrent teams:\n%s\n\nCurrent committees: %s\n\nModels you can use:\n%s\n\n"+
		"Leaderboard, baselines and per-role results (JSON):\n%s\n\nAI costs by role and model (JSON):\n%s\n\nSeason review (JSON):\n%s\n",
		s.Number, s.StartedAt.Format("2006-01-02"), s.EndedAt.Format("2006-01-02"), lb.Rounds, j(current), strings.Join(committees, ", "),
		strings.Join(models, "\n"), j(lb), j(costs), review)
	res, err := e.AI.Call(ctx, l.Reviewer, ai.Request{Agent: "planner", Trace: "", System: plannerSystem, Prompt: prompt,
		Schema: plannerSchema, MaxTokens: 12000, Timeout: 5 * time.Minute})
	e.record(ctx, uid, "", "planner", "", res, err)
	var cost float64
	if res != nil {
		cost = res.CostUSD
	}
	if err != nil {
		return cost, err
	}
	p.Plan = res.JSON
	p.Teams, p.Committees, p.Rejected = e.validatePlan(res.JSON, l)
	if !p.Usable() {
		p.Error = "fewer than two valid teams in the plan"
	}
	return cost, nil
}

var teamNameRe = regexp.MustCompile(`^[a-z][a-z0-9-]{1,23}$`)

// modelProvider is the provider that serves a model.
func modelProvider(model string) string {
	switch {
	case strings.HasPrefix(model, "gemini"):
		return "google"
	case strings.HasPrefix(model, "claude"):
		return "anthropic"
	case strings.HasPrefix(model, "gpt"):
		return "openai"
	}
	return ""
}

// validatePlan keeps the plan's teams and committees whose every route is a
// known model of a configured provider. A route equal to one already in use
// keeps that route's fallback.
func (e *Engine) validatePlan(raw json.RawMessage, cur Lineup) ([]Team, []ai.Route, []string) {
	var out struct {
		Teams []struct {
			Name                                    string
			Discovery, Confirmation, Judge, Manager ai.Route
		} `json:"teams"`
		Committees []ai.Route `json:"committees"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, nil, []string{"the plan is not valid JSON"}
	}
	fallbacks := map[string]*ai.Fallback{}
	key := func(r ai.Route) string { return r.Provider + "/" + r.Model + "@" + r.Effort }
	for _, t := range cur.Teams {
		for _, r := range []ai.Route{t.Discovery, t.Confirmation, t.Judge, t.Manager} {
			if r.Fallback != nil {
				fallbacks[key(r)] = r.Fallback
			}
		}
	}
	var rejected []string
	check := func(r *ai.Route) error {
		if _, ok := ai.Prices[r.Model]; !ok {
			return fmt.Errorf("unknown model %q", r.Model)
		}
		if modelProvider(r.Model) != r.Provider {
			return fmt.Errorf("%s is not a %s model", r.Model, r.Provider)
		}
		if !e.AI.Has(r.Provider) {
			return fmt.Errorf("%s is not configured", r.Provider)
		}
		switch r.Effort {
		case ai.EffortLow, ai.EffortMedium, ai.EffortHigh:
		default:
			return fmt.Errorf("effort %q", r.Effort)
		}
		r.Fallback = fallbacks[key(*r)]
		return nil
	}
	var teams []Team
	seen := map[string]bool{}
	for _, t := range out.Teams {
		if len(teams) == 5 {
			rejected = append(rejected, t.Name+": more than 5 teams")
			continue
		}
		if !teamNameRe.MatchString(t.Name) || seen[t.Name] || t.Name == ChatGPTTeam || strings.HasPrefix(t.Name, "baseline") {
			rejected = append(rejected, fmt.Sprintf("%q: not a usable team name", t.Name))
			continue
		}
		nt := Team{Name: t.Name, Discovery: t.Discovery, Confirmation: t.Confirmation, Judge: t.Judge, Manager: t.Manager}
		var errs []error
		for _, r := range []*ai.Route{&nt.Discovery, &nt.Confirmation, &nt.Judge, &nt.Manager} {
			if err := check(r); err != nil {
				errs = append(errs, err)
			}
		}
		if len(errs) > 0 {
			rejected = append(rejected, t.Name+": "+errors.Join(errs...).Error())
			continue
		}
		seen[t.Name] = true
		teams = append(teams, nt)
	}
	var committees []ai.Route
	for _, c := range out.Committees {
		if len(committees) == 3 {
			break
		}
		if err := check(&c); err != nil {
			rejected = append(rejected, "committee: "+err.Error())
			continue
		}
		committees = append(committees, c)
	}
	if len(committees) == 0 {
		committees = cur.Committees // keep the current committees
	}
	return teams, committees, rejected
}

type newSeasonData struct {
	Season int    `json:"season"`
	Choice string `json:"choice"` // "proposed" or "current"
}

// RequestNewSeason asks for the passkey to start the next season with the
// proposed lineup or the current one.
func (e *Engine) RequestNewSeason(ctx context.Context, uid, choice string) (string, error) {
	if e.Approve == nil {
		return "", errors.New("approvals are not available")
	}
	var s Season
	if ok, err := e.Store.Setting(ctx, uid, "autopilot_season", &s); err != nil || !ok {
		return "", errors.New("no season yet")
	}
	if s.Phase != "ready" {
		return "", fmt.Errorf("season %d is not waiting for approval", s.Number)
	}
	p := e.loadPlan(ctx, uid, s.Number)
	var summary []string
	switch choice {
	case "proposed":
		if !p.Usable() {
			return "", errors.New("there is no usable proposed lineup; keep the current one")
		}
		for _, t := range p.Teams {
			summary = append(summary, fmt.Sprintf("%s: discovery %s, confirmation %s, judge %s, manager %s", t.Name,
				t.Discovery.Model, t.Confirmation.Model, t.Judge.Model, t.Manager.Model))
		}
	case "current":
		summary = append(summary, "The current lineup, unchanged.")
	default:
		return "", errors.New("choice must be proposed or current")
	}
	pend, err := e.Approve.RequestAction(ctx, uid, NewSeasonAction, fmt.Sprintf("Start season %d", s.Number+1), summary,
		[]string{"Rounds and live trades start again, in the current mode, with fresh standings."},
		newSeasonData{Season: s.Number, Choice: choice})
	if err != nil {
		return "", err
	}
	return pend.ApprovalURL, nil
}

// ApproveNewSeason starts the next season (after the passkey).
func (e *Engine) ApproveNewSeason(ctx context.Context, uid string, data json.RawMessage) (string, error) {
	var d newSeasonData
	if err := json.Unmarshal(data, &d); err != nil {
		return "", err
	}
	var s Season
	if ok, err := e.Store.Setting(ctx, uid, "autopilot_season", &s); err != nil || !ok {
		return "", errors.New("no season yet")
	}
	if s.Number != d.Season || s.Phase != "ready" {
		return "", fmt.Errorf("season %d is no longer waiting for approval", d.Season)
	}
	l := loadLineup(ctx, e.Store, uid)
	if d.Choice == "proposed" {
		p := e.loadPlan(ctx, uid, s.Number)
		if !p.Usable() {
			return "", errors.New("there is no usable proposed lineup")
		}
		in := map[string]bool{}
		for _, t := range p.Teams {
			in[t.Name] = true
		}
		retired := map[string]bool{}
		var keep []Team
		for _, t := range append(l.Retired, l.Teams...) {
			if !in[t.Name] && !retired[t.Name] {
				retired[t.Name] = true
				keep = append(keep, t)
			}
		}
		l.Teams, l.Committees, l.Retired = p.Teams, p.Committees, keep
		if err := e.Store.PutSetting(ctx, uid, "autopilot_lineup", l); err != nil {
			return "", err
		}
	}
	// From season 2 on, the new structure (see Lineup.Structure), led by the
	// team whose discovery model did best in the season that ended.
	start := ""
	if lb, err := e.Board(ctx, uid, s); err == nil {
		start = startChampion(l.Teams, lb.Roles)
	}
	if l.Structure < 2 {
		l.Structure = 2
		if err := e.Store.PutSetting(ctx, uid, "autopilot_lineup", l); err != nil {
			return "", err
		}
	}
	next := Season{Number: s.Number + 1, StartedAt: e.now().UTC(), Seed: l.Teams[randInt(len(l.Teams))].Name, MaxRounds: SeasonRounds,
		StartChampion: start}
	if err := e.Store.PutSetting(ctx, uid, "autopilot_season", next); err != nil {
		return "", err
	}
	_ = e.Store.Audit(ctx, uid, "user:"+uid, "autopilot.season_started", map[string]any{"season": next.Number, "lineup": d.Choice})
	lead := "no starting champion: live trades start once a team qualifies"
	if start != "" {
		lead = "live trades follow " + start + " until a team qualifies as champion"
	}
	msg := fmt.Sprintf("Season %d started with the %s lineup (%s). It lasts %d rounds; %s.", next.Number, d.Choice, teamNames(l.Teams),
		next.Rounds(), lead)
	e.publish(ctx, uid, "season_started", fmt.Sprintf("TradingFloor season %d started", next.Number), msg, "")
	return msg, nil
}

// EndSeasonNow ends the playing season at its current round count (the
// owner's button); the next pass starts the evaluation. It stops new rounds,
// so it needs no passkey: it can only reduce trading.
func (e *Engine) EndSeasonNow(ctx context.Context, uid string) (int, error) {
	var s Season
	if ok, err := e.Store.Setting(ctx, uid, "autopilot_season", &s); err != nil || !ok {
		return 0, errors.New("no season yet")
	}
	if s.Phase != "" {
		return 0, fmt.Errorf("season %d has already ended", s.Number)
	}
	n, err := e.seasonRounds(ctx, uid, s)
	if err != nil {
		return 0, err
	}
	s.MaxRounds = max(n, 1)
	if err := e.Store.PutSetting(ctx, uid, "autopilot_season", s); err != nil {
		return 0, err
	}
	_ = e.Store.Audit(ctx, uid, "user:"+uid, "autopilot.season_end_requested", map[string]any{"season": s.Number, "rounds": n})
	return n, nil
}

// SeasonEnd is the ended season's evaluation for the dashboard (owner).
func (e *Engine) SeasonEnd(ctx context.Context, uid string) (*SeasonPlan, error) {
	var s Season
	if ok, err := e.Store.Setting(ctx, uid, "autopilot_season", &s); err != nil || !ok || s.Phase == "" {
		return nil, store.ErrNotFound
	}
	return e.loadPlan(ctx, uid, s.Number), nil
}

// startChampMin is how many settled ideas (own trades and forced setups) a
// discovery model needs before it can lead a season from the start.
const startChampMin = 30

// startChampion is the team whose discovery model made the most paper R in
// the season that ended (its own ideas plus its forced setups, wherever that
// model played), if that is positive with enough settled ideas; "" if none.
func startChampion(teams []Team, roles []RoleStats) string {
	best, bestR := "", 0.0
	for _, t := range teams {
		n, sum := 0, 0.0
		for _, x := range roles {
			if x.Role == "discovery" && x.Model == t.Discovery.Model && x.Provider == t.Discovery.Provider {
				n += x.IdeasSettled + x.ForcedSettled
				sum += x.IdeasR + x.ForcedR
			}
		}
		if n >= startChampMin && sum > bestR {
			best, bestR = t.Name, sum
		}
	}
	return best
}
