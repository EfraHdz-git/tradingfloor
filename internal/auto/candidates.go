package auto

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/EfraHdz-git/tradingbud/internal/ai"
	"github.com/EfraHdz-git/tradingbud/internal/brokers"
	"github.com/EfraHdz-git/tradingbud/internal/shadow"
	"github.com/EfraHdz-git/tradingbud/internal/store"
	"github.com/EfraHdz-git/tradingbud/internal/tracing"
)

// The candidate pipeline (spec §7). A round's live winner that can't enter
// yet (price outside its entry range, or its confirmation said WAIT) becomes
// a candidate. The orchestrator owns expiry, reviews and state changes:
//
//	waiting_for_price -> under_review -> (CONFIRM) Risk Engine -> Execution -> open
//	                                  -> (WAIT) under_review again after the delay
//	                                  -> (INVALIDATE) invalidated
//	any waiting state past expires_at or max_reviews -> expired
//
// ChatGPT's own setups enter as candidates too ("queued"), compete in the
// next round as the "chatgpt" contender, and then follow the same path.

const (
	CandQueued       = "queued"
	CandInRound      = "in_round"
	CandNotChosen    = "not_chosen"
	CandWaitingPrice = "waiting_for_price"
	CandUnderReview  = "under_review"
	CandOpen         = "open"
	CandAwaiting     = "awaiting_approval"
	CandRefused      = "refused"
	CandFailed       = "failed"
	CandInvalidated  = "invalidated"
	CandExpired      = "expired"
	CandCancelled    = "cancelled"
	CandOperational  = "operational_failure" // never competed: AI unavailable or over budget
	ChatGPTTeam      = "chatgpt"
	candidateTTL     = 4 * time.Hour
	candidateReviews = 8
)

// inRange reports whether the side's price is inside [min, max].
func inRange(direction string, bid, offer, lo, hi float64) (float64, bool) {
	px := offer
	if direction == "SELL" {
		px = bid
	}
	return px, px >= lo && px <= hi
}

// liveOrCandidate executes a round winner now if it can enter, else makes it
// a candidate (it is called by goLive's caller instead of goLive directly).
func (e *Engine) liveOrCandidate(ctx context.Context, uid string, b brokers.Client, pol Policy, r *store.Round, w *store.Proposal) {
	var detail map[string]any
	_ = json.Unmarshal(w.Detail, &detail)
	waitMin, _ := detail["wait_minutes"].(float64)
	ok := false
	if q, err := b.Quote(ctx, w.Epic); err == nil {
		_, ok = inRange(w.Action, q.Bid, q.Offer, w.EntryMin, w.EntryMax)
	}
	if !ok && w.Team == BaselineRule {
		// The rule has no confirmer to re-check a waiting idea: it trades now or not at all.
		r.LiveStatus, r.LiveNote = "skipped", "the price left the rule's entry range"
		return
	}
	if ok && waitMin == 0 {
		e.goLive(ctx, uid, b, pol, r, w, "")
		if r.LiveStatus != LiveOutsideEntry {
			return
		}
		// the price moved away while the order was prepared: wait for it as a candidate
	}
	now := e.now().UTC()
	c := &store.Candidate{UserID: uid, Source: "round", Epic: w.Epic, Direction: w.Action, EntryMin: w.EntryMin,
		EntryMax: w.EntryMax, Stop: w.Stop, Target: w.Target, Rationale: w.Thesis, MaxReviews: candidateReviews,
		ExpiresAt: now.Add(candidateTTL), RoundID: r.ID, ProposalID: w.ID, Team: w.Team, MaxHoldMin: w.MaxHoldMin}
	existing := false
	if id, _ := detail["candidate_id"].(string); id != "" {
		// ChatGPT's own submission continues as the same candidate.
		if old, err := e.Store.Candidate(ctx, id); err == nil {
			old.EntryMin, old.EntryMax, old.Stop, old.Target = w.EntryMin, w.EntryMax, w.Stop, w.Target
			old.RoundID, old.ProposalID = r.ID, w.ID
			c, existing = old, true
		}
	}
	if waitMin > 0 {
		next := now.Add(time.Duration(waitMin) * time.Minute)
		c.NextAt = &next
		defer e.scheduleReview(ctx, c.ID, next)
		c.Log(now, CandUnderReview, fmt.Sprintf("confirmation said WAIT; re-check in %.0f min", waitMin))
	} else {
		next := now.Add(time.Minute)
		c.NextAt = &next
		c.Log(now, CandWaitingPrice, "price is outside the entry range")
	}
	save := e.Store.CreateCandidate
	if existing {
		save = e.Store.UpdateCandidate
	}
	if err := save(ctx, c); err != nil {
		r.LiveStatus, r.LiveNote = "failed", "candidate: "+err.Error()
		return
	}
	r.LiveStatus, r.LiveNote = "candidate", c.Status+" ("+c.ID+")"
}

// ownerAsked: a setup the owner sent from ChatGPT, or one from a round the
// owner asked for from the chat; these may enter outside the entry window
// (broker hours only), decided 2026-12-21.
func ownerAsked(team string, r *store.Round) bool {
	return team == ChatGPTTeam || (r != nil && r.Trigger == "chatgpt")
}

// CandidateReport says what one pass over due candidates did.
type CandidateReport struct {
	Checked, Reviewed, Executed, Expired, Invalidated int
	CostUSD                                           float64
	Errors                                            []string
}

// ProcessCandidates checks every due candidate (every minute).
func (e *Engine) ProcessCandidates(ctx context.Context) CandidateReport {
	var rep CandidateReport
	now := e.now().UTC()
	due, err := e.Store.DueCandidates(ctx, now, 50)
	if err != nil {
		rep.Errors = append(rep.Errors, err.Error())
		return rep
	}
	for _, c := range due {
		rep.Checked++
		if err := e.processCandidate(ctx, c, now, &rep); err != nil {
			rep.Errors = append(rep.Errors, c.ID+": "+err.Error())
		}
	}
	return rep
}

func (e *Engine) processCandidate(ctx context.Context, c *store.Candidate, now time.Time, rep *CandidateReport) (err error) {
	ctx, span := tracing.Start(ctx, "candidate", tracing.S("candidate_id", c.ID), tracing.S("round_id", c.RoundID),
		tracing.S("status", c.Status))
	defer func() { tracing.End(span, err) }()
	if c.Source == "chatgpt" && c.RoundID == "" && loadLineup(ctx, e.Store, c.UserID).V2() {
		return e.directCandidate(ctx, c, now, rep)
	}
	r, err := e.Store.Round(ctx, c.RoundID)
	if err != nil {
		return err
	}
	finish := func(status, note string) error {
		c.Log(now, status, note)
		c.NextAt = nil
		if err := e.Store.UpdateCandidate(ctx, c); err != nil {
			return err
		}
		r.LiveStatus, r.LiveNote = status, note
		return e.Store.SaveRound(ctx, r)
	}
	if !now.Before(c.ExpiresAt) || c.Reviews >= c.MaxReviews {
		rep.Expired++
		e.publish(ctx, c.UserID, "candidate_expired", "Autopilot candidate expired",
			fmt.Sprintf("%s's %s %s expired without entering (%d reviews).", c.Team, c.Direction, c.Epic, c.Reviews), c.Epic)
		return finish(CandExpired, "expired before entry")
	}
	st, err := loadState(ctx, e.Store, c.UserID)
	if err != nil {
		return err
	}
	if st.Mode != ModeLive {
		return finish(CandCancelled, "autopilot is no longer LIVE")
	}
	// The autopilot's own setups enter only inside the entry window (Friday's
	// cut-off included); ChatGPT's setups and rounds asked for from the chat
	// keep the owner's exception and run until their own expiry.
	if pol, err := loadPolicy(ctx, e.Store, c.UserID); err == nil && !ownerAsked(c.Team, r) && !pol.InEntryWindow(now) {
		return finish(CandCancelled, fmt.Sprintf("entry window closed (new autopilot trades only %s-%s %s)",
			pol.EntryWindowStart, pol.EntryWindowEnd, pol.Timezone))
	}
	b, err := e.Brokers.For(ctx, c.UserID)
	if err != nil {
		return err
	}
	m, err := b.Market(ctx, c.Epic)
	if err != nil {
		return err
	}
	_, ok := inRange(c.Direction, m.Bid, m.Offer, c.EntryMin, c.EntryMax)
	if !ok || !TradingHours(now) || !tradeable(m.MarketStatus) {
		next := now.Add(time.Minute)
		c.NextAt = &next
		if c.Status != CandWaitingPrice {
			c.Log(now, CandWaitingPrice, "price left the entry range")
		}
		return e.Store.UpdateCandidate(ctx, c)
	}
	if c.Status == CandWaitingPrice {
		c.Log(now, CandUnderReview, "price entered the entry range")
		e.emit(ctx, store.EvCandidateEntry, c.ID, c.UserID, map[string]any{"epic": c.Epic, "round_id": c.RoundID})
	}
	// Fresh confirmation by the role that owns it (ChatGPT's setups: its
	// confirmers in turn, so one provider's budget or outage doesn't stall it).
	l := loadLineup(ctx, e.Store, c.UserID)
	routes := append([]ai.Route{l.ChatGPT}, l.ChatGPTConfirmers...)
	for _, t := range l.Teams {
		if t.Name == c.Team {
			routes = []ai.Route{t.Confirmation}
		}
	}
	cand, _ := json.Marshal(map[string]any{"direction": c.Direction, "entry_min": c.EntryMin, "entry_max": c.EntryMax,
		"stop": c.Stop, "target": c.Target, "rationale": anonymize(c.Rationale), "reviews_so_far": c.Reviews})
	snap := shadow.MarketSnapshot(ctx, b, e.Intel, m, now)
	var res *ai.Result
	err = nil
	for _, route := range routes {
		if !e.AI.Has(route.Provider) {
			continue
		}
		res, err = e.AI.Call(ctx, route, ai.Request{Agent: c.Team + ":candidate_review", Trace: c.RoundID, System: candidateSystem,
			Prompt: snap + "\n\nCandidate (JSON):\n" + string(cand) +
				levelsLine(idea{Action: c.Direction, EntryMin: c.EntryMin, EntryMax: c.EntryMax, Stop: c.Stop, Target: c.Target}, m.Bid, m.Offer),
			Schema: candidateSchema, MaxTokens: 6000})
		e.record(ctx, c.UserID, c.RoundID, c.Team+":candidate_review", c.Epic, res, err)
		if res != nil {
			rep.CostUSD += res.CostUSD
		}
		if err == nil || !errors.Is(err, ai.ErrBudget) {
			break
		}
	}
	rep.Reviewed++
	if res == nil || err != nil {
		// An operational failure (budget, outage) isn't a review: it doesn't use
		// up the candidate's reviews; try again shortly.
		next := now.Add(10 * time.Minute)
		c.NextAt = &next
		msg := "no reviewer available"
		if err != nil {
			msg = err.Error()
		}
		c.Log(now, CandUnderReview, "review not done: "+clipText(msg, 200))
		return e.Store.UpdateCandidate(ctx, c)
	}
	c.Reviews++
	var d struct {
		Decision   string  `json:"decision"`
		RetryAfter int     `json:"retry_after_minutes"`
		EntryMin   float64 `json:"entry_min"`
		EntryMax   float64 `json:"entry_max"`
		Stop       float64 `json:"stop"`
		Target     float64 `json:"target"`
		Reason     string  `json:"reason"`
	}
	if err := json.Unmarshal(res.JSON, &d); err != nil {
		return err
	}
	switch d.Decision {
	case "INVALIDATE":
		rep.Invalidated++
		return finish(CandInvalidated, "invalidated: "+clipText(d.Reason, 300))
	case "WAIT":
		next := now.Add(time.Duration(min(max(d.RetryAfter, 5), 120)) * time.Minute)
		c.NextAt = &next
		c.Log(now, CandUnderReview, "WAIT: "+clipText(d.Reason, 300))
		if err := e.Store.UpdateCandidate(ctx, c); err != nil {
			return err
		}
		e.scheduleReview(ctx, c.ID, next)
		return nil
	}
	// CONFIRM: possibly with refined levels, which must still make sense.
	idea := idea{Action: c.Direction, EntryMin: c.EntryMin, EntryMax: c.EntryMax, Stop: c.Stop, Target: c.Target}
	if d.EntryMin > 0 && d.Stop > 0 && d.Target > 0 {
		idea.EntryMin, idea.EntryMax, idea.Stop, idea.Target = d.EntryMin, d.EntryMax, d.Stop, d.Target
	}
	if err := levelsOK(idea, m.Bid, m.Offer); err != nil {
		next := now.Add(5 * time.Minute)
		c.NextAt = &next
		c.Log(now, CandUnderReview, "confirmed levels unusable ("+err.Error()+")")
		return e.Store.UpdateCandidate(ctx, c)
	}
	c.EntryMin, c.EntryMax, c.Stop, c.Target = idea.EntryMin, idea.EntryMax, idea.Stop, idea.Target
	w := e.winner(ctx, r)
	if w == nil {
		return finish(CandFailed, "round has no winner")
	}
	live := *w
	live.EntryMin, live.EntryMax, live.Stop, live.Target = c.EntryMin, c.EntryMax, c.Stop, c.Target
	pol, err := loadPolicy(ctx, e.Store, c.UserID)
	if err != nil {
		return err
	}
	e.goLive(ctx, c.UserID, b, pol, r, &live, fmt.Sprintf(":cand:%s:%d", c.ID, c.Reviews))
	if err := e.Store.SaveRound(ctx, r); err != nil {
		return err
	}
	if r.LiveStatus == LiveOutsideEntry {
		// still valid, the price just moved: back to waiting for it
		next := now.Add(time.Minute)
		c.NextAt = &next
		c.Log(now, CandWaitingPrice, "the price left the entry range before the order went out; waiting for it again")
		return e.Store.UpdateCandidate(ctx, c)
	}
	status := map[string]string{"open": CandOpen, "awaiting_approval": CandAwaiting, "refused": CandRefused}[r.LiveStatus]
	if status == "" {
		status = CandFailed
	}
	if status == CandOpen {
		rep.Executed++
		c.DealID = r.LiveDealID
	}
	c.Log(now, status, "confirmed: "+clipText(d.Reason, 200)+"; "+r.LiveNote)
	c.NextAt = nil
	return e.Store.UpdateCandidate(ctx, c)
}

// ProposalInput is a setup ChatGPT submits (propose_trade).
type ProposalInput struct {
	Epic, Direction, Strategy, Rationale string
	EntryMin, EntryMax, Stop, Target     float64
	MaxHoldMinutes, ExpiresInMinutes     int
	Size                                 float64 // ChatGPT's own size (season 2); 0: the owner's ceiling for the market
	// Trigger (season 2 entry orders): nil or kind "price" = enter when the
	// price is inside the entry range; kind "candle_close" = also wait for a
	// completed candle of Timeframe to close beyond Level (Side above/below).
	Trigger *store.EntryTrigger
}

// ProposeTrade queues ChatGPT's setup for the next round as the chatgpt
// contender. It never executes directly.
func (e *Engine) ProposeTrade(ctx context.Context, uid string, in ProposalInput) (*store.Candidate, error) {
	in.Epic, in.Direction = strings.ToUpper(strings.TrimSpace(in.Epic)), strings.ToUpper(strings.TrimSpace(in.Direction))
	pol, err := loadPolicy(ctx, e.Store, uid)
	if err != nil {
		return nil, err
	}
	known := false
	for _, m := range pol.Markets {
		known = known || m == in.Epic
	}
	if !known {
		return nil, fmt.Errorf("%s is not one of the autopilot's markets (%s)", in.Epic, strings.Join(pol.Markets, ", "))
	}
	if in.Direction != "BUY" && in.Direction != "SELL" {
		return nil, errors.New("direction must be BUY or SELL")
	}
	if in.EntryMax < in.EntryMin || in.EntryMin <= 0 {
		return nil, errors.New("entry_min must be positive and at most entry_max")
	}
	sign := 1.0
	if in.Direction == "SELL" {
		sign = -1
	}
	mid := (in.EntryMin + in.EntryMax) / 2
	if (mid-in.Stop)*sign <= 0 || (in.Target-mid)*sign <= 0 {
		return nil, errors.New("the stop and target must be on opposite sides of the entry")
	}
	ttl := time.Duration(in.ExpiresInMinutes) * time.Minute
	if ttl <= 0 || ttl > 24*time.Hour {
		ttl = candidateTTL
	}
	now := e.now().UTC()
	// Stamp the submission with its time and price: the round runs minutes
	// later on a fresh snapshot, and judges must not read the older prices
	// as invented.
	stamp := fmt.Sprintf("[Submitted %s UTC", now.Format("2006-01-02 15:04"))
	if e.Brokers != nil {
		if b, err := e.Brokers.For(ctx, uid); err == nil {
			if q, err := b.Quote(ctx, in.Epic); err == nil {
				stamp += fmt.Sprintf("; bid %s / offer %s then", num(q.Bid), num(q.Offer))
			}
		}
	}
	in.Rationale = stamp + "] " + in.Rationale
	c := &store.Candidate{UserID: uid, Source: "chatgpt", Epic: in.Epic, Direction: in.Direction, Strategy: in.Strategy,
		EntryMin: in.EntryMin, EntryMax: in.EntryMax, Stop: in.Stop, Target: in.Target, Rationale: clipText(in.Rationale, 1500),
		MaxReviews: candidateReviews, ExpiresAt: now.Add(ttl), Team: ChatGPTTeam, MaxHoldMin: min(max(in.MaxHoldMinutes, 15), 1440)}
	if in.MaxHoldMinutes == 0 {
		c.MaxHoldMin = 240
	}
	if loadLineup(ctx, e.Store, uid).V2() {
		// Season 2: no round; it trades directly when its price arrives.
		if in.Size < 0 {
			return nil, errors.New("size can't be negative")
		}
		if in.Size > 0 {
			sz := in.Size
			c.Size = &sz
		}
		t, err := normalizeTrigger(in.Trigger, in.Direction)
		if err != nil {
			return nil, err
		}
		c.Trigger = t
		c.Log(now, CandWaitingPrice, "submitted by ChatGPT; "+waitingNote(c))
		c.NextAt = &now
		return c, e.Store.CreateCandidate(ctx, c)
	}
	c.Log(now, CandQueued, "submitted by ChatGPT; competes in the next round")
	if err := e.Store.CreateCandidate(ctx, c); err != nil {
		return nil, err
	}
	var q []Hit
	_, _ = e.Store.Setting(ctx, uid, "autopilot_queue", &q)
	q = append(q, Hit{Epic: in.Epic, Reason: "ChatGPT submitted a setup", Trigger: "chatgpt", CandidateID: c.ID})
	return c, e.Store.PutSetting(ctx, uid, "autopilot_queue", q)
}

// chatgptProposal turns a queued ChatGPT candidate into the round's chatgpt
// contender, after the same confirmation step every team's idea gets.
func (e *Engine) chatgptProposal(ctx context.Context, uid string, l Lineup, r *store.Round, c *store.Candidate, snap string,
	bid, offer float64) *store.Proposal {
	p := &store.Proposal{RoundID: r.ID, UserID: uid, Season: r.Season, Team: ChatGPTTeam, Epic: r.Epic, Action: "NONE",
		Valid: true, PaperStatus: "none", Kind: store.KindTeam, Confidence: 0.5, Thesis: c.Rationale}
	d := discovery{idea: idea{Action: c.Direction, EntryMin: c.EntryMin, EntryMax: c.EntryMax, Stop: c.Stop, Target: c.Target,
		MaxHold: c.MaxHoldMin, Confidence: 0.5, Thesis: c.Rationale}}
	// Its own watch window: what is left of the validity the owner gave it.
	detail := map[string]any{"submitted": d, "candidate_id": c.ID,
		"watch_minutes": max(15, int(c.ExpiresAt.Sub(e.now()).Minutes()))}
	defer func() { p.Detail, _ = json.Marshal(detail) }()
	prop, _ := json.Marshal(d)
	// Rotating non-OpenAI confirmer; on an operational failure (budget,
	// outage, timeout) the next provider confirms instead.
	confirmers := l.ChatGPTConfirmers
	if len(confirmers) == 0 {
		confirmers = []ai.Route{l.ChatGPT}
	}
	start := rotation(r.ID, len(confirmers))
	var res *ai.Result
	var err error
	var failures []string
	for k := 0; k < len(confirmers); k++ {
		confirmer := confirmers[(start+k)%len(confirmers)]
		res, err = e.AI.Call(ctx, confirmer, ai.Request{Agent: ChatGPTTeam + ":confirmation", Trace: r.ID, System: confirmationSystem,
			Prompt: snap + "\n\nYour colleague's proposal (JSON):\n" + string(prop) + levelsLine(d.idea, bid, offer),
			Schema: confirmationSchema, MaxTokens: 8000})
		e.record(ctx, uid, r.ID, ChatGPTTeam+":confirmation", r.Epic, res, err)
		p.CostUSD += res.CostUSD
		p.LatencyMs += res.Latency.Milliseconds()
		if err == nil {
			break
		}
		failures = append(failures, confirmer.Provider+": "+clipText(err.Error(), 120))
	}
	if len(failures) > 0 {
		detail["confirmation_failures"] = failures
	}
	var cf confirmation
	if err == nil {
		err = json.Unmarshal(res.JSON, &cf)
	}
	if err != nil {
		p.Valid, p.Thesis = false, "operational failure: confirmation unavailable ("+strings.Join(failures, "; ")+")"
		detail["operational_failure"] = true
		return p
	}
	detail["confirmation"] = cf
	final := d.idea
	switch cf.Verdict {
	case "REJECT":
		p.Thesis = "ChatGPT's setup rejected by confirmation: " + cf.Reason
		return p
	case "ADJUST", "WAIT":
		if cf.EntryMin > 0 && cf.Stop > 0 && cf.Target > 0 {
			final.EntryMin, final.EntryMax, final.Stop, final.Target = cf.EntryMin, cf.EntryMax, cf.Stop, cf.Target
		}
		if cf.MaxHold > 0 {
			final.MaxHold = cf.MaxHold // the confirmed hold period carries through to the trade
		}
		if cf.Verdict == "WAIT" {
			detail["wait_minutes"] = min(max(cf.RetryAfter, 5), 120)
		}
	}
	if err := levelsOK(final, bid, offer); err != nil {
		p.Thesis = "ChatGPT's setup discarded (" + err.Error() + "): " + c.Rationale
		return p
	}
	p.Action, p.EntryMin, p.EntryMax, p.Stop, p.Target = final.Action, final.EntryMin, final.EntryMax, final.Stop, final.Target
	p.MaxHoldMin = min(max(final.MaxHold, 15), 1440)
	if cf.Reason != "" {
		p.Thesis = c.Rationale + " | Confirmation: " + cf.Reason
	}
	return p
}

// scheduleReview asks Cloud Tasks to review the candidate at next.
func (e *Engine) scheduleReview(ctx context.Context, id string, next time.Time) {
	if e.Later == nil {
		return
	}
	if err := e.Later(ctx, next, "/internal/candidates/review?id="+id); err != nil && e.Log != nil {
		e.Log.Warn("schedule candidate review", "candidate", id, "err", err)
	}
}

// ReviewCandidate processes one candidate now if it is due (a Cloud Tasks
// delivery); an early or repeated delivery does nothing.
func (e *Engine) ReviewCandidate(ctx context.Context, id string) (CandidateReport, error) {
	var rep CandidateReport
	c, err := e.Store.Candidate(ctx, id)
	if err != nil {
		return rep, err
	}
	now := e.now().UTC()
	if (c.Status != CandWaitingPrice && c.Status != CandUnderReview) || (c.NextAt != nil && c.NextAt.After(now.Add(30*time.Second)) &&
		now.Before(c.ExpiresAt)) {
		return rep, nil
	}
	rep.Checked = 1
	err = e.processCandidate(ctx, c, now, &rep)
	return rep, err
}
