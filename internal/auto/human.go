package auto

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/EfraHdz-git/tradingbud/internal/brokers"
	"github.com/EfraHdz-git/tradingbud/internal/capital"
	"github.com/EfraHdz-git/tradingbud/internal/store"
)

// The human channel (decided 2026-12-23): the owner's own trades, measured
// apart from the autopilot. Every position on the account that the autopilot
// didn't open is the owner's: placed through TradingFloor (place_trade) or
// directly on Capital.com. They are reconciled from the broker's activity and
// transactions; the owner's intent is never guessed (HUMAN_UNCLASSIFIED until
// the owner classifies a trade or links it to an AI proposal).

// HumanReport says what a reconciliation found.
type HumanReport struct {
	Seen, New, Updated, Closed int
	Errors                     []string
	// What the broker's history held, for diagnosis: activity count by kind.
	Activities map[string]int   `json:",omitempty"`
	Samples    []map[string]any `json:",omitempty"` // one raw entry per kind
	// With debug: every activity and transaction read, compacted.
	Debug []string `json:",omitempty"`
}

const humanLookback = 3 * 24 * time.Hour

// ReconcileHuman records the owner's trades from the broker's history.
// removedDeals are deals the owner had removed from the records (2026-12-31,
// see the store migration): the sync never imports them again.
var removedDeals = map[string]bool{
	"00000000-843a-01af-0426-8d810000d60e": true, // the rule's oil sell of 2026-12-30, its stop moved by hand
	"00000000-8440-eb92-0426-8d810000d60e": true, // the owner's own oil sell of 2026-12-30
}

func (e *Engine) ReconcileHuman(ctx context.Context) (*HumanReport, error) {
	uid, b, err := e.owner(ctx)
	if err != nil {
		return nil, err
	}
	return e.reconcileHuman(ctx, uid, b)
}

func (e *Engine) reconcileHuman(ctx context.Context, uid string, b brokers.Client) (*HumanReport, error) {
	rep := &HumanReport{}
	now := e.now().UTC()
	from := now.Add(-humanLookback)
	// What the autopilot opened is AUTONOMOUS, never human.
	auto := map[string]bool{}
	rounds, err := e.Store.Rounds(ctx, uid, from.Add(-7*24*time.Hour), "", 5000)
	if err != nil {
		return nil, err
	}
	for _, r := range rounds {
		if r.LiveDealID != "" {
			auto[r.LiveDealID] = true
		}
	}
	placed, _ := e.Store.PlacedTrades(ctx, uid, from.Add(-7*24*time.Hour))
	// Capital.com limits the history range: read it a day at a time.
	var acts []capital.Activity
	var txs []capital.Transaction
	for t := from; t.Before(now); t = t.Add(24 * time.Hour) {
		end := t.Add(24 * time.Hour)
		if end.After(now) {
			end = now
		}
		a, err := b.Activity(ctx, t, end)
		if err != nil {
			rep.Errors = append(rep.Errors, "activity: "+err.Error())
			continue
		}
		acts = append(acts, a...)
		if tx, err := b.Transactions(ctx, t, end); err == nil {
			txs = append(txs, tx...)
		}
	}
	sort.Slice(acts, func(i, j int) bool { return acts[i].DateUTC < acts[j].DateUTC })
	if humanDebug(ctx) {
		for _, a := range acts {
			st, pf := "", ""
			if a.Stop != nil {
				st = num(*a.Stop)
			}
			if a.Profit != nil {
				pf = num(*a.Profit)
			}
			rep.Debug = append(rep.Debug, strings.Join([]string{"A", a.DateUTC, a.DealID, a.Epic, a.Type, a.Status, a.Source,
				a.Direction, num(a.Size), num(a.Level), st, pf, fmt.Sprint(a.Raw["details"])}, " | "))
		}
		for _, t := range txs {
			rep.Debug = append(rep.Debug, strings.Join([]string{"T", t.Date, t.DealID, t.Type, num(t.Amount), t.Currency,
				t.Reference, t.Instrument, t.Note}, " | "))
		}
	}
	open := map[string]capital.Position{}
	if ps, err := b.Positions(ctx); err == nil {
		for _, p := range ps {
			open[p.DealID] = p
		}
	}
	pol, _ := loadPolicy(ctx, e.Store, uid)
	ref := e.dayStartEquity(ctx, uid, b, pol)

	// Group the history by position: the opening, the changes, the close.
	type life struct {
		open   *capital.Activity
		closes []capital.Activity
		other  []capital.Activity
	}
	lives := map[string]*life{}
	get := func(id string) *life {
		l := lives[id]
		if l == nil {
			l = &life{}
			lives[id] = l
		}
		return l
	}
	rep.Activities = map[string]int{}
	for i := range acts {
		a := acts[i]
		k := a.Type + "/" + a.Status + "/" + strings.Join(a.Actions, "+")
		if rep.Activities[k] == 0 && a.Raw != nil {
			rep.Samples = append(rep.Samples, a.Raw)
		}
		rep.Activities[k]++
		if a.Status != "" && !strings.EqualFold(a.Status, "ACCEPTED") {
			continue
		}
		// Capital.com's history (seen 2026-12-23): a position's opening and its
		// close are POSITION entries under its deal id, the close carrying the
		// opening price (openPrice) and the exit as its level; stop and target
		// changes are EDIT_STOP_AND_LIMIT. Working orders carry another id and
		// are skipped. Action lists, when the broker sends them, also count.
		switch humanKind(a) {
		case "OPENED":
			if l := get(a.DealID); l.open == nil {
				l.open = &acts[i]
			}
		case "CLOSED":
			id := a.DealID
			if len(a.Affected) > 0 && has(a.Actions, "POSITION_CLOSED") {
				id = a.Affected[0]
			}
			get(id).closes = append(get(id).closes, a)
		case "STOP/TARGET":
			get(a.DealID).other = append(get(a.DealID).other, a)
		}
	}
	// Realized money and costs per deal.
	pnl, costs := map[string]float64{}, map[string]float64{}
	seenPnL, cur := map[string]bool{}, map[string]string{}
	for _, t := range txs {
		ids := []string{t.DealID, t.Reference}
		for _, id := range ids {
			if id == "" || lives[id] == nil {
				continue
			}
			switch strings.ToUpper(t.Type) {
			case "TRADE":
				pnl[id] += t.Amount
				seenPnL[id], cur[id] = true, t.Currency
			case "SWAP", "FUNDING", "COMMISSION", "INTEREST":
				costs[id] += t.Amount
			}
			break
		}
	}
	for id, l := range lives {
		if l.open == nil || auto[id] || removedDeals[id] {
			continue
		}
		rep.Seen++
		h, err := e.Store.HumanTradeByDeal(ctx, uid, id)
		isNew := errors.Is(err, store.ErrNotFound)
		if err != nil && !isNew {
			rep.Errors = append(rep.Errors, err.Error())
			continue
		}
		if isNew {
			h = &store.HumanTrade{UserID: uid, DealID: id, Status: "open", Channel: store.ChannelUnclassified, Origin: "broker"}
		}
		o := l.open
		h.Epic, h.Direction, h.Size, h.Entry = o.Epic, o.Direction, o.Size, o.Level
		h.OpenedAt = parseUTC(o.DateUTC, now)
		// The first stop and target set (at the opening or soon after): R is
		// measured against that stop, and a stop set late is noted.
		stopDelay := -1.0
		for _, a := range append([]capital.Activity{*o}, l.other...) {
			if a.Stop != nil && *a.Stop > 0 && h.Stop == 0 {
				h.Stop, stopDelay = *a.Stop, parseUTC(a.DateUTC, now).Sub(h.OpenedAt).Minutes()
			}
			if a.Profit != nil && *a.Profit > 0 && h.Target == 0 {
				h.Target = *a.Profit
			}
		}
		if p, ok := placed[id]; ok {
			h.Origin, h.RequestedSize = "tradingfloor", p.Size
			if aid, _ := p.Meta["approval"].(string); aid != "" {
				if ap, err := e.Store.Approval(ctx, aid); err == nil {
					var pl struct {
						Override bool `json:"override"`
					}
					_ = json.Unmarshal(ap.Payload, &pl)
					if pl.Override {
						h.Compliance = map[string]any{"approved_exception": "limits overridden by passkey for this trade"}
					}
				}
			}
		}
		h.Events = mergeEvents(h.Events, append(append([]capital.Activity{*o}, l.other...), l.closes...))
		if len(l.closes) > 0 {
			c := l.closes[len(l.closes)-1]
			if _, still := open[id]; !still {
				t := parseUTC(c.DateUTC, now)
				h.Status, h.ClosedAt, h.Exit = "closed", &t, c.Level
			}
		}
		if seenPnL[id] {
			v := round(pnl[id], 2)
			h.PnL = &v
		}
		h.Costs = round(costs[id], 2)
		if c := cur[id]; c != "" {
			h.Currency = c
		} else if p, ok := open[id]; ok && p.PnLCurrency != "" {
			h.Currency = p.PnLCurrency
		}
		// R against the stop at entry (a price ratio, so no currency is needed).
		if h.Status == "closed" && h.Stop > 0 && h.Exit > 0 && h.Entry != h.Stop {
			sign := 1.0
			if strings.EqualFold(h.Direction, "SELL") {
				sign = -1
			}
			r := round((h.Exit-h.Entry)*sign/math.Abs(h.Entry-h.Stop), 3)
			h.R = &r
		}
		h.Compliance = humanCompliance(h, pol, ref, stopDelay)
		if err := e.Store.SaveHumanTrade(ctx, h); err != nil {
			rep.Errors = append(rep.Errors, err.Error())
			continue
		}
		switch {
		case isNew:
			rep.New++
		default:
			rep.Updated++
		}
		if h.Status == "closed" {
			rep.Closed++
		}
	}
	return rep, nil
}

type humanDebugKey struct{}

// WithHumanDebug asks ReconcileHuman to list what the broker returned.
func WithHumanDebug(ctx context.Context) context.Context {
	return context.WithValue(ctx, humanDebugKey{}, true)
}

func humanDebug(ctx context.Context) bool { v, _ := ctx.Value(humanDebugKey{}).(bool); return v }

// humanCompliance checks a human trade against the owner's policy: a stop at
// entry, and the money at risk within the per-trade limit (when it can be
// known: from the realized result per point).
func humanCompliance(h *store.HumanTrade, pol Policy, ref, stopDelay float64) map[string]any {
	c := map[string]any{}
	if v, ok := h.Compliance["approved_exception"]; ok {
		c["approved_exception"] = v
	}
	var violations []string
	if h.Stop == 0 {
		violations = append(violations, "no stop loss")
	} else if stopDelay >= 1 {
		c["stop_set_after_minutes"] = round(stopDelay, 1)
	}
	if h.Stop > 0 && h.PnL != nil && h.Exit > 0 && h.Exit != h.Entry && ref > 0 {
		perPoint := math.Abs(*h.PnL / (h.Exit - h.Entry))
		risk := perPoint * math.Abs(h.Entry-h.Stop)
		c["risk_at_stop"], c["risk_pct_of_equity"] = round(risk, 2), round(100*risk/ref, 2)
		if pol.MaxRiskPerTradePct > 0 && 100*risk/ref > pol.MaxRiskPerTradePct {
			violations = append(violations, "risk above the per-trade limit")
		}
	}
	c["violations"] = violations
	_, exc := c["approved_exception"]
	c["compliant"] = len(violations) == 0 || exc
	return c
}

func mergeEvents(have []store.HumanEvent, acts []capital.Activity) []store.HumanEvent {
	seen := map[string]bool{}
	for _, e := range have {
		seen[e.At.Format(time.RFC3339)+e.Action] = true
	}
	for _, a := range acts {
		action := humanKind(a)
		at := parseUTC(a.DateUTC, time.Now())
		if seen[at.Format(time.RFC3339)+action] {
			continue
		}
		seen[at.Format(time.RFC3339)+action] = true
		have = append(have, store.HumanEvent{At: at, Action: action, By: who(a.Source), Detail: levels(a)})
	}
	sort.Slice(have, func(i, j int) bool { return have[i].At.Before(have[j].At) })
	return have
}

// humanKind names a broker activity: OPENED, CLOSED, STOP/TARGET or "".
func humanKind(a capital.Activity) string {
	if a.Status != "" && !strings.EqualFold(a.Status, "ACCEPTED") {
		return ""
	}
	switch {
	case has(a.Actions, "POSITION_OPENED"):
		return "OPENED"
	case has(a.Actions, "POSITION_CLOSED"), has(a.Actions, "POSITION_PARTIALLY_CLOSED"):
		return "CLOSED"
	}
	switch strings.ToUpper(a.Type) {
	case "POSITION":
		if d, _ := a.Raw["details"].(map[string]any); d != nil && d["openPrice"] != nil {
			return "CLOSED"
		}
		return "OPENED"
	case "EDIT_STOP_AND_LIMIT":
		return "STOP/TARGET"
	}
	return ""
}

// who reads Capital.com's activity source.
func who(source string) string {
	switch strings.ToUpper(source) {
	case "USER":
		return "owner"
	case "SL":
		return "stop loss"
	case "TP":
		return "take profit"
	case "SYSTEM", "DEALER", "CLOSE_OUT":
		return "broker"
	}
	if source == "" {
		return "unknown"
	}
	return strings.ToLower(source)
}

func levels(a capital.Activity) string {
	var parts []string
	if a.Size > 0 {
		parts = append(parts, "size "+num(a.Size))
	}
	if a.Level > 0 {
		parts = append(parts, "at "+num(a.Level))
	}
	if a.Stop != nil {
		parts = append(parts, "stop "+num(*a.Stop))
	}
	if a.Profit != nil {
		parts = append(parts, "target "+num(*a.Profit))
	}
	return strings.Join(parts, ", ")
}

func parseUTC(s string, fallback time.Time) time.Time {
	for _, f := range []string{"2006-01-02T15:04:05.000", "2006-01-02T15:04:05", time.RFC3339, "2006/01/02 15:04:05"} {
		if t, err := time.Parse(f, s); err == nil {
			return t.UTC()
		}
	}
	return fallback.UTC()
}

// AnnotateHuman adds the owner's note to a human trade.
func (e *Engine) AnnotateHuman(ctx context.Context, uid, dealID, text string) (*store.HumanTrade, error) {
	h, err := e.Store.HumanTradeByDeal(ctx, uid, dealID)
	if err != nil {
		return nil, err
	}
	h.Notes = append(h.Notes, store.HumanNote{At: e.now().UTC(), Text: clipText(strings.TrimSpace(text), 1000)})
	return h, e.Store.SaveHumanTrade(ctx, h)
}

// ClassifyHuman records the owner's own statement of a trade's channel:
// HUMAN_MANUAL, or HUMAN_AI_ASSISTED with the round (and its winning
// proposal) the trade was based on.
func (e *Engine) ClassifyHuman(ctx context.Context, uid, dealID, channel, roundID string) (*store.HumanTrade, error) {
	h, err := e.Store.HumanTradeByDeal(ctx, uid, dealID)
	if err != nil {
		return nil, err
	}
	switch channel {
	case store.ChannelManual:
		h.Channel, h.RoundID, h.ProposalID = channel, "", ""
	case store.ChannelAIAssisted:
		if roundID == "" {
			return nil, errors.New("an AI-assisted trade needs the round it was based on")
		}
		r, err := e.Store.Round(ctx, roundID)
		if err != nil || r.UserID != uid {
			return nil, errors.New("round not found")
		}
		h.Channel, h.RoundID = channel, r.ID
		if w := e.winner(ctx, r); w != nil {
			h.ProposalID = w.ID
		}
	default:
		return nil, errors.New("channel must be HUMAN_MANUAL or HUMAN_AI_ASSISTED")
	}
	h.Events = append(h.Events, store.HumanEvent{At: e.now().UTC(), Action: "CLASSIFIED " + channel, By: "owner"})
	return h, e.Store.SaveHumanTrade(ctx, h)
}

// HumanStats are the owner's results for one channel (or all of them).
type HumanStats struct {
	Channel      string   `json:"channel"`
	Trades       int      `json:"trades"`
	Closed       int      `json:"closed"`
	Open         int      `json:"open"`
	Money        float64  `json:"money"` // realized result, costs included
	Costs        float64  `json:"costs"`
	Currency     string   `json:"currency,omitempty"`
	WinRate      *float64 `json:"win_rate,omitempty"`
	ProfitFactor *float64 `json:"profit_factor,omitempty"`
	Expectancy   *float64 `json:"expectancy,omitempty"` // money per closed trade
	CumR         float64  `json:"cum_r"`
	RTrades      int      `json:"r_trades"` // closed trades with a stop, so an R
	MaxDrawdown  float64  `json:"max_drawdown"`
	Compliance   *float64 `json:"compliance_rate,omitempty"`
	HoldMinutes  *float64 `json:"avg_hold_minutes,omitempty"`
	// Intervention: the owner's R minus the linked AI proposal's paper R, on
	// trades where both are closed.
	Intervention      *float64 `json:"intervention_r,omitempty"`
	InterventionCount int      `json:"intervention_trades"`
}

// HumanBoard is the human trading leaderboard: kept apart from the teams and
// the committee, added to them only in the account's overall result.
type HumanBoard struct {
	All      HumanStats          `json:"all"`
	Channels []HumanStats        `json:"channels"`
	Trades   []*store.HumanTrade `json:"trades"`
}

func (e *Engine) HumanBoard(ctx context.Context, uid string, since time.Time) (*HumanBoard, error) {
	hs, err := e.Store.HumanTrades(ctx, uid, since)
	if err != nil {
		return nil, err
	}
	// Linked proposals' paper results, for intervention value.
	paper := map[string]*float64{}
	for _, h := range hs {
		if h.RoundID == "" || h.ProposalID == "" {
			continue
		}
		ps, err := e.Store.Proposals(ctx, store.ProposalFilter{UserID: uid, RoundID: h.RoundID, Limit: 100})
		if err != nil {
			continue
		}
		for _, p := range ps {
			if p.ID == h.ProposalID && p.ClosedAt != nil {
				paper[h.ID] = p.R
			}
		}
	}
	board := &HumanBoard{Trades: hs, All: humanStats("ALL", hs, paper)}
	for _, ch := range []string{store.ChannelManual, store.ChannelAIAssisted, store.ChannelUnclassified} {
		var sub []*store.HumanTrade
		for _, h := range hs {
			if h.Channel == ch {
				sub = append(sub, h)
			}
		}
		if len(sub) > 0 {
			board.Channels = append(board.Channels, humanStats(ch, sub, paper))
		}
	}
	return board, nil
}

func humanStats(channel string, hs []*store.HumanTrade, paper map[string]*float64) HumanStats {
	s := HumanStats{Channel: channel, Trades: len(hs)}
	closed := make([]*store.HumanTrade, 0, len(hs))
	for _, h := range hs {
		if h.Status == "closed" && h.PnL != nil {
			closed = append(closed, h)
		} else if h.Status != "closed" {
			s.Open++
		}
	}
	sort.Slice(closed, func(i, j int) bool { return closed[i].ClosedAt.Before(*closed[j].ClosedAt) })
	var wins, gross, loss, eq, peak, comp, compN, hold, iv float64
	for _, h := range closed {
		m := *h.PnL + h.Costs
		s.Money += m
		s.Costs += h.Costs
		if s.Currency == "" {
			s.Currency = h.Currency
		}
		if m > 0 {
			wins++
			gross += m
		} else {
			loss -= m
		}
		eq += m
		peak = math.Max(peak, eq)
		s.MaxDrawdown = math.Max(s.MaxDrawdown, peak-eq)
		if h.R != nil {
			s.CumR += *h.R
			s.RTrades++
			if pr, ok := paper[h.ID]; ok && pr != nil {
				iv += *h.R - *pr
				s.InterventionCount++
			}
		}
		if ok, has := h.Compliance["compliant"].(bool); has {
			compN++
			if ok {
				comp++
			}
		}
		hold += h.ClosedAt.Sub(h.OpenedAt).Minutes()
	}
	s.Closed = len(closed)
	ptr := func(v float64) *float64 { v = round(v, 3); return &v }
	if n := float64(len(closed)); n > 0 {
		s.WinRate, s.Expectancy, s.HoldMinutes = ptr(wins/n), ptr(s.Money/n), ptr(hold/n)
		if loss > 0 {
			s.ProfitFactor = ptr(gross / loss)
		}
	}
	if compN > 0 {
		s.Compliance = ptr(comp / compN)
	}
	if s.InterventionCount > 0 {
		s.Intervention = ptr(iv)
	}
	s.Money, s.Costs, s.CumR, s.MaxDrawdown = round(s.Money, 2), round(s.Costs, 2), round(s.CumR, 3), round(s.MaxDrawdown, 2)
	return s
}

// ClearHumanNotes removes the owner's notes from a trade.
func (e *Engine) ClearHumanNotes(ctx context.Context, uid, dealID string) (*store.HumanTrade, error) {
	h, err := e.Store.HumanTradeByDeal(ctx, uid, dealID)
	if err != nil {
		return nil, err
	}
	h.Notes = nil
	return h, e.Store.SaveHumanTrade(ctx, h)
}
