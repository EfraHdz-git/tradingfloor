package trading

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/EfraHdz-git/tradingbud/internal/capital"
	"github.com/EfraHdz-git/tradingbud/internal/notify"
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
	Users     int `json:"users"`
	Checked   int `json:"alerts_checked"`
	Fired     int `json:"alerts_fired"`
	Cancelled int `json:"alerts_cancelled"`
	Errors    int `json:"errors"`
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

// Monitor evaluates every active alert once.
func (s *Service) Monitor(ctx context.Context) (MonitorReport, error) {
	var rep MonitorReport
	users, err := s.store.AlertUserIDs(ctx)
	if err != nil {
		return rep, err
	}
	for _, uid := range users {
		rep.Users++
		alerts, err := s.store.Alerts(ctx, uid, "active")
		if err != nil {
			rep.Errors++
			continue
		}
		b, err := s.brokers.For(ctx, uid)
		if err != nil {
			rep.Errors++
			continue
		}
		var positions []capital.Position
		if needPositions(alerts) {
			if positions, err = b.Positions(ctx); err != nil {
				rep.Errors++
				continue
			}
		}
		quotes := map[string]float64{}
		for _, a := range alerts {
			rep.Checked++
			var pos *capital.Position
			if a.DealID != "" {
				if pos = findPosition(positions, a.DealID); pos == nil {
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
				text = fmt.Sprintf("%s %s %s: price moved %+.2f%% from entry %s (P&L %.2f)", pos.Direction, fmtNum(pos.Size),
					pos.Epic, value, fmtNum(pos.Level), pos.UPL)
			case "pnl_above", "pnl_below":
				value = pos.UPL
				fired = (a.Kind == "pnl_above" && value >= a.Threshold) || (a.Kind == "pnl_below" && value <= a.Threshold)
				text = fmt.Sprintf("%s %s %s: unrealized P&L %.2f", pos.Direction, fmtNum(pos.Size), pos.Epic, value)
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
				text = fmt.Sprintf("%s at %s (alert level %s)", a.Epic, fmtNum(value), fmtNum(a.Threshold))
			}
			if !fired {
				continue
			}
			if ok, err := s.store.SetAlertStatus(ctx, uid, a.ID, "fired"); err != nil || !ok {
				continue
			}
			rep.Fired++
			if a.Note != "" {
				text += "\nNote: " + a.Note
			}
			title := "TradingBud alert: " + a.Epic
			if topic := s.topic(ctx, uid, false); topic != "" {
				if err := s.notifier.Send(ctx, topic, notify.Message{Title: title, Body: text, Priority: "high",
					Tags: []string{"chart_with_upwards_trend"}}); err != nil {
					s.log.Warn("alert push failed", "err", err)
				}
			}
			_ = s.store.Audit(ctx, uid, "monitor", "alert.fired", map[string]any{"id": a.ID, "kind": a.Kind, "value": value})
		}
	}
	return rep, nil
}

func needPositions(as []store.Alert) bool {
	for _, a := range as {
		if a.DealID != "" {
			return true
		}
	}
	return false
}

// topic returns the user's push topic, creating one when create is set.
func (s *Service) topic(ctx context.Context, userID string, create bool) string {
	var t string
	if ok, err := s.store.Setting(ctx, userID, "ntfy_topic", &t); err == nil && ok {
		return t
	}
	if !create {
		return ""
	}
	t = notify.NewTopic()
	if err := s.store.PutSetting(ctx, userID, "ntfy_topic", t); err != nil {
		return ""
	}
	return t
}

// SessionUser resolves the signed-in browser user.
type SessionUser func(*http.Request) (*store.User, error)

// Routes adds the notification settings API and the monitor endpoint.
// monitorToken protects /internal/monitor (Cloud Scheduler sends it).
func (s *Service) Routes(mux *http.ServeMux, session SessionUser, sameOrigin func(http.HandlerFunc) http.HandlerFunc,
	ntfyServer, monitorToken string) {
	mux.HandleFunc("GET /api/notify", func(w http.ResponseWriter, r *http.Request) {
		u, err := session(r)
		if err != nil {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "not signed in"})
			return
		}
		t := s.topic(r.Context(), u.ID, true)
		writeJSON(w, http.StatusOK, map[string]string{"server": ntfyServer, "topic": t})
	})
	mux.HandleFunc("POST /api/notify/test", sameOrigin(func(w http.ResponseWriter, r *http.Request) {
		u, err := session(r)
		if err != nil {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "not signed in"})
			return
		}
		err = s.notifier.Send(r.Context(), s.topic(r.Context(), u.ID, true), notify.Message{Title: "TradingBud test",
			Body: "Notifications work. Approval requests and alerts will arrive here.", Tags: []string{"white_check_mark"}})
		if err != nil {
			writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]bool{"sent": true})
	}))
	mux.HandleFunc("POST /internal/monitor", func(w http.ResponseWriter, r *http.Request) {
		got := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		if monitorToken == "" || subtle.ConstantTimeCompare([]byte(got), []byte(monitorToken)) != 1 {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 50*time.Second)
		defer cancel()
		rep, err := s.Monitor(ctx)
		if err != nil {
			s.log.Error("monitor", "err", err)
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "monitor failed"})
			return
		}
		if rep.Fired > 0 || rep.Errors > 0 {
			s.log.Info("monitor", "users", rep.Users, "checked", rep.Checked, "fired", rep.Fired, "errors", rep.Errors)
		}
		writeJSON(w, http.StatusOK, rep)
	})
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}
