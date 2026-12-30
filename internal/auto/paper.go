package auto

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/EfraHdz-git/tradingbud/internal/ai"
	"github.com/EfraHdz-git/tradingbud/internal/brokers"
	"github.com/EfraHdz-git/tradingbud/internal/capital"
	"github.com/EfraHdz-git/tradingbud/internal/shadow"
	"github.com/EfraHdz-git/tradingbud/internal/store"
)

// Overnight funding per day as a fraction of price (approximate CFD
// financing), charged when a paper trade crosses 22:00 UTC.
var fundingRate = map[string]float64{"NATURALGAS": 0.00011}

const fundingDefault = 0.0002

// stepPaper walks whole 1-minute candles since the last check and closes the
// paper trade at its stop, its target or its time limit (stop first when one
// minute touches both). half is half the current spread: exits use the bid
// for longs and the offer for shorts. True when it closed.
func stepPaper(p *store.Proposal, cs []capital.Candle, half float64, q *capital.Quote, now time.Time) bool {
	sign := 1.0
	if p.Action == "SELL" {
		sign = -1
	}
	if initialStop(p) == p.Entry {
		return false // no risk to measure R against
	}
	from := p.CreatedAt
	if p.CheckedUntil != nil && p.CheckedUntil.After(from) {
		from = *p.CheckedUntil
	}
	closeAt := func(px float64, reason string, at time.Time) { closePaper(p, px, reason, at) }
	// Its best and worst point while open, in R against the initial stop
	// (max favourable and adverse excursion), kept in its detail.
	risk := math.Abs(p.Entry - initialStop(p))
	var exc struct {
		MFE float64 `json:"mfe_r"`
		MAE float64 `json:"mae_r"`
	}
	_ = json.Unmarshal(p.Detail, &exc)
	mfe, mae := exc.MFE, exc.MAE
	defer func() {
		if mfe != exc.MFE || mae != exc.MAE {
			setDetail(p, "mfe_r", round(mfe, 3))
			setDetail(p, "mae_r", round(mae, 3))
		}
	}()
	for _, c := range cs {
		end := c.Time.Add(time.Minute)
		if c.Time.Before(from) || end.After(now) {
			continue
		}
		lo, hi := c.Low-half, c.High-half
		if sign < 0 {
			lo, hi = c.Low+half, c.High+half
		}
		if risk > 0 {
			best, worst := (hi-p.Entry)/risk, (lo-p.Entry)/risk
			if sign < 0 {
				best, worst = (p.Entry-lo)/risk, (p.Entry-hi)/risk
			}
			// capped at the exits: a stop-out's worst is -1R (initial stop), a target's best is its R
			mfe, mae = math.Max(mfe, math.Min(best, math.Abs(p.Target-p.Entry)/risk)), math.Min(mae, math.Max(worst, -math.Abs(p.Entry-p.Stop)/risk))
		}
		if (sign > 0 && lo <= p.Stop) || (sign < 0 && hi >= p.Stop) {
			closeAt(p.Stop, "stopped", end)
			return true
		}
		if (sign > 0 && hi >= p.Target) || (sign < 0 && lo <= p.Target) {
			closeAt(p.Target, "target hit", end)
			return true
		}
		ct := end
		p.CheckedUntil = &ct
	}
	if p.HoldUntil != nil && !now.Before(*p.HoldUntil) && q != nil {
		px := q.Bid
		if sign < 0 {
			px = q.Offer
		}
		closeAt(px, "time limit", now)
		return true
	}
	return false
}

func initialStop(p *store.Proposal) float64 {
	if p.InitStop != 0 {
		return p.InitStop
	}
	return p.Stop
}

// closePaper closes a paper trade at px. R is measured against the initial
// stop, so a stop moved by the manager doesn't inflate results; overnight
// funding is charged for each 22:00 UTC crossed.
func closePaper(p *store.Proposal, px float64, reason string, at time.Time) {
	sign := 1.0
	if p.Action == "SELL" {
		sign = -1
	}
	risk := math.Abs(p.Entry - initialStop(p))
	if risk <= 0 {
		return
	}
	r := (px - p.Entry) * sign / risk
	nights := 0
	for d := time.Date(p.CreatedAt.Year(), p.CreatedAt.Month(), p.CreatedAt.Day(), 22, 0, 0, 0, time.UTC); !d.After(at); d = d.Add(24 * time.Hour) {
		if d.After(p.CreatedAt) {
			nights++
		}
	}
	if nights > 0 {
		rate := fundingDefault
		if f, ok := fundingRate[p.Epic]; ok {
			rate = f
		}
		r -= float64(nights) * rate * p.Entry / risk
	}
	r = round(r, 3)
	p.Exit, p.ExitReason, p.R, p.ClosedAt, p.PaperStatus = &px, reason, &r, &at, "closed"
}

// Track updates paper trades and live autopilot positions (every minute).
func (e *Engine) Track(ctx context.Context) error {
	open, err := e.Store.Proposals(ctx, store.ProposalFilter{PaperStatus: "open"})
	if err != nil {
		return err
	}
	waiting, err := e.Store.Proposals(ctx, store.ProposalFilter{PaperStatus: "waiting"})
	if err != nil {
		return err
	}
	if len(waiting) > 0 {
		if _, b, err := e.owner(ctx); err == nil {
			e.enterWaiting(ctx, b, waiting)
		}
	}
	live, err := e.Store.Rounds(ctx, "", time.Time{}, "open", 100)
	if err != nil {
		return err
	}
	if len(open) == 0 && len(live) == 0 {
		return nil
	}
	uid, b, err := e.owner(ctx)
	if err != nil {
		return err
	}
	now := e.now().UTC()
	byEpic := map[string][]*store.Proposal{}
	for _, p := range open {
		byEpic[p.Epic] = append(byEpic[p.Epic], p)
	}
	var closed []string
	for epic, list := range byEpic {
		q, err := b.Quote(ctx, epic)
		if err != nil {
			continue
		}
		cs, err := b.Candles(ctx, epic, "MINUTE", 60)
		if err != nil {
			continue
		}
		for _, p := range list {
			qq := q
			if !TradingHours(now) || !tradeable(q.MarketStatus) {
				qq = nil // no time-limit exits while the market is shut
			}
			done := stepPaper(p, cs, (q.Offer-q.Bid)/2, qq, now)
			if err := e.Store.SaveProposal(ctx, p); err != nil {
				return err
			}
			if done {
				closed = append(closed, fmt.Sprintf("%s paper %s %s: %s, %+.2fR", p.Team, p.Action, p.Epic, p.ExitReason, *p.R))
			}
		}
	}
	if len(closed) > 0 {
		e.publish(ctx, uid, "autopilot_paper", "Paper trades closed", strings.Join(closed, "\n"), "")
	}
	e.backfillLivePnL(ctx, uid, b, now)
	for _, r := range live {
		e.trackLive(ctx, uid, b, r, now)
	}
	return nil
}

// enterWaiting opens waiting paper trades whose price reached the entry
// range, and marks the ones past their deadline as missed.
func (e *Engine) enterWaiting(ctx context.Context, b brokers.Client, waiting []*store.Proposal) {
	now := e.now().UTC()
	quotes := map[string]*capital.Quote{}
	// The round winners' candidates: their paper trades follow the same re-check
	// as the live order.
	byProposal := map[string]*store.Candidate{}
	if len(waiting) > 0 {
		if cs, err := e.Store.Candidates(ctx, waiting[0].UserID, nil, 300); err == nil {
			for _, c := range cs {
				if c.ProposalID != "" {
					byProposal[c.ProposalID] = c
				}
			}
		}
	}
	rechecks := 0
	var pol Policy
	if len(waiting) > 0 {
		pol, _ = loadPolicy(ctx, e.Store, waiting[0].UserID)
	}
	// Season 2: a WAIT enters when its price arrives (after its delay),
	// without an AI re-check.
	v2 := len(waiting) > 0 && loadLineup(ctx, e.Store, waiting[0].UserID).V2()
	rounds := map[string]*store.Round{}
	roundOf := func(id string) *store.Round {
		if r, ok := rounds[id]; ok {
			return r
		}
		r, _ := e.Store.Round(ctx, id)
		rounds[id] = r
		return r
	}
	for _, p := range waiting {
		if p.HoldUntil != nil && !now.Before(*p.HoldUntil) {
			p.PaperStatus, p.ExitReason, p.HoldUntil = "missed", "entry range not reached in time", nil
			_ = e.Store.SaveProposal(ctx, p)
			continue
		}
		// Paper follows the live rule: the autopilot's own setups don't enter
		// once the entry window has closed.
		if pol.Timezone != "" && !pol.InEntryWindow(now) && !ownerAsked(p.Team, roundOf(p.RoundID)) {
			p.PaperStatus, p.ExitReason, p.HoldUntil = "missed", "entry window closed", nil
			_ = e.Store.SaveProposal(ctx, p)
			continue
		}
		var d struct {
			NotBefore int64  `json:"not_before"`
			TwinOf    string `json:"twin_of"`
		}
		_ = json.Unmarshal(p.Detail, &d)
		id := p.ID
		if d.TwinOf != "" {
			id = d.TwinOf
		}
		if c := byProposal[id]; c != nil {
			switch c.Status {
			case CandInvalidated, CandExpired, CandOperational, CandFailed:
				p.PaperStatus, p.ExitReason, p.HoldUntil = "missed", "the re-check didn't confirm it ("+c.Status+")", nil
				_ = e.Store.SaveProposal(ctx, p)
				continue
			case CandOpen, CandRefused, CandAwaiting:
				// confirmed (a refusal or a pending approval is about live money, not the decision)
			default:
				continue // still waiting for its re-check, like the live order
			}
		} else if d.NotBefore > 0 && v2 && now.Unix() < d.NotBefore {
			continue // season 2: the WAIT's delay still holds; then the price decides
		} else if d.NotBefore > 0 && !v2 {
			if now.Unix() < d.NotBefore || d.TwinOf != "" {
				continue // its confirmation said WAIT (a twin follows its trade's re-check)
			}
			if !TradingHours(now) {
				continue
			}
			q, ok := quotes[p.Epic]
			if !ok {
				q, _ = b.Quote(ctx, p.Epic)
				quotes[p.Epic] = q
			}
			if q == nil || !tradeable(q.MarketStatus) {
				continue
			}
			if _, in := inRange(p.Action, q.Bid, q.Offer, p.EntryMin, p.EntryMax); in && rechecks < maxPaperRechecksPerPass {
				rechecks++
				e.paperRecheck(ctx, b, p, q, waiting, now) // a fresh confirmation, like the live order's re-check
			}
			continue
		}
		if !TradingHours(now) {
			continue
		}
		q, ok := quotes[p.Epic]
		if !ok {
			q, _ = b.Quote(ctx, p.Epic)
			quotes[p.Epic] = q
		}
		if q == nil || !tradeable(q.MarketStatus) {
			continue
		}
		if _, in := inRange(p.Action, q.Bid, q.Offer, p.EntryMin, p.EntryMax); in {
			openPaper(p, q, nil, now)
			_ = e.Store.SaveProposal(ctx, p)
		}
	}
}

// trackLive closes a live autopilot position at its time limit and records
// the realized result when the broker has closed it.
func (e *Engine) trackLive(ctx context.Context, uid string, b brokers.Client, r *store.Round, now time.Time) {
	ps, err := b.Positions(ctx)
	if err != nil {
		return
	}
	var pos *capital.Position
	for i := range ps {
		if ps[i].DealID == r.LiveDealID {
			pos = &ps[i]
		}
	}
	if pos != nil {
		w := e.winner(ctx, r)
		if until := liveHoldUntil(w); until != nil && !now.Before(*until) && TradingHours(now) {
			if _, err := e.Exec.Close(ctx, b, uid, "close:"+r.ID+":time:"+now.Format("200601021504"), r.Epic, r.LiveDealID); err != nil && e.Log != nil {
				e.Log.Warn("autopilot time-limit close", "round", r.ID, "err", err)
			}
		}
		return
	}
	// Closed at the broker: find the realized P&L.
	pnl, found, err := realizedPnL(ctx, b, r, now)
	if err != nil {
		return
	}
	if !found {
		// The history can lag: wait up to 30 minutes from when the trade left
		// the broker's positions (not from the round's last save).
		if !strings.Contains(r.LiveNote, liveGoneMark) {
			r.LiveNote += liveGoneMark
			_ = e.Store.SaveRound(ctx, r) // its UpdatedAt marks when it closed
			return
		}
		if now.Sub(r.UpdatedAt) < 30*time.Minute {
			return
		}
	}
	r.LiveNote = strings.ReplaceAll(r.LiveNote, liveGoneMark, "")
	r.LiveStatus = "closed"
	r.LiveClosedAt = &now
	if found {
		r.LivePnL = &pnl
		if r.LiveRisk > 0 {
			rr := round(pnl/r.LiveRisk, 3)
			r.LiveR = &rr
		}
	} else {
		r.LiveNote += "; realized P&L not found in the history"
	}
	if err := e.Store.SaveRound(ctx, r); err != nil {
		return
	}
	e.emit(ctx, store.EvPositionClosed, r.ID, uid, map[string]any{"epic": r.Epic, "team": r.WinnerTeam, "deal_id": r.LiveDealID,
		"pnl": r.LivePnL, "r": r.LiveR})
	text := fmt.Sprintf("%s's %s position closed.", r.WinnerTeam, r.Epic)
	if r.LivePnL != nil {
		text += fmt.Sprintf(" Realized %.2f", *r.LivePnL)
		if r.LiveR != nil {
			text += fmt.Sprintf(" (%+.2fR)", *r.LiveR)
		}
		text += "."
	}
	e.publish(ctx, uid, "autopilot_closed", "Autopilot position closed", text, r.Epic)
}

func (e *Engine) winner(ctx context.Context, r *store.Round) *store.Proposal {
	ps, err := e.Store.Proposals(ctx, store.ProposalFilter{RoundID: r.ID})
	if err != nil {
		return nil
	}
	for _, p := range ps {
		if p.Winner {
			return p
		}
	}
	return nil
}

// maxPaperRechecksPerPass bounds the AI re-checks of waiting paper trades
// each minute.
const maxPaperRechecksPerPass = 4

// paperRecheck gives a paper trade that was told WAIT the same fresh
// confirmation a live candidate gets, once its wait has passed and the price
// is in its range: CONFIRM opens it (and its untouched twin), WAIT holds it
// again, INVALIDATE drops both. It never opens on its own.
func (e *Engine) paperRecheck(ctx context.Context, b brokers.Client, p *store.Proposal, q *capital.Quote,
	waiting []*store.Proposal, now time.Time) {
	var twins []*store.Proposal
	for _, w := range waiting {
		var d struct {
			TwinOf string `json:"twin_of"`
		}
		if json.Unmarshal(w.Detail, &d) == nil && d.TwinOf == p.ID {
			twins = append(twins, w)
		}
	}
	both := append([]*store.Proposal{p}, twins...)
	var d struct {
		Rechecks  int    `json:"paper_rechecks"`
		StudyTeam string `json:"study_team"`
	}
	_ = json.Unmarshal(p.Detail, &d)
	if d.Rechecks >= 6 {
		for _, x := range both {
			x.PaperStatus, x.ExitReason, x.HoldUntil = "missed", "never confirmed after WAIT", nil
			_ = e.Store.SaveProposal(ctx, x)
		}
		return
	}
	l := loadLineup(ctx, e.Store, p.UserID)
	team := p.Team
	if d.StudyTeam != "" {
		team = d.StudyTeam
	}
	routes := l.ChatGPTConfirmers
	for _, t := range l.Teams {
		if t.Name == team {
			routes = []ai.Route{t.Confirmation}
		}
	}
	m, err := b.Market(ctx, p.Epic)
	if err != nil {
		return
	}
	snap := shadow.MarketSnapshot(ctx, b, e.Intel, m, now)
	in := idea{Action: p.Action, EntryMin: p.EntryMin, EntryMax: p.EntryMax, Stop: p.Stop, Target: p.Target}
	cand, _ := json.Marshal(map[string]any{"direction": p.Action, "entry_min": p.EntryMin, "entry_max": p.EntryMax,
		"stop": p.Stop, "target": p.Target, "rationale": anonymize(p.Thesis), "reviews_so_far": d.Rechecks})
	var res *ai.Result
	for _, route := range routes {
		if !e.AI.Has(route.Provider) {
			continue
		}
		res, err = e.AI.Call(ctx, route, ai.Request{Agent: team + ":paper_recheck", Trace: p.RoundID, System: candidateSystem,
			Prompt: snap + "\n\nCandidate (JSON):\n" + string(cand) + levelsLine(in, m.Bid, m.Offer), Schema: candidateSchema,
			MaxTokens: 6000})
		e.record(ctx, p.UserID, p.RoundID, team+":paper_recheck", p.Epic, res, err)
		if err == nil || !errors.Is(err, ai.ErrBudget) {
			break
		}
	}
	var out struct {
		Decision   string  `json:"decision"`
		RetryAfter int     `json:"retry_after_minutes"`
		EntryMin   float64 `json:"entry_min"`
		EntryMax   float64 `json:"entry_max"`
		Stop       float64 `json:"stop"`
		Target     float64 `json:"target"`
	}
	if res == nil || err != nil || json.Unmarshal(res.JSON, &out) != nil {
		for _, x := range both { // not a review: try again later
			setDetail(x, "not_before", now.Add(10*time.Minute).Unix())
			_ = e.Store.SaveProposal(ctx, x)
		}
		return
	}
	for _, x := range both {
		setDetail(x, "paper_rechecks", d.Rechecks+1)
		switch out.Decision {
		case "CONFIRM":
			adj := idea{Action: x.Action, EntryMin: out.EntryMin, EntryMax: out.EntryMax, Stop: out.Stop, Target: out.Target}
			if out.EntryMin > 0 && out.Stop > 0 && out.Target > 0 && levelsOK(adj, q.Bid, q.Offer) == nil {
				x.EntryMin, x.EntryMax, x.Stop, x.Target = out.EntryMin, out.EntryMax, out.Stop, out.Target
			}
			openPaper(x, q, nil, now)
		case "INVALIDATE":
			x.PaperStatus, x.ExitReason, x.HoldUntil = "missed", "the re-check invalidated it", nil
		default: // WAIT
			setDetail(x, "not_before", now.Add(time.Duration(min(max(out.RetryAfter, 5), 120))*time.Minute).Unix())
		}
		_ = e.Store.SaveProposal(ctx, x)
	}
}

// liveHoldUntil is when the live trade's time limit closes it: the owner's
// override (restarted, or removed: nil) or else the idea's own time limit.
// The paper trade keeps its own time limit, so its record stays comparable.
func liveHoldUntil(w *store.Proposal) *time.Time {
	if w == nil {
		return nil
	}
	var d struct {
		NoLimit bool  `json:"live_no_time_limit"`
		Until   int64 `json:"live_hold_until"`
	}
	_ = json.Unmarshal(w.Detail, &d)
	switch {
	case d.NoLimit:
		return nil
	case d.Until > 0:
		t := time.Unix(d.Until, 0).UTC()
		return &t
	}
	return w.HoldUntil
}

// liveGoneMark notes that a live trade has left the broker's positions and
// its realized result is awaited.
const liveGoneMark = "; closed at the broker, waiting for its result"

// realizedPnL is a closed live trade's realized result from the broker's
// transaction history (trade and funding entries of its deal).
func realizedPnL(ctx context.Context, b brokers.Client, r *store.Round, now time.Time) (float64, bool, error) {
	txs, err := b.Transactions(ctx, r.CreatedAt.Add(-time.Hour), now)
	if err != nil {
		return 0, false, err
	}
	var pnl float64
	found := false
	for _, t := range txs {
		if t.DealID == r.LiveDealID && (strings.EqualFold(t.Type, "TRADE") || strings.EqualFold(t.Type, "SWAP")) {
			pnl += t.Amount
			found = true
		}
	}
	return pnl, found, nil
}

// backfillLivePnL looks again for the result of live trades closed in the
// last three days whose realized P&L was not in the history at the time.
func (e *Engine) backfillLivePnL(ctx context.Context, uid string, b brokers.Client, now time.Time) {
	rs, err := e.Store.Rounds(ctx, uid, now.Add(-72*time.Hour), "closed", 200)
	if err != nil {
		return
	}
	for _, r := range rs {
		if r.LivePnL != nil || r.LiveDealID == "" || !strings.Contains(r.LiveNote, "realized P&L not found") {
			continue
		}
		pnl, found, err := realizedPnL(ctx, b, r, now)
		if err != nil || !found {
			continue
		}
		r.LivePnL = &pnl
		if r.LiveRisk > 0 {
			rr := round(pnl/r.LiveRisk, 3)
			r.LiveR = &rr
		}
		r.LiveNote = strings.ReplaceAll(r.LiveNote, "; realized P&L not found in the history", "; realized P&L found later")
		_ = e.Store.SaveRound(ctx, r)
	}
}
