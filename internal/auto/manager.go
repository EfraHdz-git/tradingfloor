package auto

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/EfraHdz-git/tradingbud/internal/ai"
	"github.com/EfraHdz-git/tradingbud/internal/brokers"
	"github.com/EfraHdz-git/tradingbud/internal/capital"
	"github.com/EfraHdz-git/tradingbud/internal/shadow"
	"github.com/EfraHdz-git/tradingbud/internal/store"
	"github.com/EfraHdz-git/tradingbud/internal/tracing"
)

// Position management. Code decides only *when* to ask: when a position
// first reaches 50%, 70% or 90% of the way to its target, and otherwise at
// most once an hour. The owning team's manager agent decides HOLD, MOVE_STOP
// or CLOSE; the Risk Engine's rule (a stop only moves in the trade's favour,
// stays behind the price with the broker's minimum distance) is checked here,
// and the Execution Service applies it. The winner's live position gets the
// same decision as its paper twin, so live and paper stay comparable.

var milestones = []float64{0.5, 0.7, 0.9}

const (
	managerEvery      = 60 * time.Minute
	managerMaxReviews = 8 // per position, besides the milestones
	managerPerPass    = 6 // cost control
)

type managerDecision struct {
	Action    string  `json:"action"` // HOLD, MODIFY_PROTECTION, CLOSE
	NewStop   float64 `json:"new_stop"`
	NewTarget float64 `json:"new_target"`
	Reason    string  `json:"reason"`
}

// progress is how far price has moved toward the target (1 = at the target).
func progress(p *store.Proposal, exitPx float64) float64 {
	sign := 1.0
	if p.Action == "SELL" {
		sign = -1
	}
	target := p.Target
	if p.InitTarget != 0 {
		target = p.InitTarget // milestones measure against the original target
	}
	d := (target - p.Entry) * sign
	if d <= 0 {
		return 0
	}
	return (exitPx - p.Entry) * sign / d
}

// eventTrigger returns a one-time trigger key and its description when a
// meaningful event calls for a review (spec §10): profit giveback, a break
// of the hourly structure behind the trade, a high-impact release within the
// hour, or a volatility shock. Triggers already reviewed are skipped.
func (e *Engine) eventTrigger(ctx context.Context, p *store.Proposal, v *marketView, prog float64, now time.Time) (string, string) {
	seen := func(k string) bool { return strings.Contains(","+p.Triggers+",", ","+k+",") }
	if p.PeakProgress >= 0.4 && prog <= p.PeakProgress-0.25 {
		k := fmt.Sprintf("giveback:%.1f", p.PeakProgress)
		if !seen(k) {
			return k, fmt.Sprintf("profit giveback: it reached %.0f%% of the target and is back to %.0f%%", p.PeakProgress*100, prog*100)
		}
	}
	if v != nil {
		mid := (v.Bid + v.Offer) / 2
		if p.Action == "BUY" && v.SwingLo > 0 && mid < v.SwingLo {
			if k := "structure:" + num(v.SwingLo); !seen(k) {
				return k, "market structure break: price fell below the last hourly swing low " + num(v.SwingLo)
			}
		}
		if p.Action == "SELL" && v.SwingHi > 0 && mid > v.SwingHi {
			if k := "structure:" + num(v.SwingHi); !seen(k) {
				return k, "market structure break: price rose above the last hourly swing high " + num(v.SwingHi)
			}
		}
		if v.ATR15 > 0 && v.LastRange >= 2.5*v.ATR15 {
			if k := "volatility:" + now.UTC().Format("2006010215"); !seen(k) {
				return k, fmt.Sprintf("volatility shock: the last 15-minute bar was %.1fx its average range", v.LastRange/v.ATR15)
			}
		}
	}
	if e.Intel != nil {
		cur := []string{"USD"}
		if len(p.Epic) == 6 && !strings.Contains(p.Epic, "_") {
			cur = []string{p.Epic[:3], p.Epic[3:]}
		}
		if cal, err := e.Intel.EconomicCalendar(ctx, cur, "high"); err == nil {
			for _, ev := range cal.Events {
				if d := ev.Time.Sub(now); d > 0 && d <= time.Hour {
					if k := "event:" + ev.Time.UTC().Format("200601021504"); !seen(k) {
						return k, fmt.Sprintf("economic event approaching: %s %s at %s UTC", ev.Currency, ev.Title,
							ev.Time.UTC().Format("15:04"))
					}
				}
			}
		}
	}
	return "", ""
}

func milestoneLevel(prog float64) int {
	n := 0
	for _, m := range milestones {
		if prog >= m {
			n++
		}
	}
	return n
}

// reviewDue says whether the manager should be asked now: at a new
// milestone, and hourly only for positions that are live (the round winner
// and its paper twin) — paper-only positions rely on milestones and event
// triggers, which keeps the manager's cost proportionate.
func reviewDue(p *store.Proposal, prog float64, now time.Time) bool {
	if milestoneLevel(prog) > p.Milestone {
		return true
	}
	if !p.Winner {
		return false
	}
	last := p.CreatedAt
	if p.LastReviewAt != nil {
		last = *p.LastReviewAt
	}
	return p.Reviews < managerMaxReviews && now.Sub(last) >= managerEvery
}

// weekendDue: every open position gets one review in the hour before the Friday close.
func weekendDue(p *store.Proposal, now time.Time) bool {
	if !inWeekendReview(now) {
		return false
	}
	start := FridayClose(now).Add(-weekendReviewWindow)
	return p.LastReviewAt == nil || p.LastReviewAt.Before(start)
}

func fundingLine(f *float64) string {
	if f == nil {
		return "Overnight funding for this side: not published.\n"
	}
	what := "you pay"
	if *f > 0 {
		what = "you are paid"
	}
	return fmt.Sprintf("Overnight funding for this side: %+.4f%% of the position value per night (%s).\n", *f, what)
}

// checkTarget: a new take-profit must stay beyond the price, by at least the
// broker's minimum distance, in the trade's favour.
func checkTarget(p *store.Proposal, m *capital.MarketRules, newTarget, exitPx float64) error {
	sign := 1.0
	if p.Action == "SELL" {
		sign = -1
	}
	room := (newTarget - exitPx) * sign
	min := m.Offer - m.Bid
	if m.MinStopDistance > 0 && (m.StopDistanceUnit == "" || m.StopDistanceUnit == "POINTS") {
		min = math.Max(min, m.MinStopDistance)
	}
	if room < min {
		return fmt.Errorf("target %s is not beyond the price %s by the minimum %s", num(newTarget), num(exitPx), num(min))
	}
	return nil
}

// checkStop applies the risk rule for a stop move.
func checkStop(p *store.Proposal, m *capital.MarketRules, newStop, exitPx float64) error {
	sign := 1.0
	if p.Action == "SELL" {
		sign = -1
	}
	if (newStop-p.Stop)*sign <= 0 {
		return fmt.Errorf("a stop may only move in the trade's favour (current %s, proposed %s)", num(p.Stop), num(newStop))
	}
	room := (exitPx - newStop) * sign
	min := m.Offer - m.Bid
	if m.MinStopDistance > 0 && (m.StopDistanceUnit == "" || m.StopDistanceUnit == "POINTS") {
		min = math.Max(min, m.MinStopDistance)
	}
	if room < min {
		return fmt.Errorf("stop %s is too close to the price %s (minimum %s)", num(newStop), num(exitPx), num(min))
	}
	return nil
}

// Manage asks each due position's manager and applies its decision.
func (e *Engine) Manage(ctx context.Context, uid string, b brokers.Client, l Lineup) (int, float64, []string) {
	ctx, span := tracing.Start(ctx, "manager.pass")
	defer span.End()
	open, err := e.Store.Proposals(ctx, store.ProposalFilter{UserID: uid, PaperStatus: "open", Kind: store.KindTeam})
	if err != nil {
		return 0, 0, []string{err.Error()}
	}
	// the simple rule's managed copies, each managed by its study team's manager
	if rm, err := e.Store.Proposals(ctx, store.ProposalFilter{UserID: uid, PaperStatus: "open", Kind: store.KindRuleManaged}); err == nil {
		open = append(open, rm...)
	}
	teams := map[string]Team{}
	for _, t := range l.Retired {
		teams[t.Name] = t
	}
	for _, t := range l.Teams {
		teams[t.Name] = t
	}
	if l.RuleOnly() {
		// The shadow manager manages the paper copies of the rule's trades.
		teams[ShadowTeam] = Team{Name: ShadowTeam, Manager: l.ShadowManager}
	}
	now := e.now().UTC()
	var n int
	var cost float64
	var errs, notes []string
	views := map[string]*marketView{}
	var asked []string // reviews requested from the chat
	_, _ = e.Store.Setting(ctx, uid, "autopilot_review_queue", &asked)
	requested := map[string]bool{}
	for _, id := range asked {
		requested[id] = true
	}
	if len(asked) > 0 {
		_ = e.Store.PutSetting(ctx, uid, "autopilot_review_queue", []string{})
	}
	for _, p := range open {
		if n >= managerPerPass {
			break
		}
		t, ok := teams[managingTeam(p)]
		if !ok || !e.AI.Has(t.Manager.Provider) {
			continue
		}
		m, err := b.Market(ctx, p.Epic)
		if err != nil {
			continue
		}
		exitPx := m.Bid
		if p.Action == "SELL" {
			exitPx = m.Offer
		}
		prog := progress(p, exitPx)
		if prog > p.PeakProgress {
			p.PeakProgress = prog
		}
		weekend := weekendDue(p, now)
		v, ok := views[p.Epic]
		if !ok {
			v, _ = view(ctx, b, p.Epic)
			views[p.Epic] = v
		}
		if l.RuleOnly() && isShadowCopy(p) {
			// The trade guardian: asked only near the time limit or the stop.
			key, why := guardTrigger(p, exitPx, now)
			if key == "" {
				_ = e.Store.SaveProposal(ctx, p) // keeps the peak
				continue
			}
			p.Triggers = strings.Trim(p.Triggers+","+key, ",")
			n++
			c, note := e.guard(ctx, uid, t.Manager, v, p, exitPx, why, now)
			cost += c
			if note != "" {
				notes = append(notes, note)
			}
			if err := e.Store.SaveProposal(ctx, p); err != nil {
				errs = append(errs, err.Error())
			}
			continue
		}
		trigKey, trigWhy := e.eventTrigger(ctx, p, v, prog, now)
		// Season 2: managers act on triggers only (milestones, market events,
		// the Friday review, chat requests), not on the hourly check-in.
		due := reviewDue(p, prog, now)
		if l.V2() {
			due = milestoneLevel(prog) > p.Milestone
		}
		if !weekend && trigKey == "" && !requested[p.ID] && !requested[p.RoundID] && !due {
			_ = e.Store.SaveProposal(ctx, p) // keeps the peak
			continue
		}
		if trigKey != "" {
			p.Triggers = strings.Trim(p.Triggers+","+trigKey, ",")
		}
		n++
		if lvl := milestoneLevel(prog); lvl > p.Milestone {
			e.emit(ctx, store.EvPositionMilestone, p.ID, uid, map[string]any{"round_id": p.RoundID, "team": p.Team,
				"milestone_pct": int(milestones[lvl-1] * 100)})
		}
		e.emit(ctx, store.EvPositionReview, p.ID, uid, map[string]any{"round_id": p.RoundID, "team": p.Team, "trigger": trigWhy,
			"weekend": weekend})
		var live *store.Round
		if p.Winner {
			if r, err := e.Store.Round(ctx, p.RoundID); err == nil && r.LiveStatus == "open" {
				live = r
			}
		}
		res, d, err := e.askManager(ctx, uid, t.Manager, b, m, p, exitPx, prog, live != nil, weekend, trigWhy)
		cost += res.CostUSD
		p.Reviews++
		p.LastReviewAt = &now
		p.Milestone = max(p.Milestone, milestoneLevel(prog))
		if err != nil {
			errs = append(errs, p.Team+" manager: "+err.Error())
			_ = e.Store.SaveProposal(ctx, p)
			continue
		}
		if note := e.applyManager(ctx, uid, b, m, p, live, d, exitPx, now); note != "" {
			notes = append(notes, note)
		}
		// Kept over the weekend: the time limit doesn't run while the market is shut.
		if open := FridayClose(now).Add(WeekendGap); weekend && p.PaperStatus == "open" && p.HoldUntil != nil &&
			p.HoldUntil.Before(open) {
			// The hold time left at the close (at least an hour) resumes at the Sunday open.
			left := max(p.HoldUntil.Sub(FridayClose(now)), time.Hour)
			h := open.Add(left)
			p.HoldUntil = &h
			notes = append(notes, fmt.Sprintf("%s %s %s: kept over the weekend (%s).", p.Team, p.Action, p.Epic,
				clipText(anonymize(d.Reason), 200)))
		}
		if err := e.Store.SaveProposal(ctx, p); err != nil {
			errs = append(errs, err.Error())
		}
	}
	if len(notes) > 0 {
		e.publish(ctx, uid, "autopilot_manager", "Autopilot position manager", strings.Join(notes, "\n"), "")
	}
	return n, cost, errs
}

func (e *Engine) askManager(ctx context.Context, uid string, r ai.Route, b brokers.Client, m *capital.MarketRules,
	p *store.Proposal, exitPx, prog float64, live, weekend bool, trigger string) (*ai.Result, managerDecision, error) {
	var d managerDecision
	held := e.now().Sub(p.CreatedAt).Round(time.Minute)
	left := "no time limit"
	if p.HoldUntil != nil {
		left = fmt.Sprintf("%s left of its maximum hold", time.Until(*p.HoldUntil).Round(time.Minute))
	}
	sign := 1.0
	if p.Action == "SELL" {
		sign = -1
	}
	rNow := (exitPx - p.Entry) * sign / math.Abs(p.Entry-initialStop(p))
	kind := "paper position"
	if live {
		kind = "live position (real money)"
	}
	side := "BID (a long closes at the bid)"
	if p.Action == "SELL" {
		side = "OFFER (a short closes at the offer)"
	}
	pos := fmt.Sprintf("\n\nYour %s: %s %s from %s. Stop %s (initially %s), target %s. Held %s, %s.\n"+
		"CLOSING NOW would fill at about %s, the %s: %+.2fR (computed for you; use these numbers, not the bid or offer "+
		"in the snapshot, and don't compute R yourself). That is %.0f%% of the way to the target.\nWhy it was opened: %s\n",
		kind, p.Action, p.Epic, num(p.Entry), num(p.Stop), num(initialStop(p)), num(p.Target), held, left,
		num(exitPx), side, rNow, prog*100, p.Thesis)
	if rec := e.managerRecord(ctx, uid, p.Team); rec != "" {
		pos += rec
	}
	funding := m.FundingLongPct
	if p.Action == "SELL" {
		funding = m.FundingShortPct
	}
	pos += fundingLine(funding)
	if trigger != "" {
		pos += "\nWHY YOU ARE ASKED NOW: " + trigger + ".\n"
	}
	if weekend {
		pos += fmt.Sprintf("\nWEEKEND REVIEW: the market closes in %s (Friday 19:00 UTC) and reopens Sunday 23:00 UTC. "+
			"Decide whether this position is worth holding over the weekend: weigh the outlook, the funding above (charged for "+
			"the weekend too; it can be a cost or a credit) and the risk of a gap through the stop at the open, against "+
			"closing now. HOLD keeps it over the weekend; its time limit then doesn't run while the market is shut.\n",
			FridayClose(e.now()).Sub(e.now()).Round(time.Minute))
	}
	snap := shadow.MarketSnapshot(ctx, b, e.Intel, m, e.now())
	// The rule study's copy is paper only: its manager calls stay within budgets
	// and are recorded apart from the team's own management.
	agent, essential := p.Team+":manager", true
	if p.Kind == store.KindRuleManaged {
		agent, essential = managingTeam(p)+":rule_manager", false
	}
	res, err := e.AI.Call(ctx, r, ai.Request{Essential: essential, Agent: agent, Trace: p.RoundID, System: managerSystem, Prompt: snap + pos, Schema: managerSchema, MaxTokens: 4000,
		Timeout: 90 * time.Second})
	e.record(ctx, uid, p.RoundID, agent, p.Epic, res, err)
	if err != nil {
		return res, d, err
	}
	if err := json.Unmarshal(res.JSON, &d); err != nil {
		return res, d, err
	}
	return res, d, nil
}

// managingTeam is the team whose manager manages a position: its own team,
// or for the simple rule's managed copy, the round's study team.
func managingTeam(p *store.Proposal) string {
	if p.Kind != store.KindRuleManaged {
		return p.Team
	}
	var d struct {
		Team string `json:"study_team"`
	}
	_ = json.Unmarshal(p.Detail, &d)
	return d.Team
}

// managerRecord tells a team's manager how its past interventions compared
// with leaving the trade alone (each team trade has an untouched twin).
func (e *Engine) managerRecord(ctx context.Context, uid, team string) string {
	ps, err := e.Store.Proposals(ctx, store.ProposalFilter{UserID: uid, PaperStatus: "closed"})
	if err != nil {
		return ""
	}
	twins := map[string]*store.Proposal{}
	for _, p := range ps {
		if p.Kind == store.KindUnmanaged && p.Team == team && p.R != nil {
			twins[p.RoundID] = p
		}
	}
	var n int
	var diff float64
	for _, p := range ps {
		if p.Kind != store.KindTeam || p.Team != team || p.R == nil {
			continue
		}
		if u := twins[p.RoundID]; u != nil && math.Abs(*p.R-*u.R) > 0.01 {
			n++
			diff += *p.R - *u.R
		}
	}
	if n == 0 {
		return ""
	}
	return fmt.Sprintf("YOUR RECORD: on the %d closed trades where your actions changed the outcome, the result was %+.2fR "+
		"against leaving the trade untouched (original stop and target).\n", n, diff)
}

// applyManager applies a valid decision to the paper position and, for the
// winner, the live position. It returns a line for the user (empty for HOLD).
func (e *Engine) applyManager(ctx context.Context, uid string, b brokers.Client, m *capital.MarketRules, p *store.Proposal,
	live *store.Round, d managerDecision, exitPx float64, now time.Time) string {
	who := fmt.Sprintf("%s %s %s", p.Team, p.Action, p.Epic)
	if live != nil {
		who += " (live)"
	}
	switch d.Action {
	case "MODIFY_PROTECTION", "MOVE_STOP":
		stop, target := p.Stop, p.Target
		if d.NewStop != 0 && d.NewStop != p.Stop {
			if err := checkStop(p, m, d.NewStop, exitPx); err != nil {
				return fmt.Sprintf("%s: stop move to %s refused (%s).", who, num(d.NewStop), err.Error())
			}
			stop = d.NewStop
		}
		if d.NewTarget != 0 && d.NewTarget != p.Target {
			if err := checkTarget(p, m, d.NewTarget, exitPx); err != nil {
				return fmt.Sprintf("%s: target move to %s refused (%s).", who, num(d.NewTarget), err.Error())
			}
			target = d.NewTarget
		}
		if stop == p.Stop && target == p.Target {
			return ""
		}
		if live != nil {
			key := fmt.Sprintf("manage:%s:%d", p.ID, p.Reviews)
			if _, err := e.Exec.Protect(ctx, b, uid, key, live.Epic, live.LiveDealID, &stop, &target); err != nil {
				return fmt.Sprintf("%s: protection change failed at the broker (%s); paper unchanged.", who, err.Error())
			}
		}
		line := fmt.Sprintf("%s: stop %s -> %s, target %s -> %s. %s", who, num(p.Stop), num(stop), num(p.Target), num(target),
			clipText(anonymize(d.Reason), 200))
		e.emit(ctx, store.EvPositionProtection, p.ID, uid, map[string]any{"round_id": p.RoundID, "team": p.Team, "live": live != nil,
			"stop": stop, "target": target})
		p.Stop, p.Target = stop, target
		return line
	case "CLOSE":
		e.emit(ctx, store.EvPositionCloseRequested, p.ID, uid, map[string]any{"round_id": p.RoundID, "team": p.Team,
			"live": live != nil, "reason": d.Reason})
		if live != nil {
			key := fmt.Sprintf("close:%s:manager:%d", live.ID, p.Reviews)
			if _, err := e.Exec.Close(ctx, b, uid, key, live.Epic, live.LiveDealID); err != nil {
				return fmt.Sprintf("%s: close failed at the broker (%s); paper still open.", who, err.Error())
			}
		}
		closePaper(p, exitPx, "closed by manager", now)
		r := 0.0
		if p.R != nil {
			r = *p.R
		}
		return fmt.Sprintf("%s: closed at %s (%+.2fR). %s", who, num(exitPx), r, clipText(anonymize(d.Reason), 200))
	}
	return ""
}
