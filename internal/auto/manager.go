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
	Action  string  `json:"action"`
	NewStop float64 `json:"new_stop"`
	Reason  string  `json:"reason"`
}

// progress is how far price has moved toward the target (1 = at the target).
func progress(p *store.Proposal, exitPx float64) float64 {
	sign := 1.0
	if p.Action == "SELL" {
		sign = -1
	}
	d := (p.Target - p.Entry) * sign
	if d <= 0 {
		return 0
	}
	return (exitPx - p.Entry) * sign / d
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

// reviewDue says whether the manager should be asked now.
func reviewDue(p *store.Proposal, prog float64, now time.Time) bool {
	if milestoneLevel(prog) > p.Milestone {
		return true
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
	teams := map[string]Team{}
	for _, t := range l.Teams {
		teams[t.Name] = t
	}
	now := e.now().UTC()
	var n int
	var cost float64
	var errs, notes []string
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
		t, ok := teams[p.Team]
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
		weekend := weekendDue(p, now)
		if !weekend && !requested[p.ID] && !requested[p.RoundID] && !reviewDue(p, prog, now) {
			continue
		}
		n++
		var live *store.Round
		if p.Winner {
			if r, err := e.Store.Round(ctx, p.RoundID); err == nil && r.LiveStatus == "open" {
				live = r
			}
		}
		res, d, err := e.askManager(ctx, uid, t.Manager, b, m, p, exitPx, prog, live != nil, weekend)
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
	p *store.Proposal, exitPx, prog float64, live, weekend bool) (*ai.Result, managerDecision, error) {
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
	pos := fmt.Sprintf("\n\nYour %s: %s %s from %s. Stop %s (initially %s), target %s. Exit price now %s: %.0f%% of the way to "+
		"the target, %+.2fR. Held %s, %s.\nWhy it was opened: %s\n", kind, p.Action, p.Epic, num(p.Entry), num(p.Stop),
		num(initialStop(p)), num(p.Target), num(exitPx), prog*100, rNow, held, left, p.Thesis)
	funding := m.FundingLongPct
	if p.Action == "SELL" {
		funding = m.FundingShortPct
	}
	pos += fundingLine(funding)
	if weekend {
		pos += fmt.Sprintf("\nWEEKEND REVIEW: the market closes in %s (Friday 19:00 UTC) and reopens Sunday 23:00 UTC. "+
			"Decide whether this position is worth holding over the weekend: weigh the outlook, the funding above (charged for "+
			"the weekend too; it can be a cost or a credit) and the risk of a gap through the stop at the open, against "+
			"closing now. HOLD keeps it over the weekend; its time limit then doesn't run while the market is shut.\n",
			FridayClose(e.now()).Sub(e.now()).Round(time.Minute))
	}
	snap := shadow.MarketSnapshot(ctx, b, e.Intel, m, e.now())
	res, err := e.AI.Call(ctx, r, ai.Request{Essential: true, Agent: p.Team + ":manager", Trace: p.RoundID, System: managerSystem, Prompt: snap + pos, Schema: managerSchema, MaxTokens: 4000,
		Timeout: 90 * time.Second})
	e.record(ctx, uid, p.RoundID, p.Team+":manager", p.Epic, res, err)
	if err != nil {
		return res, d, err
	}
	if err := json.Unmarshal(res.JSON, &d); err != nil {
		return res, d, err
	}
	return res, d, nil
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
	case "MOVE_STOP":
		if err := checkStop(p, m, d.NewStop, exitPx); err != nil {
			return fmt.Sprintf("%s: stop move to %s refused (%s).", who, num(d.NewStop), err.Error())
		}
		if live != nil {
			stop, target := d.NewStop, p.Target
			key := fmt.Sprintf("manage:%s:%d", p.ID, p.Reviews)
			if _, err := e.Exec.Protect(ctx, b, uid, key, live.Epic, live.LiveDealID, &stop, &target); err != nil {
				return fmt.Sprintf("%s: stop move to %s failed at the broker (%s); paper unchanged.", who, num(stop), err.Error())
			}
		}
		old := p.Stop
		p.Stop = d.NewStop
		return fmt.Sprintf("%s: stop %s -> %s. %s", who, num(old), num(d.NewStop), clipText(anonymize(d.Reason), 200))
	case "CLOSE":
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
