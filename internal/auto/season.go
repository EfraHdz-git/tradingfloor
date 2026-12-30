package auto

import (
	"context"
	crand "crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"math/big"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/EfraHdz-git/tradingbud/internal/ai"
	"github.com/EfraHdz-git/tradingbud/internal/brokers"
	"github.com/EfraHdz-git/tradingbud/internal/capital"
	"github.com/EfraHdz-git/tradingbud/internal/events"
	"github.com/EfraHdz-git/tradingbud/internal/intel"
	"github.com/EfraHdz-git/tradingbud/internal/shadow"
	"github.com/EfraHdz-git/tradingbud/internal/store"
	"github.com/EfraHdz-git/tradingbud/internal/tracing"
	"github.com/EfraHdz-git/tradingbud/internal/trading"
)

// How a season works:
//
//   - A round is one market, flagged by the screener or the scout, looked at
//     by every team on one identical snapshot. Teams think independently and
//     never see each other's answers.
//   - Each team's Discovery agent proposes BUY, SELL or NONE; its
//     Confirmation agent confirms, adjusts or rejects.
//   - Proposals get random labels (A, B, C) and provider names are removed.
//     Each team's judge grades the other teams' proposals; the committee then
//     picks one proposal or none. The label mapping is restored after.
//   - Every trading proposal becomes its team's paper trade, the winner's too,
//     so decision quality and execution are measured separately.
//   - In LIVE mode the round winner goes through the Risk Engine and the
//     Execution Service. The historical champion (leaderboard leader) only
//     breaks committee ties.

type BrokerSource interface {
	For(ctx context.Context, userID string) (brokers.Client, error)
}

type Publisher interface {
	Publish(ctx context.Context, userID string, u events.Update) int
}

// Approver creates passkey approvals (trading.Service).
type Approver interface {
	RequestAction(ctx context.Context, userID, action, title string, summary, warnings []string, data any) (*trading.Pending, error)
}

// Season is stored in settings ("autopilot_season").
type Season struct {
	Number    int       `json:"number"`
	StartedAt time.Time `json:"started_at"`
	Seed      string    `json:"seed_champion"` // random pick; only the "follow the champion" comparison uses it while there is no champion
	// A season ends after MaxRounds rounds (0 means SeasonRounds). Phase is
	// "" while it plays, then "evaluating" (no new rounds; the review and
	// the planner run) and "ready" (waiting for the owner's passkey to start
	// the next season).
	// StartChampion (season 2) leads the live trades until a team qualifies
	// as champion in the season; chosen at approval from the previous
	// season's evidence.
	StartChampion string    `json:"start_champion,omitempty"`
	MaxRounds     int       `json:"max_rounds,omitempty"`
	Phase         string    `json:"phase,omitempty"`
	EndedAt       time.Time `json:"ended_at,omitempty"`
}

// Rounds is how many rounds the season lasts.
func (s Season) Rounds() int {
	if s.MaxRounds > 0 {
		return s.MaxRounds
	}
	return SeasonRounds
}

type Engine struct {
	liveMu  sync.Mutex // one live order at a time
	Store   *store.Store
	Brokers BrokerSource
	Intel   *intel.Service
	Pub     Publisher
	AI      *ai.Gateway
	Exec    *Executor
	Approve Approver // passkey approvals for limit overrides
	// Managed, when set, also grades each round's winning decision with
	// Vertex AI's managed evaluation service.
	Managed ManagedEvaluator
	// Live, when set, is told each round's stages as they happen (for the
	// UI's floor). Its data is public: no money, sizes or reasoning.
	Live func(typ string, data map[string]any)
	// Later, when set, schedules a candidate's delayed review (Cloud Tasks);
	// the per-minute sweep still catches anything it misses.
	Later func(ctx context.Context, at time.Time, path string) error
	Log   *slog.Logger
	Now   func() time.Time

	mu sync.Mutex

	toriMu    sync.Mutex
	toriCache map[string]toriCandles // 4-hour candles by market
}

func (e *Engine) now() time.Time {
	if e.Now != nil {
		return e.Now()
	}
	return time.Now()
}

// owner is whose account the autopilot runs on.
// OwnerBroker is the owner's broker connection (for the account cache).
func (e *Engine) OwnerBroker(ctx context.Context) (brokers.Client, error) {
	_, b, err := e.owner(ctx)
	return b, err
}

func (e *Engine) owner(ctx context.Context) (string, brokers.Client, error) {
	owners, err := e.Store.Owners(ctx)
	if err != nil {
		return "", nil, err
	}
	for _, o := range owners {
		if b, err := e.Brokers.For(ctx, o); err == nil {
			return o, b, nil
		}
	}
	return "", nil, errors.New("no owner with a connected broker")
}

func loadLineup(ctx context.Context, st *store.Store, uid string) Lineup {
	l := DefaultLineup()
	_, _ = st.Setting(ctx, uid, "autopilot_lineup", &l)
	if l.Budgets == nil {
		l.Budgets = map[string]float64{}
	}
	if l.DailyBudgets == nil {
		l.DailyBudgets = DefaultLineup().DailyBudgets
	}
	if l.RoleBudgets == nil {
		l.RoleBudgets = DefaultLineup().RoleBudgets
	}
	// Roles added after a lineup was saved get their defaults.
	def := map[string]Team{}
	for _, t := range DefaultLineup().Teams {
		def[t.Name] = t
	}
	if l.Reviewer.Model == "" {
		l.Reviewer = DefaultLineup().Reviewer
	}
	if l.ChatGPT.Model == "" {
		l.ChatGPT = DefaultLineup().ChatGPT
	}
	if len(l.Committees) == 0 {
		l.Committees = DefaultLineup().Committees
	}
	if len(l.ChatGPTConfirmers) == 0 {
		l.ChatGPTConfirmers = DefaultLineup().ChatGPTConfirmers
	}
	if len(l.Regimes) == 0 {
		l.Regimes = DefaultLineup().Regimes
	}
	if l.Regime.Model == "" {
		l.Regime = DefaultLineup().Regime
	}
	if len(l.Evaluators) == 0 {
		l.Evaluators = DefaultLineup().Evaluators
	}
	if l.ShadowManager.Model == "" {
		l.ShadowManager = ai.Route{Provider: "anthropic", Model: "claude-sonnet-5-5", Effort: ai.EffortLow}
	}
	for i := range l.Teams {
		if l.Teams[i].Manager.Model == "" {
			l.Teams[i].Manager = def[l.Teams[i].Name].Manager
		}
	}
	return l
}

func randInt(n int) int {
	v, err := crand.Int(crand.Reader, big.NewInt(int64(n)))
	if err != nil {
		return 0
	}
	return int(v.Int64())
}

// season returns the current season, starting season 1 with a random seed
// champion when there is none.
func (e *Engine) season(ctx context.Context, uid string, l Lineup) (Season, error) {
	var s Season
	if ok, err := e.Store.Setting(ctx, uid, "autopilot_season", &s); err != nil {
		return s, err
	} else if ok && s.Number > 0 {
		return s, nil
	}
	s = Season{Number: 1, StartedAt: e.now().UTC(), Seed: l.Teams[randInt(len(l.Teams))].Name, MaxRounds: SeasonRounds}
	if err := e.Store.PutSetting(ctx, uid, "autopilot_season", s); err != nil {
		return s, err
	}
	if e.Pub != nil {
		e.Pub.Publish(ctx, uid, events.Update{Kind: "season_started", Title: "TradingFloor season 1 started",
			Text: fmt.Sprintf("Teams: %s. Seed team (random, the comparison for following one team until a champion qualifies): %s.",
				teamNames(l.Teams), s.Seed)})
	}
	return s, nil
}

func teamNames(ts []Team) string {
	n := make([]string, len(ts))
	for i, t := range ts {
		n[i] = t.Name
	}
	return strings.Join(n, ", ")
}

// TickReport says what one scheduled pass did.
type TickReport struct {
	Mode    string   `json:"mode"`
	Skipped string   `json:"skipped,omitempty"`
	Hits    []Hit    `json:"hits,omitempty"`
	Rounds  []string `json:"rounds,omitempty"`
	Managed int      `json:"positions_reviewed,omitempty"`
	// Picked are the markets this pass runs rounds on (chat requests first).
	Picked  []Hit    `json:"picked,omitempty"`
	CostUSD float64  `json:"cost_usd"`
	Errors  []string `json:"errors,omitempty"`
}

// Tick is one scheduled pass (every 15 minutes): screen, scout, run rounds.
func (e *Engine) Tick(ctx context.Context) (rep TickReport, err error) {
	ctx, span := tracing.Start(ctx, "autopilot.pass")
	defer func() {
		span.SetAttributes(tracing.S("mode", rep.Mode), tracing.S("skipped", rep.Skipped), tracing.I("rounds", len(rep.Rounds)),
			tracing.F("cost_usd", rep.CostUSD))
		tracing.End(span, err)
	}()
	rep, err = e.Plan(ctx)
	if err != nil {
		return rep, err
	}
	for _, h := range rep.Picked {
		r, err := e.RunHit(ctx, h)
		if r != nil {
			rep.Rounds = append(rep.Rounds, r.ID)
			rep.CostUSD += r.CostUSD
		}
		if err != nil {
			rep.Errors = append(rep.Errors, h.Epic+": "+err.Error())
		}
	}
	return rep, nil
}

// RunHit runs one round on a picked market (a Workflows step runs these in
// parallel).
func (e *Engine) RunHit(ctx context.Context, h Hit) (*store.Round, error) {
	uid, b, err := e.owner(ctx)
	if err != nil {
		return nil, err
	}
	pol, err := loadPolicy(ctx, e.Store, uid)
	if err != nil {
		return nil, err
	}
	st, err := loadState(ctx, e.Store, uid)
	if err != nil {
		return nil, err
	}
	if st.Mode == ModePaused {
		return nil, errors.New("autopilot is paused")
	}
	lineup := e.prepare(ctx, uid)
	season, err := e.season(ctx, uid, lineup)
	if err != nil {
		return nil, err
	}
	if season.Phase != "" {
		return nil, fmt.Errorf("season %d has ended; the next one starts after the evaluation and your approval", season.Number)
	}
	return e.RunRound(ctx, uid, b, pol, st, lineup, season, h)
}

// Plan is everything a pass does before its rounds: drawdown check, regime
// view, position management, then which markets get a round (chat requests
// and the screener's and scout's picks).
func (e *Engine) Plan(ctx context.Context) (TickReport, error) {
	var rep TickReport
	if !e.mu.TryLock() {
		rep.Skipped = "a previous pass is still running"
		return rep, nil
	}
	defer e.mu.Unlock()
	uid, b, err := e.owner(ctx)
	if err != nil {
		return rep, err
	}
	pol, err := loadPolicy(ctx, e.Store, uid)
	if err != nil {
		return rep, err
	}
	e.dayStartEquity(ctx, uid, b, pol) // recorded early each day: the daily loss budget's reference
	e.expireStuckRounds(ctx, uid)
	// The owner's own trades are recorded every pass, paused or not.
	if hr, herr := e.reconcileHuman(ctx, uid, b); herr != nil {
		e.Log.Warn("reconcile human trades", "err", herr)
	} else if len(hr.Errors) > 0 {
		e.Log.Warn("reconcile human trades", "errors", hr.Errors)
	}
	st, err := loadState(ctx, e.Store, uid)
	if err != nil {
		return rep, err
	}
	rep.Mode = st.Mode
	now := e.now().UTC()
	if st.Mode == ModePaused {
		rep.Skipped = "autopilot is paused"
		return rep, nil
	}
	if st.Mode == ModeLive && pol.MaxPilotDrawdownPct > 0 && st.PilotEquity > 0 {
		if eq, err := equity(ctx, b); err == nil && eq < st.PilotEquity*(1-pol.MaxPilotDrawdownPct/100) {
			st.Mode, st.Since = ModePaused, now
			st.Reason = fmt.Sprintf("pilot drawdown limit: equity %.2f is more than %.0f%% below the start %.2f", eq,
				pol.MaxPilotDrawdownPct, st.PilotEquity)
			_ = e.Store.PutSetting(ctx, uid, "autopilot_state", st)
			e.publish(ctx, uid, "autopilot_paused", "Autopilot paused", st.Reason+". Existing stops stay at the broker.", "")
			rep.Skipped = st.Reason
			return rep, nil
		}
	}
	// Holidays (Christmas, New Year...): the broker says its markets are shut,
	// so nothing runs that would spend on AI calls: no regime view, no
	// management, no rounds. Chat requests stay queued for the reopening.
	markets := pol.Markets
	if TradingHours(now) && len(pol.Markets) > 0 {
		if markets = openMarkets(ctx, b, pol.Markets); len(markets) == 0 {
			rep.Skipped = "markets closed (holiday)"
			return rep, nil
		}
	}
	// The 4-hourly regime view, then open positions (any broker hour).
	if TradingHours(now) {
		var cost float64
		var err error
		if !e.prepare(ctx, uid).RuleOnly() { // rule-only mode makes no regime calls
			cost, err = e.UpdateRegimes(ctx, uid, b, pol, e.prepare(ctx, uid))
		}
		rep.CostUSD += cost
		if err != nil {
			rep.Errors = append(rep.Errors, "regime: "+err.Error())
		}
	}
	if TradingHours(now) {
		n, cost, errs := e.Manage(ctx, uid, b, e.prepare(ctx, uid))
		rep.Managed, rep.CostUSD = n, rep.CostUSD+cost
		rep.Errors = append(rep.Errors, errs...)
	}
	// At the end of a season no new rounds start (so no live trades) while
	// the evaluation runs, one step per pass, until the owner approves the
	// next season. Open trades are still managed above.
	left, why, cost := e.seasonGate(ctx, uid, e.prepare(ctx, uid))
	rep.CostUSD += cost
	if why != "" {
		rep.Skipped = why
		return rep, nil
	}
	// Rounds the user asked for from the chat run at the next pass during
	// broker hours, even outside the entry window.
	if TradingHours(now) {
		rep.Picked = append(rep.Picked, e.takeQueue(ctx, uid)...)
	}
	// A scan requested from the chat runs at this pass, at any broker hour.
	var force bool
	if ok, _ := e.Store.Setting(ctx, uid, "autopilot_force_scan", &force); ok && force && TradingHours(now) {
		_ = e.Store.PutSetting(ctx, uid, "autopilot_force_scan", false)
		st.LastScreenAt, st.LastScoutAt = time.Time{}, time.Time{}
	} else {
		force = false
	}
	if !pol.InEntryWindow(now) && !force {
		rep.Skipped = "outside the entry window"
		return rep, nil
	}
	every := time.Duration(max(pol.DiscoveryEveryMinutes, 5)) * time.Minute
	if now.Sub(st.LastScreenAt) < every-time.Minute {
		rep.Skipped = "screened recently"
		return rep, nil
	}
	lineup := e.prepare(ctx, uid)
	season, err := e.season(ctx, uid, lineup)
	if err != nil {
		return rep, err
	}
	st.LastScreenAt = now
	hits, views := Screen(ctx, b, markets)
	// The strategy league trades on paper on every screened market.
	e.runStrategies(ctx, uid, pol, season, views, now)
	if pol.ScoutEveryMinutes > 0 && now.Sub(st.LastScoutAt) >= time.Duration(pol.ScoutEveryMinutes)*time.Minute-time.Minute &&
		e.AI.Has(lineup.Scout.Provider) && !lineup.RuleOnly() {
		st.LastScoutAt = now
		sh, cost, err := e.scout(ctx, uid, lineup.Scout, views, markets)
		rep.CostUSD += cost
		if err != nil {
			rep.Errors = append(rep.Errors, "scout: "+err.Error())
		}
		seen := map[string]bool{}
		for _, h := range hits {
			seen[h.Epic] = true
		}
		for _, h := range sh {
			if !seen[h.Epic] {
				hits = append(hits, h)
				seen[h.Epic] = true
			}
		}
	}
	_ = e.Store.PutSetting(ctx, uid, "autopilot_state", st)
	rep.Hits = hits
	e.emit(ctx, store.EvScanCompleted, "", uid, map[string]any{"hits": hits, "force": force})
	e.budgetEvents(ctx, uid, lineup, now)
	picked, why := e.pick(ctx, uid, pol, hits, now)
	if len(picked) == 0 {
		rep.Skipped = why
	}
	// The last scan, for the floor's scout: what was flagged and what got a round.
	got := map[string]bool{}
	for _, h := range picked {
		got[h.Epic] = true
	}
	var flagged []ScanHit
	for _, h := range hits {
		flagged = append(flagged, ScanHit{Epic: h.Epic, Reason: clipText(h.Reason, 140), Trigger: h.Trigger, Picked: got[h.Epic]})
	}
	_ = e.Store.PutSetting(ctx, uid, "autopilot_last_scan", LastScan{At: now.UTC(), Hits: flagged, Note: why})
	rep.Picked = append(rep.Picked, picked...)
	if len(rep.Picked) > left { // the season's last rounds
		rep.Picked = rep.Picked[:left]
	}
	return rep, nil
}

// prepare loads the lineup and applies its budgets to the gateway.
func (e *Engine) prepare(ctx context.Context, uid string) Lineup {
	l := loadLineup(ctx, e.Store, uid)
	for p, v := range l.Budgets {
		e.AI.SetBudget(p, v)
	}
	for p, v := range l.DailyBudgets {
		e.AI.SetDailyBudget(p, v)
	}
	for role, v := range l.RoleBudgets {
		e.AI.SetRoleBudget(role, v)
	}
	// Season 2: the last 30% of each provider budget is kept for the trading
	// decisions, so support work can no longer block discovery as in season 1.
	if l.V2() {
		e.AI.SetReserve(0.3, "discovery", "confirmation", "manager", "candidate_review", "rule_manager")
	} else {
		e.AI.SetReserve(0)
	}
	return l
}

// pick applies the daily cap, the per-market cooldown and skips markets with
// an open autopilot position.
func (e *Engine) pick(ctx context.Context, uid string, pol Policy, hits []Hit, now time.Time) ([]Hit, string) {
	if len(hits) == 0 {
		return nil, "nothing flagged"
	}
	loc, err := time.LoadLocation(pol.Timezone)
	if err != nil {
		loc = time.UTC
	}
	lt := now.In(loc)
	dayStart := time.Date(lt.Year(), lt.Month(), lt.Day(), 0, 0, 0, 0, loc)
	today, err := e.Store.Rounds(ctx, uid, dayStart, "", 1000)
	if err != nil {
		return nil, err.Error()
	}
	busy := map[string]bool{}
	cool := time.Duration(pol.RoundCooldownMin) * time.Minute
	for _, r := range today {
		if r.Trigger == TriggerStrategy {
			continue // the strategy league's paper trades don't cool a market down
		}
		if now.Sub(r.CreatedAt) < cool {
			busy[r.Epic] = true
		}
	}
	if open, err := e.Store.Rounds(ctx, uid, time.Time{}, "open", 100); err == nil {
		for _, r := range open {
			busy[r.Epic] = true
		}
	}
	if cs, err := e.Store.Candidates(ctx, uid, []string{CandWaitingPrice, CandUnderReview}, 100); err == nil {
		for _, c := range cs {
			busy[c.Epic] = true
		}
	}
	var out []Hit
	for _, h := range hits {
		if busy[h.Epic] {
			continue
		}
		if pol.MaxRoundsPerScan > 0 && len(out) >= pol.MaxRoundsPerScan {
			break
		}
		out = append(out, h)
	}
	if len(out) == 0 {
		return nil, "flagged markets are cooling down or already traded"
	}
	return out, ""
}

func equity(ctx context.Context, b brokers.Client) (float64, error) {
	accts, err := b.Accounts(ctx)
	if err != nil || len(accts) == 0 {
		return 0, errors.New("no account")
	}
	a := accts[0]
	for _, x := range accts {
		if x.Preferred {
			a = x
		}
	}
	return a.Balance, nil // Capital.com's account "balance" already includes open profit/loss (balance = deposit + profitLoss).
}

func (e *Engine) scout(ctx context.Context, uid string, r ai.Route, views map[string]*marketView, markets []string) ([]Hit, float64, error) {
	if len(views) == 0 {
		return nil, 0, nil
	}
	avail := make([]string, 0, len(views))
	for _, m := range markets {
		if _, ok := views[m]; ok {
			avail = append(avail, m)
		}
	}
	res, err := e.AI.Call(ctx, r, ai.Request{Agent: "scout", Trace: "", System: scoutSystem, Prompt: scoutSummary(views, avail),
		Schema: scoutSchema(avail), MaxTokens: 2000, Timeout: 60 * time.Second})
	e.record(ctx, uid, "", "scout", "", res, err)
	if err != nil {
		return nil, res.CostUSD, err
	}
	var out struct {
		Markets []struct{ Epic, Reason string } `json:"markets"`
	}
	if err := json.Unmarshal(res.JSON, &out); err != nil {
		return nil, res.CostUSD, err
	}
	var hits []Hit
	for _, m := range out.Markets {
		hits = append(hits, Hit{Epic: m.Epic, Reason: "scout: " + m.Reason, Trigger: "scout"})
	}
	return hits, res.CostUSD, nil
}

// record saves one model call for audit, cost and comparison.
func (e *Engine) record(ctx context.Context, uid, roundID, agent, epic string, res *ai.Result, err error) {
	if res == nil {
		return
	}
	d := &store.AgentDecision{UserID: uid, CandidateID: roundID, Agent: agent, Epic: epic, Provider: res.Route.Provider,
		Model: res.Route.Model, PromptVersion: PromptVersion, InTokens: res.Usage.In, OutTokens: res.Usage.Out,
		CostUSD: res.CostUSD, LatencyMs: res.Latency.Milliseconds(), Status: "ok", Effort: res.Route.Effort,
		CachedTokens: res.Usage.CachedIn, ReasonTokens: res.Usage.Reasoning, ArmorInMs: res.ArmorInMs, ArmorOutMs: res.ArmorOutMs,
		ArmorCostUSD: res.ArmorCostUSD, Security: res.Security, Retries: res.Retries, FallbackUsed: res.FallbackUsed}
	if res.Primary != nil {
		d.PrimaryModel = res.Primary.Provider + "/" + res.Primary.Model
	}
	d.Team, d.Role = agent, agent
	if i := strings.Index(agent, ":"); i >= 0 {
		d.Team, d.Role = agent[:i], agent[i+1:]
	} else {
		d.Team = ""
	}
	if len(res.JSON) > 0 {
		d.Output = res.JSON
		d.SchemaStatus = "PASS"
	}
	switch {
	case errors.Is(err, ai.ErrBudget):
		d.Status, d.Error = "blocked", err.Error()
	case errors.Is(err, ai.ErrSecurity):
		d.Status, d.Error = "security_blocked", clipText(err.Error(), 500)
	case err != nil:
		d.Status, d.Error = "error", clipText(err.Error(), 500)
		if strings.Contains(err.Error(), "invalid JSON") {
			d.Status, d.SchemaStatus = "invalid", "FAIL"
		}
	}
	if serr := e.Store.SaveDecision(ctx, d); serr != nil && e.Log != nil {
		e.Log.Warn("save decision", "err", serr)
	}
}

// emit records a domain event (published to Pub/Sub by the outbox).
func (e *Engine) emit(ctx context.Context, typ, aggregate, uid string, payload any) {
	if err := e.Store.Emit(ctx, typ, aggregate, uid, payload); err != nil && e.Log != nil {
		e.Log.Warn("emit event", "type", typ, "err", err)
	}
}

func (e *Engine) publish(ctx context.Context, uid, kind, title, text, epic string) {
	if e.Pub != nil {
		e.Pub.Publish(ctx, uid, events.Update{Kind: kind, Title: title, Text: text, Epic: epic})
	}
}

func clipText(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}

// idea is a team's answer after discovery and confirmation.
type idea struct {
	Action     string  `json:"action"`
	EntryMin   float64 `json:"entry_min"`
	EntryMax   float64 `json:"entry_max"`
	Stop       float64 `json:"stop"`
	Target     float64 `json:"target"`
	MaxHold    int     `json:"max_hold_minutes"`
	Confidence float64 `json:"confidence"`
	Thesis     string  `json:"thesis"`
}

type discovery struct {
	idea
	Invalidation string   `json:"invalidation"`
	Evidence     []string `json:"evidence"`
	Forced       *idea    `json:"forced_setup,omitempty"`
}

type confirmation struct {
	Verdict    string  `json:"verdict"`
	EntryMin   float64 `json:"entry_min"`
	EntryMax   float64 `json:"entry_max"`
	Stop       float64 `json:"stop"`
	Target     float64 `json:"target"`
	MaxHold    int     `json:"max_hold_minutes"`
	Confidence float64 `json:"confidence"`
	Reason     string  `json:"reason"`
	RetryAfter int     `json:"retry_after_minutes"`
}

// levelsLine gives an agent the proposal's risk, reward and reward/risk,
// computed by code (models get this arithmetic wrong), at the middle of the
// entry range and at the current price.
func levelsLine(i idea, bid, offer float64) string {
	sign, px := 1.0, offer
	if i.Action == "SELL" {
		sign, px = -1, bid
	}
	at := func(entry float64) string {
		risk, reward := (entry-i.Stop)*sign, (i.Target-entry)*sign
		if risk <= 0 || reward <= 0 {
			return fmt.Sprintf("from %s the stop or target is already on the wrong side", num(entry))
		}
		return fmt.Sprintf("from %s: risk %s, reward %s, reward/risk %.2f", num(entry), num(risk), num(reward), reward/risk)
	}
	mid := (i.EntryMin + i.EntryMax) / 2
	return fmt.Sprintf("\nLevels, computed for you (use these; don't recompute): %s; %s (current %s).\n",
		at(mid), at(px), map[bool]string{true: "bid", false: "offer"}[i.Action == "SELL"])
}

// levelsOK checks direction, stop and target against the entry range and the price.
func levelsOK(i idea, bid, offer float64) error {
	sign, px := 1.0, offer
	if i.Action == "SELL" {
		sign, px = -1, bid
	}
	if i.EntryMin <= 0 || i.EntryMax < i.EntryMin {
		return errors.New("bad entry range")
	}
	mid := (i.EntryMin + i.EntryMax) / 2
	if (mid-i.Stop)*sign <= 0 || (i.Target-mid)*sign <= 0 {
		return errors.New("stop and target are not on opposite sides of the entry")
	}
	if (px-i.Stop)*sign <= 0 || (i.Target-px)*sign <= 0 {
		return errors.New("the price is already beyond the stop or target")
	}
	return nil
}

// teamProposal runs one team's discovery and confirmation on the snapshot.
// It also returns the discovery agent's original idea when confirmation
// rejected or changed it, so that idea can be paper-traded as a
// counterfactual (was the confirmation right?).
func (e *Engine) teamProposal(ctx context.Context, uid string, r *store.Round, t Team, snap string,
	m *capital.MarketRules) (p, original *store.Proposal) {
	ctx, span := tracing.Start(ctx, "team", tracing.S("team", t.Name), tracing.S("round_id", r.ID))
	defer func() { span.SetAttributes(tracing.S("action", p.Action)); span.End() }()
	p = &store.Proposal{RoundID: r.ID, UserID: uid, Season: r.Season, Team: t.Name, Epic: r.Epic, Action: "NONE",
		Valid: true, PaperStatus: "none", Kind: store.KindTeam}
	detail := map[string]any{}
	defer func() { p.Detail, _ = json.Marshal(detail) }()
	originalOf := func(d discovery, why string) *store.Proposal {
		o := &store.Proposal{RoundID: r.ID, UserID: uid, Season: r.Season, Team: t.Name, Epic: r.Epic, Action: d.Action,
			EntryMin: d.EntryMin, EntryMax: d.EntryMax, Stop: d.Stop, Target: d.Target, MaxHoldMin: min(max(d.MaxHold, 15), 1440),
			Confidence: d.Confidence, Thesis: d.Thesis, Valid: true, PaperStatus: "none", Kind: store.KindDiscovery}
		o.Detail, _ = json.Marshal(map[string]any{"why": why})
		return o
	}

	v2 := loadLineup(ctx, e.Store, uid).V2()
	sys := discoverySystem
	if v2 {
		sys = discoverySystemV2
	}
	res, err := e.AI.Call(ctx, t.Discovery, ai.Request{Agent: t.Name + ":discovery", Trace: r.ID, System: sys, Prompt: snap, Schema: discoverySchema,
		MaxTokens: 8000})
	e.record(ctx, uid, r.ID, t.Name+":discovery", r.Epic, res, err)
	p.CostUSD += res.CostUSD
	p.LatencyMs += res.Latency.Milliseconds()
	var d discovery
	if err == nil {
		err = json.Unmarshal(res.JSON, &d)
	}
	if err != nil {
		p.Valid, p.Thesis = false, "discovery failed: "+clipText(err.Error(), 300)
		return p, nil
	}
	detail["discovery"] = d
	detail["grounding"] = grounding(d, snap, (m.Bid+m.Offer)/2)
	p.Confidence, p.Thesis = d.Confidence, d.Thesis
	if d.Action == "NONE" && v2 {
		// Season 2: discovery always proposes; a NONE that still gave its
		// setup goes on with that setup (the confirmer decides).
		if f := d.Forced; f != nil && (f.Action == "BUY" || f.Action == "SELL") && levelsOK(*f, m.Bid, m.Offer) == nil {
			d.idea = *f
			detail["discovery"] = d
			p.Confidence, p.Thesis = 0, f.Thesis
		}
	}
	if d.Action == "NONE" {
		// The setup it would take if it had to: paper-traded on its own
		// (never judged, never live) to measure skill on the rounds it skips.
		if f := d.Forced; f != nil && (f.Action == "BUY" || f.Action == "SELL") && levelsOK(*f, m.Bid, m.Offer) == nil {
			fp := originalOf(discovery{idea: *f}, "forced setup on a NONE")
			fp.Kind, fp.Confidence = store.KindForced, 0
			return p, fp
		}
		return p, nil
	}
	if err := levelsOK(d.idea, m.Bid, m.Offer); err != nil {
		p.Thesis = "discovery proposal discarded (" + err.Error() + "): " + d.Thesis
		return p, nil
	}
	prop, _ := json.Marshal(d)
	res, err = e.AI.Call(ctx, t.Confirmation, ai.Request{Agent: t.Name + ":confirmation", Trace: r.ID, System: confirmationSystem,
		Prompt: snap + "\n\nYour colleague's proposal (JSON):\n" + string(prop) + levelsLine(d.idea, m.Bid, m.Offer),
		Schema: confirmationSchema, MaxTokens: 8000})
	e.record(ctx, uid, r.ID, t.Name+":confirmation", r.Epic, res, err)
	p.CostUSD += res.CostUSD
	p.LatencyMs += res.Latency.Milliseconds()
	var c confirmation
	if err == nil {
		err = json.Unmarshal(res.JSON, &c)
	}
	if err != nil {
		p.Valid, p.Thesis = false, "confirmation failed: "+clipText(err.Error(), 300)
		return p, nil
	}
	detail["confirmation"] = c
	final := d.idea
	switch c.Verdict {
	case "REJECT":
		p.Thesis = "rejected by confirmation: " + c.Reason
		return p, originalOf(d, "rejected")
	case "WAIT":
		// Valid idea, entry not ready: it competes as a pending entry; a live
		// win becomes a candidate re-checked after the delay. Its "enter now"
		// copy is paper-traded to measure the wait.
		original = enterNow(d, m.Bid, m.Offer, originalOf)
		if c.EntryMin > 0 && c.Stop > 0 && c.Target > 0 {
			final.EntryMin, final.EntryMax, final.Stop, final.Target = c.EntryMin, c.EntryMax, c.Stop, c.Target
		}
		detail["wait_minutes"] = min(max(c.RetryAfter, 5), 120)
		c.Reason = "WAIT for entry (re-check in " + fmt.Sprint(min(max(c.RetryAfter, 5), 120)) + " min): " + c.Reason
	case "ADJUST":
		original = originalOf(d, "adjusted")
		final.EntryMin, final.EntryMax, final.Stop, final.Target = c.EntryMin, c.EntryMax, c.Stop, c.Target
		if c.MaxHold > 0 {
			final.MaxHold = c.MaxHold
		}
		final.Confidence = c.Confidence
	}
	if err := levelsOK(final, m.Bid, m.Offer); err != nil {
		p.Thesis = "adjusted proposal discarded (" + err.Error() + "): " + d.Thesis
		return p, originalOf(d, "adjusted into invalid levels")
	}
	final.MaxHold = min(max(final.MaxHold, 15), 1440)
	p.Action, p.EntryMin, p.EntryMax, p.Stop, p.Target = final.Action, final.EntryMin, final.EntryMax, final.Stop, final.Target
	p.MaxHoldMin, p.Confidence = final.MaxHold, final.Confidence
	if c.Reason != "" {
		p.Thesis = d.Thesis + " | Confirmation: " + c.Reason
	}
	return p, original
}

// openPaper opens a paper trade at the live bid/offer, or marks it missed
// when the price is outside its entry range.
func openPaper(p *store.Proposal, q *capital.Quote, qerr error, now time.Time) {
	if p.Action == "NONE" {
		return // a version that decided not to trade
	}
	if qerr != nil || q == nil {
		p.PaperStatus, p.ExitReason = "missed", "no quote"
		return
	}
	px := q.Offer
	if p.Action == "SELL" {
		px = q.Bid
	}
	if p.Kind == store.KindEnterNow {
		// Entered at once, whatever the entry range, unless the price has
		// already passed the stop or the target.
		sign := 1.0
		if p.Action == "SELL" {
			sign = -1
		}
		if (px-p.Stop)*sign <= 0 || (p.Target-px)*sign <= 0 {
			p.PaperStatus, p.ExitReason = "missed", "the price is already beyond the stop or target"
			return
		}
		hold := now.UTC().Add(time.Duration(p.MaxHoldMin) * time.Minute)
		opened := now.UTC()
		p.EntryMin, p.EntryMax = px, px
		p.Entry, p.PaperStatus, p.HoldUntil, p.CheckedUntil, p.InitStop, p.InitTarget = px, "open", &hold, &opened, p.Stop, p.Target
		return
	}
	// A confirmation that said WAIT holds the paper trade back like the live
	// one (until its re-check; see enterWaiting), and so does an entry range
	// the price isn't in.
	if px < p.EntryMin || px > p.EntryMax || paperWait(p) > 0 {
		until := now.UTC().Add(candidateTTL)
		if w := paperWait(p); w > 0 {
			nb := now.UTC().Add(time.Duration(w) * time.Minute)
			setDetail(p, "not_before", nb.Unix())
		}
		p.PaperStatus, p.HoldUntil, p.ExitReason = "waiting", &until, ""
		return
	}
	hold := now.UTC().Add(time.Duration(p.MaxHoldMin) * time.Minute)
	opened := now.UTC()
	p.Entry, p.PaperStatus, p.HoldUntil, p.CheckedUntil, p.InitStop, p.InitTarget = px, "open", &hold, &opened, p.Stop, p.Target
}

// enterNow is the "enter now" copy of an idea a confirmer said to wait on,
// or nil when the price is already beyond its stop or target.
func enterNow(d discovery, bid, offer float64, originalOf func(discovery, string) *store.Proposal) *store.Proposal {
	px := offer
	if d.Action == "SELL" {
		px = bid
	}
	now := d
	now.EntryMin, now.EntryMax = px, px
	if levelsOK(now.idea, bid, offer) != nil {
		return nil
	}
	o := originalOf(now, "entered at once instead of waiting")
	o.Kind, o.Confidence = store.KindEnterNow, 0
	return o
}

// paperWait is the WAIT a proposal's confirmation asked for, in minutes (0: none).
func paperWait(p *store.Proposal) int {
	var d struct {
		Wait float64 `json:"wait_minutes"`
		NB   int64   `json:"not_before"`
	}
	if json.Unmarshal(p.Detail, &d) != nil || d.NB != 0 {
		return 0 // already held back once
	}
	return int(d.Wait)
}

// setDetail sets one key of a proposal's detail.
func setDetail(p *store.Proposal, k string, v any) {
	d := map[string]any{}
	_ = json.Unmarshal(p.Detail, &d)
	d[k] = v
	p.Detail, _ = json.Marshal(d)
}

// Baseline names on the leaderboard.
const (
	BaselineRule   = "baseline-rule"
	BaselineRandom = "baseline-random"
)

// baselines are the non-AI contenders of a round: the screener rule's own
// direction and a coin flip, both with a 1 ATR(1h) stop, a 1.5 ATR target and
// a 4-hour hold. They show what the AI adds over no AI at all.
func (e *Engine) baselines(ctx context.Context, b brokers.Client, r *store.Round, uid string, h Hit,
	m *capital.MarketRules) []*store.Proposal {
	v, err := view(ctx, b, r.Epic)
	if err != nil || v.ATRH <= 0 {
		return nil
	}
	mk := func(team, kind, dir, why string) *store.Proposal {
		sign, px := 1.0, m.Offer
		if dir == "SELL" {
			sign, px = -1, m.Bid
		}
		p := &store.Proposal{RoundID: r.ID, UserID: uid, Season: r.Season, Team: team, Epic: r.Epic, Action: dir,
			EntryMin: px - v.ATR15, EntryMax: px + v.ATR15, Stop: px - sign*v.ATRH, Target: px + sign*1.5*v.ATRH, MaxHoldMin: 240,
			Thesis: why, Valid: true, PaperStatus: "none", Kind: kind}
		return p
	}
	var out []*store.Proposal
	if h.Direction != "" {
		out = append(out, mk(BaselineRule, store.KindRule, h.Direction, "screener rule: "+h.Reason))
	}
	dir := "BUY"
	if randInt(2) == 1 {
		dir = "SELL"
	}
	out = append(out, mk(BaselineRandom, store.KindRandom, dir, "random direction"))
	for _, x := range out {
		if x.Kind == store.KindRule {
			out = append(out, exitVariants(x, v)...)
			break
		}
	}
	return out
}

// exitVariants are paper copies of the rule's trade with other exits: a
// 1.5 ATR and a 2 ATR stop (targets at 1.5x the stop distance), a stop just
// beyond the nearest hourly swing (skipped when the swing is on the wrong
// side or more than 3 ATR away), and the rule's levels held 8 hours.
func exitVariants(rule *store.Proposal, v *marketView) []*store.Proposal {
	if v == nil || v.ATRH <= 0 || rule.Action == "NONE" {
		return nil
	}
	sign := 1.0
	if rule.Action == "SELL" {
		sign = -1
	}
	px := rule.Stop + sign*v.ATRH // the rule's entry price (its stop is 1 ATR away)
	mk := func(name string, stop, target float64, hold int) *store.Proposal {
		c := *rule
		c.ID, c.Kind, c.Label, c.Winner, c.Detail = "", store.KindExitVariant, "", false, nil
		c.Stop, c.Target, c.MaxHoldMin = stop, target, hold
		c.Thesis = "exit variant " + name + " of: " + rule.Thesis
		setDetail(&c, "variant", name)
		return &c
	}
	out := []*store.Proposal{
		mk("stop_1_5atr", px-sign*1.5*v.ATRH, px+sign*2.25*v.ATRH, rule.MaxHoldMin),
		mk("stop_2atr", px-sign*2*v.ATRH, px+sign*3*v.ATRH, rule.MaxHoldMin),
	}
	swing := v.SwingLo
	if sign < 0 {
		swing = v.SwingHi
	}
	if swing > 0 && (px-swing)*sign > 0 && math.Abs(px-swing) <= 3*v.ATRH {
		stop := swing - sign*0.1*v.ATRH
		dist := math.Abs(px - stop)
		out = append(out, mk("stop_beyond_swing", stop, px+sign*1.5*dist, rule.MaxHoldMin))
	}
	out = append(out, mk("hold_8h", rule.Stop, rule.Target, 480))
	return out
}

// rotation picks a stable index from a round id.
func (e *Engine) live(typ string, data map[string]any) {
	if e.Live != nil {
		e.Live(typ, data)
	}
}

// entryKind is "now", "wait" (a conditional entry) or "" for no trade.
func entryKind(p *store.Proposal, bid, offer float64) string {
	if p.Action == "NONE" {
		return ""
	}
	if strings.Contains(readiness(p, bid, offer), "EXECUTE now") {
		return "now"
	}
	return "wait"
}

// decisionKind is a round's outcome as the floor stamps it.
func decisionKind(winner *store.Proposal, r *store.Round) string {
	switch {
	case winner == nil:
		return "NONE"
	case winner.Action == "NONE":
		return "NO_TRADE"
	case winner.Team == BaselineRule && r.LiveStatus == "":
		return "SHADOW" // the simple rule won: paper only
	case r.LiveStatus == "candidate":
		return "WAIT"
	}
	return "EXECUTE"
}

func rotation(id string, n int) int {
	if n <= 1 {
		return 0
	}
	h := 0
	for _, c := range id {
		h = h*31 + int(c)
		h &= 0x7fffffff
	}
	return h % n
}

// blindText is how proposals are shown to judges and the committee.
func blindText(ps []*store.Proposal, scores map[string]float64, bid, offer float64) string {
	var sb strings.Builder
	for _, p := range ps {
		if p.Action == "NONE" {
			fmt.Fprintf(&sb, "Proposal %s: NO TRADE (stay out of this market now), confidence %.2f.\nReasoning: %s\n", p.Label,
				p.Confidence, anonymize(p.Thesis))
		} else {
			fmt.Fprintf(&sb, "Proposal %s: %s, entry %s-%s, stop %s, target %s, max hold %d min, confidence %.2f.\n%s\nThesis: %s\n",
				p.Label, p.Action, num(p.EntryMin), num(p.EntryMax), num(p.Stop), num(p.Target), p.MaxHoldMin, p.Confidence,
				readiness(p, bid, offer), anonymize(p.Thesis))
		}
		if s, ok := scores[p.Label]; ok {
			fmt.Fprintf(&sb, "Judges' average grade: %.1f / 10\n", s)
		}
		sb.WriteString("\n")
	}
	return sb.String()
}

// watchWindow is how long a conditional proposal is watched for its entry:
// its own window when it has one (a ChatGPT submission's validity), else a
// candidate's lifetime.
func watchWindow(p *store.Proposal) string {
	mins := int(candidateTTL.Minutes())
	var d struct {
		Watch int `json:"watch_minutes"`
	}
	if json.Unmarshal(p.Detail, &d) == nil && d.Watch > 0 {
		mins = d.Watch
	}
	if mins%60 == 0 {
		return fmt.Sprintf("%d hours", mins/60)
	}
	return fmt.Sprintf("%.1f hours", float64(mins)/60)
}

// readiness says whether a proposal can enter at the current price or waits
// for its entry range (a conditional setup), and how far away that is.
func readiness(p *store.Proposal, bid, offer float64) string {
	side, px := "offer", offer
	if p.Action == "SELL" {
		side, px = "bid", bid
	}
	if px <= 0 {
		return "Entry readiness: unknown (no current price)."
	}
	if px >= p.EntryMin && px <= p.EntryMax {
		return fmt.Sprintf("Entry readiness: EXECUTE now (%s %s is inside the entry range).", side, num(px))
	}
	gap := p.EntryMin - px
	if px > p.EntryMax {
		gap = px - p.EntryMax
	}
	return fmt.Sprintf("Entry readiness: WAIT FOR ENTRY (conditional: %s %s, %s (%.2f%%) from the entry range; watched for up to %s).",
		side, num(px), num(gap), gap/px*100, watchWindow(p))
}

// RunRound runs one round on one market.
func (e *Engine) RunRound(ctx context.Context, uid string, b brokers.Client, pol Policy, st State, l Lineup, s Season,
	h Hit) (r *store.Round, err error) {
	ctx, span := tracing.Start(ctx, "round", tracing.S("epic", h.Epic), tracing.S("trigger", h.Trigger))
	defer func() {
		if r != nil {
			span.SetAttributes(tracing.S("round_id", r.ID), tracing.S("winner", r.WinnerTeam), tracing.S("live", r.LiveStatus),
				tracing.F("cost_usd", r.CostUSD))
		}
		tracing.End(span, err)
	}()
	return e.runRound(ctx, uid, b, pol, st, l, s, h)
}

func (e *Engine) runRound(ctx context.Context, uid string, b brokers.Client, pol Policy, st State, l Lineup, s Season,
	h Hit) (*store.Round, error) {
	m, err := b.Market(ctx, h.Epic)
	if err != nil {
		return nil, err
	}
	now := e.now()
	snap := shadow.MarketSnapshot(ctx, b, e.Intel, m, now) + "\n" + e.regimeLine(ctx, uid, h.Epic) +
		"Why this market now: " + h.Reason + "\n"
	r := &store.Round{UserID: uid, Season: s.Number, Epic: h.Epic, Trigger: h.Trigger, Status: "running", Snapshot: snap,
		Labels: map[string]string{}, TraceID: tracing.TraceID(ctx)}
	var teams []Team // none in rule-only mode
	for _, t := range l.Teams {
		if e.AI.Has(t.Discovery.Provider) && e.AI.Has(t.Confirmation.Provider) && !l.RuleOnly() {
			teams = append(teams, t)
		}
	}
	if len(teams) == 0 && !l.RuleOnly() {
		return nil, errors.New("no team has its provider configured")
	}
	// ChatGPT's submitted setup, if this round is for one, is a contender too.
	var cand *store.Candidate
	if h.CandidateID != "" {
		if c, err := e.Store.Candidate(ctx, h.CandidateID); err == nil && c.Status == CandQueued {
			cand = c
		}
	}
	contenders := make([]string, 0, len(teams)+1)
	for _, t := range teams {
		contenders = append(contenders, t.Name)
	}
	if cand != nil {
		contenders = append(contenders, ChatGPTTeam)
	}
	// The simple rule competes blind too, as a shadow contender (paper only):
	// would the committee pick it, and does AI improve it?
	base := e.baselines(ctx, b, r, uid, h, m)
	var ruleP *store.Proposal
	for _, x := range base {
		if x.Kind == store.KindRule {
			ruleP = x
			contenders = append(contenders, BaselineRule)
		}
	}
	// Random blind labels.
	for i := len(contenders) - 1; i > 0; i-- {
		j := randInt(i + 1)
		contenders[i], contenders[j] = contenders[j], contenders[i]
	}
	label := map[string]string{}
	for k, name := range contenders {
		lb := string(rune('A' + k))
		label[name] = lb
		r.Labels[lb] = name
	}
	if err := e.Store.SaveRound(ctx, r); err != nil {
		return nil, err
	}
	for _, x := range base {
		x.RoundID = r.ID // built before the round had its id
	}
	e.live("round.started", map[string]any{"round_id": r.ID, "epic": r.Epic, "trigger": r.Trigger, "teams": contenders})

	// Teams think independently, in parallel, on the same snapshot.
	props := make([]*store.Proposal, len(teams))
	originals := make([]*store.Proposal, len(teams))
	var wg sync.WaitGroup
	for i, t := range teams {
		wg.Add(1)
		go func() {
			defer wg.Done()
			props[i], originals[i] = e.teamProposal(ctx, uid, r, t, snap, m)
			props[i].Label = label[t.Name]
		}()
	}
	wg.Wait()
	if cand != nil {
		cp := e.chatgptProposal(ctx, uid, l, r, cand, snap, m.Bid, m.Offer)
		cp.Label = label[ChatGPTTeam]
		props = append(props, cp)
		cand.RoundID = r.ID
		cand.Log(now, CandInRound, "competing in round "+r.ID)
		_ = e.Store.UpdateCandidate(ctx, cand)
	}
	sort.Slice(props, func(i, j int) bool { return props[i].Label < props[j].Label })
	var trading []*store.Proposal
	teamActions := []map[string]any{}
	for _, p := range props {
		r.CostUSD += p.CostUSD
		if p.Action != "NONE" {
			trading = append(trading, p)
		}
		teamActions = append(teamActions, map[string]any{"team": p.Team, "action": p.Action, "valid": p.Valid,
			"entry": entryKind(p, m.Bid, m.Offer)})
	}
	e.live("round.proposals", map[string]any{"round_id": r.ID, "epic": r.Epic, "proposals": teamActions})

	// Contenders: every valid answer, trade or abstention. "No trade" is a
	// decision that competes: it can be graded, chosen and credited.
	var answers []*store.Proposal
	for _, p := range props {
		if p.Valid {
			answers = append(answers, p)
		}
	}
	if ruleP != nil {
		ruleP.Label = label[BaselineRule]
		ruleP.Confidence = 0.5
		ruleP.Thesis = SetupName(h.Setup) + ": " + h.Reason
		if h.Setup != "" {
			setDetail(ruleP, "setup", h.Setup)
		}
		answers = append(answers, ruleP)
		sort.Slice(answers, func(i, j int) bool { return answers[i].Label < answers[j].Label })
	}
	var ruleStudy []*store.Proposal
	if l.RuleOnly() && ruleP != nil && ruleP.Action != "NONE" {
		// The shadow manager's copy: managed like the live trade would be,
		// measured against the untouched rule trade.
		c := *ruleP
		c.ID, c.Kind, c.Label, c.Winner, c.Detail = "", store.KindRuleManaged, "", false, nil
		setDetail(&c, "study_team", ShadowTeam)
		setDetail(&c, "shadow", true)
		ruleStudy = []*store.Proposal{&c}
	}
	if !l.V2() { // season 2 stops the rule study (its AI calls cost more than they told)
		ruleStudy = e.ruleStudy(ctx, uid, r, l, ruleP, snap, m)
	}

	var winner *store.Proposal
	deciderProvider := ""
	scores := map[string][]float64{}
	judgeDetail := map[string]any{}
	if l.V2() {
		// Season 2: no judges or committees; the champion's confirmed idea is
		// the round's pick (paper for every other idea, as always).
		winner = e.championPick(ctx, uid, s, answers)
		if l.RuleOnly() {
			winner = nil
			if ruleP != nil && ruleP.Valid && ruleP.Action != "NONE" {
				winner = ruleP
			}
		}
		if winner != nil {
			winner.Winner = true
			r.WinnerTeam = winner.Team
		}
	} else {
		// Blind cross-judging: each team's judge grades the other teams' answers.
		if len(trading) > 0 || ruleP != nil {
			for _, t := range l.Teams {
				if !e.AI.Has(t.Judge.Provider) {
					continue
				}
				var others []*store.Proposal
				for _, p := range answers {
					if p.Team != t.Name {
						others = append(others, p)
					}
				}
				if len(others) == 0 {
					continue
				}
				res, err := e.AI.Call(ctx, t.Judge, ai.Request{Agent: t.Name + ":judge", Trace: r.ID, System: judgeSystem,
					Prompt: snap + "\n\nProposals:\n" + blindText(others, nil, m.Bid, m.Offer), Schema: judgeSchema, MaxTokens: 3000, Timeout: 90 * time.Second})
				e.record(ctx, uid, r.ID, t.Name+":judge", r.Epic, res, err)
				r.CostUSD += res.CostUSD
				if err != nil {
					continue
				}
				var out struct {
					Scores []struct {
						Label          string `json:"label"`
						Groundedness   int    `json:"groundedness"`
						Logic          int    `json:"logic"`
						RiskDiscipline int    `json:"risk_discipline"`
						Consist        int    `json:"consistency"`
						Comment        string `json:"comment"`
					} `json:"scores"`
				}
				if json.Unmarshal(res.JSON, &out) != nil {
					continue
				}
				var mine []any
				for _, sc := range out.Scores {
					var ok bool
					for _, p := range others {
						ok = ok || p.Label == sc.Label
					}
					if !ok {
						continue
					}
					avg := float64(sc.Groundedness+sc.Logic+sc.RiskDiscipline+sc.Consist) / 4
					scores[sc.Label] = append(scores[sc.Label], math.Min(10, math.Max(0, avg)))
					mine = append(mine, sc)
				}
				judgeDetail[t.Name] = mine
			}
		}
		avgScore := map[string]float64{}
		for _, p := range answers {
			if v := scores[p.Label]; len(v) > 0 {
				var sum float64
				for _, x := range v {
					sum += x
				}
				a := round(sum/float64(len(v)), 2)
				avgScore[p.Label] = a
				p.JudgeScore = &a
			}
		}

		// The committee panel: one committee per provider decides independently
		// on the same blind proposals; which one's decision counts rotates by
		// round, the others are recorded as shadow committees for comparison.
		panel := l.Committees
		if (len(trading) > 0 || ruleP != nil) && len(panel) > 0 {
			labels := make([]string, len(answers))
			for i, p := range answers {
				labels[i] = p.Label
			}
			type pick struct {
				Route   ai.Route        `json:"route"`
				Answer  json.RawMessage `json:"answer,omitempty"`
				Error   string          `json:"error,omitempty"`
				Winner  string          `json:"winner"`
				Decides bool            `json:"decides"`
			}
			picks := make([]pick, len(panel))
			decider := rotation(r.ID, len(panel))
			var wg sync.WaitGroup
			var costMu sync.Mutex
			for i, cr := range panel {
				if !e.AI.Has(cr.Provider) {
					picks[i] = pick{Route: cr, Error: "provider not configured"}
					continue
				}
				wg.Add(1)
				go func() {
					defer wg.Done()
					res, err := e.AI.Call(ctx, cr, ai.Request{Agent: "committee", Trace: r.ID, System: committeeSystem,
						Prompt: snap + "\n\nProposals:\n" + blindText(answers, avgScore, m.Bid, m.Offer), Schema: committeeSchema(labels), MaxTokens: 8000})
					e.record(ctx, uid, r.ID, "committee", r.Epic, res, err)
					picks[i] = pick{Route: cr, Answer: res.JSON}
					costMu.Lock()
					r.CostUSD += res.CostUSD
					costMu.Unlock()
					if err != nil {
						picks[i].Error = clipText(err.Error(), 200)
						return
					}
					var out struct {
						Winner string `json:"winner"`
					}
					_ = json.Unmarshal(res.JSON, &out)
					picks[i].Winner = out.Winner
				}()
			}
			wg.Wait()
			// The rotating decider; if it failed, the next committee that answered.
			for k := 0; k < len(panel); k++ {
				i := (decider + k) % len(panel)
				if picks[i].Error == "" && len(picks[i].Answer) > 0 {
					decider = i
					break
				}
			}
			picks[decider].Decides = true
			deciderProvider = panel[decider].Provider
			r.Committee, _ = json.Marshal(map[string]any{"decider": panel[decider].Provider, "panel": picks})
			var out struct {
				Winner  string `json:"winner"`
				Ranking []struct {
					Label string  `json:"label"`
					Score float64 `json:"score"`
				} `json:"ranking"`
			}
			if json.Unmarshal(picks[decider].Answer, &out) == nil {
				cs := map[string]float64{}
				for _, rk := range out.Ranking {
					cs[rk.Label] = rk.Score
				}
				for _, p := range answers {
					if v, ok := cs[p.Label]; ok {
						v := v
						p.CommitteeScore = &v
					}
					if p.Label == out.Winner {
						winner = p
					}
				}
				// A tie with the champion's proposal goes to the champion.
				if winner != nil {
					champ := e.champion(ctx, uid, s)
					for _, p := range answers {
						if p != winner && p.Team == champ && p.CommitteeScore != nil && winner.CommitteeScore != nil &&
							*p.CommitteeScore == *winner.CommitteeScore {
							winner = p
						}
					}
				}
			}
		}
		if winner != nil {
			winner.Winner = true
			r.WinnerTeam = winner.Team
		}
		// When the simple rule wins, record the AI proposal the committee ranked
		// best without it, so the committee's own results stay comparable.
		if winner != nil && winner.Team == BaselineRule {
			var best *store.Proposal
			for _, p := range answers {
				if p.Team != BaselineRule && p.CommitteeScore != nil && (best == nil || *p.CommitteeScore > *best.CommitteeScore) {
					best = p
				}
			}
			var c map[string]any
			_ = json.Unmarshal(r.Committee, &c)
			if c == nil {
				c = map[string]any{}
			}
			if best != nil {
				setDetail(best, "ai_only_pick", true)
				c["ai_only_pick"] = map[string]any{"label": best.Label, "team": best.Team}
			} else {
				c["ai_only_pick"] = nil
			}
			r.Committee, _ = json.Marshal(c)
		}

	}

	// Paper trades for every trading proposal (the winner's too), every
	// counterfactual discovery idea, every forced setup of a team that said
	// NONE and both baselines, at the live bid/offer.
	// Each team trade also gets an unmanaged twin to measure the manager.
	q, qerr := b.Quote(ctx, r.Epic)
	var extra []*store.Proposal
	for _, o := range originals {
		if o != nil {
			extra = append(extra, o)
		}
	}
	extra = append(extra, base...)
	extra = append(extra, ruleStudy...)
	for _, p := range append(append([]*store.Proposal{}, trading...), extra...) {
		openPaper(p, q, qerr, now)
	}
	for _, p := range trading {
		if p.PaperStatus == "open" || p.PaperStatus == "waiting" {
			twin := *p
			twin.ID, twin.Kind, twin.Label, twin.Winner, twin.Detail = "", store.KindUnmanaged, "", false, nil
			// the twin enters exactly when its team trade does
			var d map[string]any
			_ = json.Unmarshal(p.Detail, &d)
			for _, k := range []string{"not_before", "wait_minutes", "candidate_id"} {
				if v, ok := d[k]; ok {
					setDetail(&twin, k, v)
				}
			}
			setDetail(&twin, "twin_of", p.ID)
			twin.JudgeScore, twin.CommitteeScore, twin.CostUSD, twin.LatencyMs = nil, nil, 0, 0
			extra = append(extra, &twin)
		}
	}
	// What each paper trade would have risked at the Risk Engine's size, so
	// its result can be shown in money.
	if rb, err := newRiskBasis(ctx, b, m); err == nil {
		for _, p := range append(append([]*store.Proposal{}, trading...), extra...) {
			if p.PaperStatus == "open" || p.PaperStatus == "waiting" {
				entry := p.Entry
				if entry == 0 {
					entry = (p.EntryMin + p.EntryMax) / 2
				}
				setRisk(p, rb.risk(pol, p.Epic, entry, p.Stop), rb.ccy)
			}
		}
	}
	detail, _ := json.Marshal(map[string]any{"judges": judgeDetail})
	for _, p := range props {
		if p.Team != "" && len(judgeDetail) > 0 {
			var d map[string]any
			_ = json.Unmarshal(p.Detail, &d)
			if d == nil {
				d = map[string]any{}
			}
			d["round_judges"] = json.RawMessage(detail)
			p.Detail, _ = json.Marshal(d)
		}
		if err := e.Store.SaveProposal(ctx, p); err != nil {
			return r, err
		}
	}
	for _, p := range extra {
		if err := e.Store.SaveProposal(ctx, p); err != nil {
			return r, err
		}
	}

	// Live: the round winner goes through the Risk Engine and the Execution Service.
	r.LiveStatus = "skipped"
	switch {
	case winner == nil:
		r.LiveNote = "no proposal chosen"
	case winner.Action == "NONE":
		r.LiveNote = winner.Team + "'s decision not to trade was chosen"
	case winner.Team == BaselineRule && !l.RuleOnly():
		r.LiveNote = "the simple rule's idea was chosen (shadow contender: paper only)"
	case winner.Team == BaselineRule && h.Setup != "" && !pol.setupLive(h.Setup):
		r.LiveStatus, r.LiveNote = "skipped", strings.ToLower(SetupName(h.Setup))+" is a paper-only setup; paper only"
	case winner.Team == BaselineRule && pol.OneRuleTradePerMarketDay && e.ruleTradedToday(ctx, uid, pol, r, winner.Action):
		r.LiveStatus, r.LiveNote = "skipped", fmt.Sprintf("the rule already traded %s %s today (one trade per market and direction per day); paper only",
			strings.ToLower(winner.Action), r.Epic)
	case st.Mode != ModeLive:
		r.LiveNote = "paper mode"
	default:
		e.liveOrCandidate(ctx, uid, b, pol, r, winner)
	}
	if cand != nil {
		var cp *store.Proposal
		for _, p := range props {
			if p.Team == ChatGPTTeam {
				cp = p
			}
		}
		switch {
		case cp != nil && !cp.Valid:
			// It never competed: requeue it for the next pass (up to 3
			// tries), then record an operational failure, not a loss.
			tries := 0
			for _, h := range cand.History {
				if h.Status == CandInRound {
					tries++
				}
			}
			if tries < 3 && e.now().Before(cand.ExpiresAt) {
				cand.Log(e.now(), CandQueued, "requeued after an operational failure ("+clipText(cp.Thesis, 200)+")")
				_ = e.Store.UpdateCandidate(ctx, cand)
				var q []Hit
				_, _ = e.Store.Setting(ctx, uid, "autopilot_queue", &q)
				q = append(q, Hit{Epic: cand.Epic, Reason: "ChatGPT's setup (retry)", Trigger: "chatgpt", CandidateID: cand.ID})
				_ = e.Store.PutSetting(ctx, uid, "autopilot_queue", q)
			} else {
				cand.Log(e.now(), CandOperational, "could not be confirmed after "+fmt.Sprint(tries)+" tries: "+clipText(cp.Thesis, 200))
				_ = e.Store.UpdateCandidate(ctx, cand)
			}
		case winner == nil || winner.Team != ChatGPTTeam || st.Mode != ModeLive:
			note := "not chosen by the committee"
			if winner != nil && winner.Team == ChatGPTTeam {
				note = "chosen, paper mode"
			}
			cand.Log(e.now(), CandNotChosen, note+"; its paper result is tracked as team chatgpt")
			_ = e.Store.UpdateCandidate(ctx, cand)
		}
	}
	if !l.V2() { // season 2 stops the per-round AI evaluators
		r.CostUSD += e.evaluateRound(ctx, uid, l, r, props)
	}
	r.Status = "decided"
	if err := e.Store.SaveRound(ctx, r); err != nil {
		return r, err
	}
	decided := map[string]any{"round_id": r.ID, "epic": r.Epic, "decision": decisionKind(winner, r), "committee": deciderProvider,
		"labels": r.Labels}
	if winner != nil {
		decided["winner_team"], decided["winner_label"] = winner.Team, winner.Label
	}
	e.live("round.decided", decided)
	e.announce(ctx, uid, r, props, winner)
	return r, nil
}

// LiveOutsideEntry: the price left the entry range before the order went out.
const LiveOutsideEntry = "outside_entry"

// OverrideAction is the approval that lets one autopilot trade exceed the
// margin or daily-loss limit. Normal trades never ask.
const OverrideAction = "autopilot_override"

type overrideData struct {
	RoundID    string   `json:"round_id"`
	Exceptions []string `json:"exceptions"`
}

// goLive sends a round winner to the Risk Engine and the Execution Service.
// attempt distinguishes later tries of the same round (a candidate's
// re-checks) so each gets its own idempotency key.
func (e *Engine) goLive(ctx context.Context, uid string, b brokers.Client, pol Policy, r *store.Round, w *store.Proposal, attempt string) {
	r.LiveAttempt = attempt
	v, err := e.liveOpen(ctx, uid, b, pol, r, w, nil)
	if err != nil || v == nil || v.Allowed || len(v.Reasons) > 0 || len(v.Exceptions) == 0 {
		return
	}
	// Only the overridable limits stand in the way: ask for the passkey.
	if e.Approve == nil {
		return
	}
	summary := append([]string{fmt.Sprintf("%s %s %s, stop %s, target %s (%s's idea, round %s)", w.Action, num(v.Size), w.Epic,
		num(w.Stop), num(w.Target), w.Team, r.ID)}, v.ExceptionMsg...)
	p, err := e.Approve.RequestAction(ctx, uid, OverrideAction, "Autopilot: trade despite "+strings.Join(v.Exceptions, " and "),
		summary, []string{"Approving sends this one trade even though it exceeds the limits above."},
		overrideData{RoundID: r.ID, Exceptions: v.Exceptions})
	if err != nil {
		r.LiveNote += "; approval request failed: " + err.Error()
		return
	}
	r.LiveStatus = "awaiting_approval"
	r.LiveNote = strings.Join(v.ExceptionMsg, "; ") + ". Approve within 5 minutes: " + p.ApprovalURL
	e.publish(ctx, uid, "autopilot_approval", "Autopilot trade needs your passkey",
		fmt.Sprintf("%s's %s %s is blocked only by: %s. Approve it within 5 minutes (it expires otherwise): %s",
			w.Team, w.Action, w.Epic, strings.Join(v.ExceptionMsg, "; "), p.ApprovalURL), w.Epic)
}

// liveOpen checks hedging and risk, then executes. It records the outcome on
// the round and returns the risk verdict.
// dayStartEquity is the account's equity when the day began (policy time
// zone), recorded the first time it is asked for each day.
func (e *Engine) dayStartEquity(ctx context.Context, uid string, b brokers.Client, pol Policy) float64 {
	loc, err := time.LoadLocation(pol.Timezone)
	if err != nil {
		loc = time.UTC
	}
	day := e.now().In(loc).Format("2006-01-02")
	var ds struct {
		Day    string  `json:"day"`
		Equity float64 `json:"equity"`
	}
	if ok, _ := e.Store.Setting(ctx, uid, "autopilot_day_start", &ds); ok && ds.Day == day && ds.Equity > 0 {
		return ds.Equity
	}
	accts, err := b.Accounts(ctx)
	if err != nil {
		return 0
	}
	var a capital.Account
	for _, x := range accts {
		if x.Preferred || a.ID == "" {
			a = x
		}
	}
	if a.Balance <= 0 {
		return 0
	}
	ds.Day, ds.Equity = day, round(a.Balance, 2) // balance is already the account value
	_ = e.Store.PutSetting(ctx, uid, "autopilot_day_start", ds)
	return ds.Equity
}

func (e *Engine) liveOpen(ctx context.Context, uid string, b brokers.Client, pol Policy, r *store.Round, w *store.Proposal,
	overrides []string) (*Verdict, error) {
	// One live order at a time: rounds run in parallel, and each must see the
	// positions (and the daily loss room) the previous one used.
	e.liveMu.Lock()
	defer e.liveMu.Unlock()
	if prefs, err := b.Preferences(ctx); err != nil || prefs == nil || !prefs.HedgingMode {
		r.LiveStatus, r.LiveNote = "refused", "hedging mode is off or unreadable on the account; the autopilot trades only with hedging on"
		return nil, errors.New(r.LiveNote)
	}
	pnl, trades, err := todayPnL(ctx, b, pol, e.now())
	if err != nil {
		r.LiveStatus, r.LiveNote = "failed", "can't read today's P&L: "+err.Error()
		return nil, err
	}
	entry := (w.EntryMin + w.EntryMax) / 2
	t0 := time.Now()
	v, err := Evaluate(ctx, b, pol, Proposal{Epic: w.Epic, Direction: w.Action, Entry: entry, Stop: w.Stop, Target: w.Target,
		Overrides: overrides, DayStartEquity: e.dayStartEquity(ctx, uid, b, pol)}, pnl, trades, e.now())
	if v != nil {
		_ = e.Store.SaveRiskCheck(ctx, &store.RiskCheck{UserID: uid, RoundID: r.ID, ProposalID: w.ID, Epic: w.Epic,
			Direction: w.Action, Allowed: v.Allowed, Verdict: v, Overrides: overrides, LatencyUs: time.Since(t0).Microseconds()})
	}
	if err != nil {
		r.LiveStatus, r.LiveNote = "failed", "risk check: "+err.Error()
		return nil, err
	}
	if !v.Allowed {
		r.LiveStatus = "refused"
		r.LiveNote = strings.Join(append(append([]string{}, v.Reasons...), v.ExceptionMsg...), "; ")
		return v, nil
	}
	x, err := e.Exec.Open(ctx, b, OpenOrder{UserID: uid, Key: "round:" + r.ID + r.LiveAttempt, CandidateID: w.ID, Epic: w.Epic,
		Direction: w.Action, Size: v.Size, Stop: w.Stop, Target: w.Target, EntryMin: w.EntryMin, EntryMax: w.EntryMax})
	if err != nil {
		r.LiveStatus, r.LiveNote = "failed", err.Error()
		if x != nil && x.Status == ExecUnknown {
			r.LiveStatus = "unknown"
		}
		// The price moved out of the range between the decision and the order:
		// a market condition, not a failure; the idea waits for its price again.
		if strings.Contains(err.Error(), "outside the entry range") {
			r.LiveStatus = LiveOutsideEntry
		}
		return v, err
	}
	r.LiveStatus, r.LiveDealID, r.LiveSize, r.LiveRisk, r.LiveEntry = "open", x.DealID, v.Size, v.RiskAcct, x.ExecutedPrice
	e.emit(ctx, store.EvPositionOpened, r.ID, uid, map[string]any{"epic": r.Epic, "team": w.Team, "deal_id": x.DealID,
		"size": v.Size, "entry": x.ExecutedPrice, "stop": w.Stop, "target": w.Target, "risk_pct": v.RiskPct})
	r.LiveNote = fmt.Sprintf("risking %.2f %s (%.2f%%), slippage %s", v.RiskAcct, v.Currency, v.RiskPct, num(x.Slippage))
	if len(overrides) > 0 {
		r.LiveNote += "; approved over " + strings.Join(overrides, " and ")
	}
	return v, nil
}

// ApproveOverride runs after the passkey approves an override: the round's
// winner is checked again with only the approved limits waived, then sent.
func (e *Engine) ApproveOverride(ctx context.Context, uid string, data json.RawMessage) (string, error) {
	var d overrideData
	if err := json.Unmarshal(data, &d); err != nil {
		return "", err
	}
	r, err := e.Store.Round(ctx, d.RoundID)
	if err != nil {
		return "", err
	}
	if r.UserID != uid || r.LiveStatus != "awaiting_approval" {
		return "", errors.New("this autopilot trade is no longer waiting for approval")
	}
	st, err := loadState(ctx, e.Store, uid)
	if err != nil {
		return "", err
	}
	if st.Mode != ModeLive {
		return "", errors.New("the autopilot is not LIVE anymore")
	}
	w := e.winner(ctx, r)
	if w == nil {
		return "", errors.New("round has no winner")
	}
	b, err := e.Brokers.For(ctx, uid)
	if err != nil {
		return "", err
	}
	pol, err := loadPolicy(ctx, e.Store, uid)
	if err != nil {
		return "", err
	}
	v, lerr := e.liveOpen(ctx, uid, b, pol, r, w, d.Exceptions)
	if err := e.Store.SaveRound(ctx, r); err != nil {
		return "", err
	}
	if lerr != nil {
		return "", lerr
	}
	if v != nil && !v.Allowed {
		return "", errors.New("still refused: " + r.LiveNote)
	}
	return fmt.Sprintf("Autopilot opened %s %s %s (%s).", w.Action, num(r.LiveSize), r.Epic, r.LiveNote), nil
}

// todayPnL is realized trading P&L and funding since the policy's local midnight.
func todayPnL(ctx context.Context, b brokers.Client, pol Policy, now time.Time) (float64, int, error) {
	loc, err := time.LoadLocation(pol.Timezone)
	if err != nil {
		loc = time.UTC
	}
	lt := now.In(loc)
	day := time.Date(lt.Year(), lt.Month(), lt.Day(), 0, 0, 0, 0, loc)
	txs, err := b.Transactions(ctx, day.UTC(), now.UTC())
	if err != nil {
		return 0, 0, err
	}
	var pnl float64
	n := 0
	for _, t := range txs {
		switch strings.ToUpper(t.Type) {
		case "TRADE":
			pnl += t.Amount
			n++
		case "SWAP":
			pnl += t.Amount
		}
	}
	return pnl, n, nil
}

func (e *Engine) announce(ctx context.Context, uid string, r *store.Round, props []*store.Proposal, w *store.Proposal) {
	var lines []string
	for _, p := range props {
		line := fmt.Sprintf("%s (%s): %s", p.Team, p.Label, p.Action)
		if p.Action != "NONE" {
			line += fmt.Sprintf(" stop %s target %s", num(p.Stop), num(p.Target))
			if p.JudgeScore != nil {
				line += fmt.Sprintf(", judges %.1f", *p.JudgeScore)
			}
			if p.PaperStatus == "missed" {
				line += " (paper missed: " + p.ExitReason + ")"
			}
		}
		lines = append(lines, line)
	}
	title := fmt.Sprintf("Round on %s: no trade", r.Epic)
	if w != nil {
		title = fmt.Sprintf("Round on %s: %s's %s won", r.Epic, w.Team, w.Action)
	}
	text := strings.Join(lines, "\n") + "\nLive: " + r.LiveStatus
	if r.LiveNote != "" {
		text += " (" + r.LiveNote + ")"
	}
	e.publish(ctx, uid, "autopilot_round", title, text, r.Epic)
}

// budgetEvents emits budget.threshold.reached once a month per provider
// when its spend passes 80% of its monthly budget.
func (e *Engine) budgetEvents(ctx context.Context, uid string, l Lineup, now time.Time) {
	month := now.UTC().Format("2006-01")
	var sent map[string]string
	_, _ = e.Store.Setting(ctx, uid, "autopilot_budget_events", &sent)
	if sent == nil {
		sent = map[string]string{}
	}
	changed := false
	for p, budget := range l.Budgets {
		if budget <= 0 || sent[p] == month {
			continue
		}
		spent, err := e.Store.ProviderCost(ctx, p, ai.MonthStart(now))
		if err != nil || spent < 0.8*budget {
			continue
		}
		e.emit(ctx, store.EvBudgetThreshold, p, uid, map[string]any{"provider": p, "spent_usd": round(spent, 2),
			"budget_usd": budget, "month": month})
		sent[p], changed = month, true
	}
	if changed {
		_ = e.Store.PutSetting(ctx, uid, "autopilot_budget_events", sent)
	}
}

// championPick (season 2) is the round's pick: the champion's valid trading
// idea, or none. Until a team qualifies as champion in the season, the
// starting champion chosen at the season's approval (from the previous
// season's evidence) leads.
func (e *Engine) championPick(ctx context.Context, uid string, s Season, answers []*store.Proposal) *store.Proposal {
	champ := e.champion(ctx, uid, s)
	if champ == "" {
		champ = s.StartChampion
	}
	if champ == "" {
		return nil
	}
	for _, p := range answers {
		if p.Team == champ && p.Valid && p.Action != "NONE" {
			return p
		}
	}
	return nil
}

// ruleTradedToday says whether the screener rule already opened a live trade
// on this round's market in this direction today (policy time zone),
// ChatGPT's and the owner's own trades aside.
func (e *Engine) ruleTradedToday(ctx context.Context, uid string, pol Policy, r *store.Round, direction string) bool {
	loc, err := time.LoadLocation(pol.Timezone)
	if err != nil {
		loc = time.UTC
	}
	lt := e.now().In(loc)
	rs, err := e.Store.Rounds(ctx, uid, time.Date(lt.Year(), lt.Month(), lt.Day(), 0, 0, 0, 0, loc), "", 1000)
	if err != nil {
		return false
	}
	for _, x := range rs {
		if x.ID == r.ID || x.Epic != r.Epic || x.WinnerTeam != BaselineRule || x.LiveDealID == "" {
			continue
		}
		ps, err := e.Store.Proposals(ctx, store.ProposalFilter{RoundID: x.ID, Kind: store.KindRule})
		if err != nil {
			continue
		}
		for _, p := range ps {
			if p.Winner && p.Action == direction {
				return true
			}
		}
	}
	return false
}
