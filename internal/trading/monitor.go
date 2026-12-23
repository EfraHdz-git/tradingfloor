package trading

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"strings"
	"time"

	"github.com/EfraHdz-git/tradingbud/internal/brokers"
	"github.com/EfraHdz-git/tradingbud/internal/capital"
	"github.com/EfraHdz-git/tradingbud/internal/events"
	"github.com/EfraHdz-git/tradingbud/internal/health"
	"github.com/EfraHdz-git/tradingbud/internal/store"
)

func jsonUnmarshal(b []byte, v any) error { return json.Unmarshal(b, v) }

// AlertKinds are the supported alert conditions.
var AlertKinds = map[string]string{
	"profit_pct":  "position's price move in its favour reaches this % of the entry price",
	"loss_pct":    "position's price move against it reaches this % of the entry price",
	"pnl_above":   "position's unrealized P&L (account currency) reaches at least this amount",
	"pnl_below":   "position's unrealized P&L (account currency) falls to this amount or lower (use a negative number for a loss)",
	"price_above": "price (mid) reaches this level or higher",
	"price_below": "price (mid) falls to this level or lower",
}

// CreateAlert adds a one-shot alert on a position (deal id) or a market (epic).
func (s *Service) CreateAlert(ctx context.Context, userID, dealID, epic, kind string, threshold float64, note string) (*store.Alert, error) {
	kind = strings.ToLower(strings.TrimSpace(kind))
	if _, ok := AlertKinds[kind]; !ok {
		return nil, fmt.Errorf("unknown alert kind %q", kind)
	}
	b, err := s.brokers.For(ctx, userID)
	if err != nil {
		return nil, err
	}
	positional := kind == "profit_pct" || kind == "loss_pct" || kind == "pnl_above" || kind == "pnl_below"
	switch {
	case dealID != "":
		ps, err := b.Positions(ctx)
		if err != nil {
			return nil, err
		}
		p := findPosition(ps, dealID)
		if p == nil {
			return nil, fmt.Errorf("no open position with deal id %s", dealID)
		}
		epic = p.Epic
	case positional:
		return nil, fmt.Errorf("%s alerts need a deal_id", kind)
	case epic == "":
		return nil, errors.New("give a deal_id or an epic")
	default:
		if _, err := b.Quote(ctx, epic); err != nil {
			return nil, err
		}
	}
	if (kind == "profit_pct" || kind == "loss_pct") && threshold <= 0 {
		return nil, errors.New("percentages must be positive")
	}
	a := &store.Alert{UserID: userID, DealID: dealID, Epic: epic, Kind: kind, Threshold: threshold, Note: note}
	if err := s.store.CreateAlert(ctx, a); err != nil {
		return nil, err
	}
	_ = s.store.Audit(ctx, userID, "chat", "alert.create", a)
	return a, nil
}

// MonitorReport summarises one monitor pass.
type MonitorReport struct {
	Users       int `json:"users"`
	Positions   int `json:"positions"`
	Checked     int `json:"alerts_checked"`
	Fired       int `json:"alerts_fired"`
	Cancelled   int `json:"alerts_cancelled"`
	TakeProfits int `json:"take_profits_set"`
	AutoClosed  int `json:"auto_closed"`
	Closed      int `json:"positions_closed"`
	Updates     int `json:"updates_published"`
	Errors      int `json:"errors"`
}

// move returns the price move in the position's favour, as % of entry.
func move(p *capital.Position) float64 {
	if p.Level <= 0 {
		return 0
	}
	if p.Direction == "SELL" {
		return (p.Level - p.Offer) / p.Level * 100
	}
	return (p.Bid - p.Level) / p.Level * 100
}

// snap is what the monitor remembers about an open position.
type snap struct {
	Epic      string   `json:"epic"`
	Direction string   `json:"direction"`
	Size      float64  `json:"size"`
	Level     float64  `json:"level"`
	Stop      *float64 `json:"stop,omitempty"`
	Profit    *float64 `json:"profit,omitempty"`
	Move      float64  `json:"move_pct"`
}

// monitorState is kept per user between passes.
type monitorState struct {
	Init bool            `json:"init"`
	Open map[string]snap `json:"open"`
	// TP says how the automatic rule treated a deal: auto, manual (the user
	// decided), existing (had one already), closed (auto-closed), failed.
	TP map[string]string `json:"tp"`
}

func (s *Service) state(ctx context.Context, userID string) monitorState {
	var st monitorState
	_, _ = s.store.Setting(ctx, userID, "monitor_state", &st)
	if st.Open == nil {
		st.Open = map[string]snap{}
	}
	if st.TP == nil {
		st.TP = map[string]string{}
	}
	return st
}

// markManualTP records that the user decided a deal's take-profit.
func (s *Service) markManualTP(ctx context.Context, userID, dealID string, manual bool) error {
	st := s.state(ctx, userID)
	if manual {
		st.TP[dealID] = "manual"
	} else {
		delete(st.TP, dealID)
	}
	return s.store.PutSetting(ctx, userID, "monitor_state", st)
}

func (s *Service) publish(ctx context.Context, rep *MonitorReport, userID string, u events.Update) {
	if s.pub == nil {
		return
	}
	rep.Updates += s.pub.Publish(ctx, userID, u)
}

func roundTo(x float64, decimals int) float64 {
	if decimals <= 0 || decimals > 8 {
		decimals = 5
	}
	p := math.Pow(10, float64(decimals))
	return math.Round(x*p) / p
}

// Monitor runs one pass for every user with a broker: closed positions,
// the automatic take-profit, and alerts.
func (s *Service) Monitor(ctx context.Context) (MonitorReport, error) {
	var rep MonitorReport
	users, err := s.store.BrokerUserIDs(ctx)
	if err != nil {
		return rep, err
	}
	for _, uid := range users {
		rep.Users++
		if err := s.monitorUser(ctx, uid, &rep); err != nil {
			rep.Errors++
			s.log.Warn("monitor user", "err", err)
		}
	}
	return rep, nil
}

func (s *Service) monitorUser(ctx context.Context, uid string, rep *MonitorReport) error {
	b, err := s.brokers.For(ctx, uid)
	if err != nil {
		var nc *brokers.NotConnectedError
		if errors.As(err, &nc) {
			return nil
		}
		return err
	}
	positions, err := b.Positions(ctx)
	if err != nil {
		return err
	}
	rep.Positions += len(positions)
	st := s.state(ctx, uid)
	open := map[string]*capital.Position{}
	for i := range positions {
		open[positions[i].DealID] = &positions[i]
	}

	// 1. Positions that closed since the last pass.
	if st.Init {
		for id, sn := range st.Open {
			if open[id] != nil {
				continue
			}
			rep.Closed++
			if st.TP[id] == "closed" { // reported when TradingFloor closed it
				continue
			}
			s.reportClosed(ctx, rep, uid, b, id, sn)
			_ = s.store.MarkTradeClosed(ctx, uid, id, 0)
		}
	}

	// 2. Automatic take-profit.
	auto, err := s.AutoTP(ctx, uid)
	if err != nil {
		return err
	}
	if auto.Pct > 0 {
		for _, p := range positions {
			if _, seen := st.TP[p.DealID]; seen {
				continue
			}
			if p.ProfitLevel != nil {
				st.TP[p.DealID] = "existing"
				continue
			}
			st.TP[p.DealID] = s.applyAutoTP(ctx, rep, uid, b, &p, auto.Pct)
		}
	}

	// 3. Alerts and breakeven rules.
	s.checkAlerts(ctx, rep, uid, b, open)
	s.applyStopRules(ctx, rep, uid, b, open)

	// Remember what is open now; forget deals that are gone.
	st.Init = true
	st.Open = map[string]snap{}
	for _, p := range positions {
		if st.TP[p.DealID] == "closed" {
			continue
		}
		st.Open[p.DealID] = snap{Epic: p.Epic, Direction: p.Direction, Size: p.Size, Level: p.Level, Stop: p.StopLevel,
			Profit: p.ProfitLevel, Move: move(&p)}
	}
	for id := range st.TP {
		if open[id] == nil {
			delete(st.TP, id)
		}
	}
	return s.store.PutSetting(ctx, uid, "monitor_state", st)
}

// applyAutoTP places (or, past the level, executes) the automatic
// take-profit on one position and reports what happened.
func (s *Service) applyAutoTP(ctx context.Context, rep *MonitorReport, uid string, b brokers.Client, p *capital.Position, pct float64) string {
	desc := describe(p)
	if mv := move(p); mv >= pct {
		cf, err := b.Close(ctx, p.DealID)
		if err != nil {
			rep.Errors++
			s.publish(ctx, rep, uid, events.Update{Kind: "auto_close_failed", DealID: p.DealID, Epic: p.Epic,
				Title: "Automatic take-profit could not close " + p.Epic,
				Text:  fmt.Sprintf("%s is %+.2f%% in profit (rule %.2f%%) but closing failed: %v. Check it now.", desc, mv, pct, err)})
			return "failed"
		}
		rep.AutoClosed++
		pnl := p.UPL
		_ = s.store.MarkTradeClosed(ctx, uid, p.DealID, cf.Level)
		_ = s.store.Audit(ctx, uid, "monitor", "auto_take_profit.closed", map[string]any{"deal": p.DealID, "move_pct": mv, "level": cf.Level})
		s.publish(ctx, rep, uid, events.Update{Kind: "auto_close", DealID: p.DealID, Epic: p.Epic, PnL: &pnl,
			Title: fmt.Sprintf("Profit taken: %s closed at %s", p.Epic, fmtNum(cf.Level)),
			Text: fmt.Sprintf("Automatic take-profit (%.2f%%) closed %s at %s, %+.2f%% from entry. Unrealized P&L just before: %.2f "+
				"(account currency); the final figure is in get_performance.", pct, desc, fmtNum(cf.Level), mv, pnl)})
		return "closed"
	}
	sign := 1.0
	if p.Direction == "SELL" {
		sign = -1
	}
	decimals := 5
	if m, err := b.Market(ctx, p.Epic); err == nil && m.Decimals > 0 {
		decimals = m.Decimals
	}
	level := roundTo(p.Level*(1+sign*pct/100), decimals)
	if _, err := b.UpdateLevels(ctx, p.DealID, p.StopLevel, &level); err != nil {
		rep.Errors++
		s.publish(ctx, rep, uid, events.Update{Kind: "take_profit_failed", DealID: p.DealID, Epic: p.Epic,
			Title: "Automatic take-profit failed on " + p.Epic,
			Text:  fmt.Sprintf("Could not place the %.2f%% take-profit at %s on %s: %v", pct, fmtNum(level), desc, err)})
		return "failed"
	}
	rep.TakeProfits++
	_ = s.store.Audit(ctx, uid, "monitor", "auto_take_profit.set", map[string]any{"deal": p.DealID, "level": level, "pct": pct})
	s.publish(ctx, rep, uid, events.Update{Kind: "take_profit_set", DealID: p.DealID, Epic: p.Epic,
		Title: fmt.Sprintf("Take-profit placed on %s at %s", p.Epic, fmtNum(level)),
		Text: fmt.Sprintf("Automatic take-profit: %s will close at %s (%+.2f%% from entry) at Capital.com. Price now %s (%+.2f%%).",
			desc, fmtNum(level), pct, fmtNum((p.Bid+p.Offer)/2), move(p))})
	return "auto"
}

// reportClosed tells the user a position closed, with the realized result
// when Capital.com's history has it.
func (s *Service) reportClosed(ctx context.Context, rep *MonitorReport, uid string, b brokers.Client, dealID string, sn snap) {
	var pnl *float64
	if txs, err := b.Transactions(ctx, s.now().UTC().Add(-72*time.Hour), s.now().UTC()); err == nil {
		var sum float64
		found := false
		for _, t := range txs {
			if strings.EqualFold(t.Type, "TRADE") && t.DealID == dealID {
				sum += t.Amount
				found = true
			}
		}
		if found {
			pnl = &sum
		}
	}
	how := "closed"
	switch {
	case sn.Profit != nil && pnl != nil && *pnl > 0:
		how = "closed by its take-profit at " + fmtNum(*sn.Profit)
	case sn.Stop != nil && pnl != nil && *pnl < 0:
		how = "closed by its stop at " + fmtNum(*sn.Stop)
	}
	desc := fmt.Sprintf("%s %s %s from %s", sn.Direction, fmtNum(sn.Size), sn.Epic, fmtNum(sn.Level))
	text := fmt.Sprintf("%s was %s.", desc, how)
	if pnl != nil {
		text += fmt.Sprintf(" Realized P&L: %.2f (account currency).", *pnl)
	} else {
		text += fmt.Sprintf(" Last seen %+.2f%% from entry; the realized result will show in get_performance.", sn.Move)
	}
	_ = s.store.Audit(ctx, uid, "monitor", "position.closed", map[string]any{"deal": dealID, "pnl": pnl})
	s.publish(ctx, rep, uid, events.Update{Kind: "position_closed", DealID: dealID, Epic: sn.Epic, PnL: pnl,
		Title: "Position closed: " + sn.Epic, Text: text})
}

func (s *Service) checkAlerts(ctx context.Context, rep *MonitorReport, uid string, b brokers.Client, open map[string]*capital.Position) {
	alerts, err := s.store.Alerts(ctx, uid, "active")
	if err != nil {
		rep.Errors++
		return
	}
	quotes := map[string]float64{}
	for _, a := range alerts {
		rep.Checked++
		var pos *capital.Position
		if a.DealID != "" {
			if pos = open[a.DealID]; pos == nil {
				if ok, _ := s.store.SetAlertStatus(ctx, uid, a.ID, "cancelled"); ok {
					rep.Cancelled++
				}
				continue
			}
		}
		value, fired, text := 0.0, false, ""
		switch a.Kind {
		case "profit_pct", "loss_pct":
			value = move(pos)
			fired = (a.Kind == "profit_pct" && value >= a.Threshold) || (a.Kind == "loss_pct" && value <= -a.Threshold)
			text = fmt.Sprintf("%s: price moved %+.2f%% from entry (P&L %.2f).", describe(pos), value, pos.UPL)
		case "pnl_above", "pnl_below":
			value = pos.UPL
			fired = (a.Kind == "pnl_above" && value >= a.Threshold) || (a.Kind == "pnl_below" && value <= a.Threshold)
			text = fmt.Sprintf("%s: unrealized P&L %.2f.", describe(pos), value)
		case "price_above", "price_below":
			if pos != nil {
				value = (pos.Bid + pos.Offer) / 2
			} else if v, ok := quotes[a.Epic]; ok {
				value = v
			} else {
				q, err := b.Quote(ctx, a.Epic)
				if err != nil {
					rep.Errors++
					continue
				}
				value = (q.Bid + q.Offer) / 2
				quotes[a.Epic] = value
			}
			fired = (a.Kind == "price_above" && value >= a.Threshold) || (a.Kind == "price_below" && value <= a.Threshold)
			text = fmt.Sprintf("%s at %s (alert level %s).", a.Epic, fmtNum(value), fmtNum(a.Threshold))
		}
		if !fired {
			continue
		}
		if ok, err := s.store.SetAlertStatus(ctx, uid, a.ID, "fired"); err != nil || !ok {
			continue
		}
		rep.Fired++
		if a.Note != "" {
			text += " Note: " + a.Note
		}
		_ = s.store.Audit(ctx, uid, "monitor", "alert.fired", map[string]any{"id": a.ID, "kind": a.Kind, "value": value})
		s.publish(ctx, rep, uid, events.Update{Kind: "alert_fired", DealID: a.DealID, Epic: a.Epic,
			Title: "Alert: " + a.Epic, Text: text})
	}
}

// ExecuteAndReport runs an approved action and sends its outcome to the
// user's assistant, so the chat learns about it without being asked.
func (s *Service) ExecuteAndReport(ctx context.Context, a *store.Approval) (any, error) {
	res, err := s.Execute(ctx, a)
	var p Payload
	_ = jsonUnmarshal(a.Payload, &p)
	u := events.Update{Kind: "approval_executed", DealID: p.DealID, Epic: p.Epic, Title: "Approved and done: " + p.Title}
	if r, ok := res.(Result); ok {
		u.Text = r.Message
	}
	if err != nil {
		u.Kind, u.Title, u.Text = "approval_failed", "Approved but not done: "+p.Title, err.Error()
	}
	if s.pub != nil {
		s.pub.Publish(ctx, a.UserID, u)
	}
	return res, err
}

// Routes adds the monitor endpoint; monitorToken protects it (Cloud Scheduler sends it).
// Extra work run on each monitor pass after positions and alerts (the market watcher).
type Extra func(ctx context.Context) error

// Protect wraps an internal handler with the scheduler's bearer token.
func Protect(token string, h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		got := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		if token == "" || subtle.ConstantTimeCompare([]byte(got), []byte(token)) != 1 {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
			return
		}
		h(w, r)
	}
}

func (s *Service) Routes(mux *http.ServeMux, monitorToken string, extras ...Extra) {
	mux.HandleFunc("POST /internal/monitor", func(w http.ResponseWriter, r *http.Request) {
		got := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		if monitorToken == "" || subtle.ConstantTimeCompare([]byte(got), []byte(monitorToken)) != 1 {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
			return
		}
		// One pass at a time: if Cloud Scheduler fires while a slow pass is still
		// running, skip instead of acting twice on the same positions.
		if !s.monitorMu.TryLock() {
			writeJSON(w, http.StatusOK, map[string]string{"skipped": "previous pass still running"})
			return
		}
		defer s.monitorMu.Unlock()
		ctx, cancel := context.WithTimeout(r.Context(), 50*time.Second)
		defer cancel()
		started := time.Now()
		rep, err := s.Monitor(ctx)
		if err != nil {
			s.log.Error("monitor", "err", err)
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "monitor failed"})
			return
		}
		for _, x := range extras {
			if err := x(ctx); err != nil {
				s.log.Warn("monitor extra", "err", err)
				rep.Errors++
			}
		}
		took := time.Since(started)
		health.Default.Monitor(took, rep.Errors)
		// One line per pass: Cloud Monitoring counts these ("monitor pass") to alert when passes stop or fail.
		s.log.Info("monitor pass", "duration_ms", took.Milliseconds(), "users", rep.Users, "positions", rep.Positions,
			"fired", rep.Fired, "take_profits", rep.TakeProfits, "auto_closed", rep.AutoClosed, "closed", rep.Closed,
			"updates", rep.Updates, "errors", rep.Errors)
		writeJSON(w, http.StatusOK, rep)
	})
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}
