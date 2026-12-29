package auto

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/EfraHdz-git/tradingbud/internal/brokers"
	"github.com/EfraHdz-git/tradingbud/internal/capital"
	"github.com/EfraHdz-git/tradingbud/internal/store"
)

// ChatGPT trades directly (season 2, the owner's decision of 2026-12-28):
// its setups never enter rounds, judges or committees. Like the owner's
// manual trades it chooses its own entry, timing and size: when the price is
// in its entry range the order goes out at its size (the owner's ceiling for
// the market when it gives none). The limits are checked and recorded, never
// enforced. Each trade is kept as a one-line record (trigger chatgpt_direct,
// not a round of the season) so its paper and live results show as the
// chatgpt team's.

// directCandidate handles a ChatGPT setup in season 2.
func (e *Engine) directCandidate(ctx context.Context, c *store.Candidate, now time.Time, rep *CandidateReport) error {
	save := func(status, note string) error {
		c.Log(now, status, note)
		c.NextAt = nil
		return e.Store.UpdateCandidate(ctx, c)
	}
	if !now.Before(c.ExpiresAt) {
		rep.Expired++
		e.publish(ctx, c.UserID, "candidate_expired", "ChatGPT setup expired",
			fmt.Sprintf("ChatGPT's %s %s expired before its entry range was reached.", c.Direction, c.Epic), c.Epic)
		return save(CandExpired, "expired before entry")
	}
	st, err := loadState(ctx, e.Store, c.UserID)
	if err != nil {
		return err
	}
	if st.Mode == ModePaused {
		return save(CandCancelled, "autopilot is paused")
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
	if ok && TradingHours(now) && tradeable(m.MarketStatus) {
		// An entry order with a candle condition also needs a completed
		// candle that closed beyond its level after the order was placed.
		fired, err := e.triggerFired(ctx, b, c, now)
		if err != nil {
			return err
		}
		ok = fired
	} else {
		ok = false
	}
	if !ok {
		next := now.Add(time.Minute)
		c.NextAt = &next
		if note := waitingNote(c); c.Status != CandWaitingPrice || c.LastReason != note {
			c.Log(now, CandWaitingPrice, note)
		}
		return e.Store.UpdateCandidate(ctx, c)
	}
	pol, err := loadPolicy(ctx, e.Store, c.UserID)
	if err != nil {
		return err
	}
	var s Season
	_, _ = e.Store.Setting(ctx, c.UserID, "autopilot_season", &s)
	r := &store.Round{UserID: c.UserID, Season: s.Number, Epic: c.Epic, Trigger: TriggerChatGPTDirect, Status: "decided",
		Labels: map[string]string{}, WinnerTeam: ChatGPTTeam}
	if err := e.Store.SaveRound(ctx, r); err != nil {
		return err
	}
	p := &store.Proposal{RoundID: r.ID, UserID: c.UserID, Season: s.Number, Team: ChatGPTTeam, Epic: c.Epic, Action: c.Direction,
		EntryMin: c.EntryMin, EntryMax: c.EntryMax, Stop: c.Stop, Target: c.Target, MaxHoldMin: c.MaxHoldMin,
		Thesis: c.Rationale, Valid: true, Winner: true, PaperStatus: "none", Kind: store.KindTeam}
	setDetail(p, "candidate_id", c.ID)
	q, qerr := b.Quote(ctx, c.Epic)
	openPaper(p, q, qerr, now)
	if err := e.Store.SaveProposal(ctx, p); err != nil {
		return err
	}
	c.RoundID, c.ProposalID = r.ID, p.ID
	size := pol.InstrumentSizes[c.Epic]
	if c.Size != nil && *c.Size > 0 {
		size = *c.Size
	}
	switch {
	case st.Mode != ModeLive:
		r.LiveNote = "paper mode: tracked on paper only"
	case size <= 0:
		r.LiveStatus, r.LiveNote = "refused", "no size given and no size set for "+c.Epic
	default:
		_ = e.directOpen(ctx, c.UserID, b, pol, r, p, size)
	}
	if err := e.Store.SaveRound(ctx, r); err != nil {
		return err
	}
	status := CandOpen
	switch r.LiveStatus {
	case "open":
		rep.Executed++
		c.DealID = r.LiveDealID
	case "":
		status = CandNotChosen // paper mode
	case "refused":
		status = CandRefused
	default:
		status = CandFailed
	}
	e.publish(ctx, c.UserID, "chatgpt_direct", "ChatGPT setup triggered",
		fmt.Sprintf("ChatGPT's %s %s %s: %s.", c.Direction, num(size), c.Epic, strings.TrimSpace(r.LiveStatus+" "+r.LiveNote)), c.Epic)
	return save(status, r.LiveNote)
}

// directOpen sends ChatGPT's order at its own size. The Risk Engine's verdict
// is recorded (and shown in the note) but does not block or resize it.
func (e *Engine) directOpen(ctx context.Context, uid string, b brokers.Client, pol Policy, r *store.Round, w *store.Proposal, size float64) error {
	e.liveMu.Lock()
	defer e.liveMu.Unlock()
	if prefs, err := b.Preferences(ctx); err != nil || prefs == nil || !prefs.HedgingMode {
		r.LiveStatus, r.LiveNote = "refused", "hedging mode is off or unreadable on the account; the autopilot trades only with hedging on"
		return fmt.Errorf("%s", r.LiveNote)
	}
	limits := "limits not checked"
	if pnl, trades, err := todayPnL(ctx, b, pol, e.now()); err == nil {
		t0 := time.Now()
		if v, err := Evaluate(ctx, b, pol, Proposal{Epic: w.Epic, Direction: w.Action, Entry: (w.EntryMin + w.EntryMax) / 2, Stop: w.Stop,
			Target: w.Target, DayStartEquity: e.dayStartEquity(ctx, uid, b, pol)}, pnl, trades, e.now()); err == nil && v != nil {
			_ = e.Store.SaveRiskCheck(ctx, &store.RiskCheck{UserID: uid, RoundID: r.ID, ProposalID: w.ID, Epic: w.Epic,
				Direction: w.Action, Allowed: v.Allowed, Verdict: v, LatencyUs: time.Since(t0).Microseconds()})
			if reasons := append(append([]string{}, v.Reasons...), v.ExceptionMsg...); len(reasons) > 0 {
				limits = "outside your limits (not enforced): " + strings.Join(reasons, "; ")
			} else {
				limits = "within your limits"
			}
			if v.Size > 0 && v.RiskAcct > 0 {
				r.LiveRisk = round(v.RiskAcct/v.Size*size, 2)
			}
		}
	}
	x, err := e.Exec.Open(ctx, b, OpenOrder{UserID: uid, Key: "chatgpt:" + r.ID, CandidateID: w.ID, Epic: w.Epic,
		Direction: w.Action, Size: size, Stop: w.Stop, Target: w.Target, EntryMin: w.EntryMin, EntryMax: w.EntryMax})
	if err != nil {
		r.LiveStatus, r.LiveNote = "failed", err.Error()
		if x != nil && x.Status == ExecUnknown {
			r.LiveStatus = "unknown"
		}
		return err
	}
	r.LiveStatus, r.LiveDealID, r.LiveSize, r.LiveEntry = "open", x.DealID, size, x.ExecutedPrice
	r.LiveNote = fmt.Sprintf("ChatGPT's own size %s; %s", num(size), limits)
	e.emit(ctx, store.EvPositionOpened, r.ID, uid, map[string]any{"epic": r.Epic, "team": ChatGPTTeam, "deal_id": x.DealID,
		"size": size, "entry": x.ExecutedPrice, "stop": w.Stop, "target": w.Target})
	return nil
}

// Entry-order triggers (season 2): the price inside the entry range is the
// default; a candle_close trigger also waits for a completed candle of its
// timeframe to close beyond its level.

var triggerResolutions = map[string]string{"5m": "MINUTE_5", "15m": "MINUTE_15", "1h": "HOUR"}

// normalizeTrigger checks an entry order's trigger; nil or "price" means the
// price in range is enough.
func normalizeTrigger(t *store.EntryTrigger, direction string) (*store.EntryTrigger, error) {
	if t == nil {
		return nil, nil
	}
	n := *t
	n.Kind = strings.ToLower(strings.TrimSpace(n.Kind))
	n.Timeframe = strings.ToLower(strings.TrimSpace(n.Timeframe))
	n.Side = strings.ToLower(strings.TrimSpace(n.Side))
	switch n.Kind {
	case "", "price":
		return nil, nil
	case "candle_close":
		if _, ok := triggerResolutions[n.Timeframe]; !ok {
			return nil, errors.New("timeframe must be 5m, 15m or 1h")
		}
		if n.Side == "" {
			n.Side = map[string]string{"BUY": "above", "SELL": "below"}[direction]
		}
		if n.Side != "above" && n.Side != "below" {
			return nil, errors.New("side must be above or below")
		}
		if n.Level <= 0 {
			return nil, errors.New("level must be a positive price")
		}
		return &n, nil
	}
	return nil, fmt.Errorf("trigger must be price or candle_close, not %q", t.Kind)
}

// waitingNote says what an entry order is waiting for.
func waitingNote(c *store.Candidate) string {
	rng := fmt.Sprintf("the price inside %s-%s", num(c.EntryMin), num(c.EntryMax))
	if t := c.Trigger; t != nil && t.Kind == "candle_close" {
		return fmt.Sprintf("waiting for a %s candle to close %s %s, with %s", t.Timeframe, t.Side, num(t.Level), rng)
	}
	return "waiting for " + rng + ", then it trades at its own size"
}

// triggerFired says whether the entry order's condition is met: always for
// a price trigger; for candle_close, a completed candle (not the forming
// one) that ended after the order was placed and closed beyond the level.
func (e *Engine) triggerFired(ctx context.Context, b brokers.Client, c *store.Candidate, now time.Time) (bool, error) {
	t := c.Trigger
	if t == nil || t.Kind != "candle_close" {
		return true, nil
	}
	res := triggerResolutions[t.Timeframe]
	step := capital.Resolutions[res]
	if step <= 0 {
		return false, fmt.Errorf("unknown resolution %s", res)
	}
	cs, err := b.Candles(ctx, c.Epic, res, 6)
	if err != nil {
		return false, err
	}
	for i := len(cs) - 1; i >= 0; i-- {
		end := cs[i].Time.Add(step)
		if end.After(now) {
			continue // still forming
		}
		if !end.After(c.CreatedAt) {
			return false, nil // the latest completed candle ended before the order existed
		}
		if t.Side == "above" {
			return cs[i].Close > t.Level, nil
		}
		return cs[i].Close < t.Level, nil
	}
	return false, nil
}
