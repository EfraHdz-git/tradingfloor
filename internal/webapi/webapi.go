// Package webapi serves the web UI's data: the live stream, the owner's
// dashboard, the money scorecard and the floor. Public endpoints carry no
// money, sizes or reasoning; the owner unlocks the rest with a passkey
// session.
package webapi

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/EfraHdz-git/tradingbud/internal/auto"
	"github.com/EfraHdz-git/tradingbud/internal/live"
	"github.com/EfraHdz-git/tradingbud/internal/store"
)

// Engine is what the API needs from the autopilot.
type Engine interface {
	Scorecard(ctx context.Context, owner bool) (*auto.Scorecard, error)
	FloorState(ctx context.Context) (*auto.Floor, error)
	TodayRealized(ctx context.Context) (float64, int, error)
	Tickers(ctx context.Context) ([]auto.Ticker, error)
	Status(ctx context.Context, uid string) (*auto.StatusOut, error)
	HumanBoard(ctx context.Context, uid string, since time.Time) (*auto.HumanBoard, error)
}

// API holds the handlers' dependencies.
type API struct {
	Engine  Engine
	Account *live.AccountCache
	Hub     *live.Hub
	// Session returns the signed-in user, or an error when there is none.
	Session func(r *http.Request) (*store.User, error)
	// Pace scales the test round's pauses (1 = real time; tests use less).
	Pace float64

	scorePublic, scoreOwner, floor, today, tickers memo
	once                                           sync.Once
}

// memo caches one computed value for ttl, or until it is marked dirty.
type memo struct {
	mu    sync.Mutex
	val   any
	at    time.Time
	dirty bool
}

func (m *memo) get(ttl time.Duration, f func() (any, error)) (any, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.val != nil && !m.dirty && time.Since(m.at) < ttl {
		return m.val, nil
	}
	v, err := f()
	if err != nil {
		if m.val != nil {
			return m.val, nil // serve the last good value
		}
		return nil, err
	}
	m.val, m.at, m.dirty = v, time.Now(), false
	return v, nil
}

func (m *memo) invalidate() {
	m.mu.Lock()
	m.dirty = true
	m.mu.Unlock()
}

// Watch marks cached views stale when the events that change them arrive.
func (a *API) Watch(ctx context.Context) {
	ch, cancel := a.Hub.Subscribe(true)
	defer cancel()
	for {
		select {
		case <-ctx.Done():
			return
		case e := <-ch:
			switch {
			case e.Type == "round.decided" || e.Type == "position.closed" || e.Type == "position.opened":
				a.scorePublic.invalidate()
				a.scoreOwner.invalidate()
				a.floor.invalidate()
				if e.Type == "position.closed" {
					a.today.invalidate()
				}
			case e.Type == "round.started" || e.Type == "candidate" || e.Type == "position.update":
				a.floor.invalidate()
			}
		}
	}
}

// Routes adds the UI's API under /api/app/.
func (a *API) Routes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/app/me", a.me)
	mux.HandleFunc("GET /api/app/stream", a.stream)
	mux.HandleFunc("GET /api/app/scorecard", a.scorecard)
	mux.HandleFunc("GET /api/app/floor", a.floorState)
	mux.HandleFunc("GET /api/app/tickers", a.tickerBoard)
	mux.HandleFunc("GET /api/app/dashboard", a.dashboard)
	mux.HandleFunc("GET /api/app/human", a.human)
	mux.HandleFunc("POST /api/app/demo", a.demo)
}

func (a *API) owner(r *http.Request) (*store.User, bool) {
	if a.Session == nil {
		return nil, false
	}
	u, err := a.Session(r)
	if err != nil || u == nil {
		return nil, false
	}
	return u, u.Role == "owner"
}

func writeJSON(w http.ResponseWriter, v any, public bool) {
	w.Header().Set("Content-Type", "application/json")
	if public {
		w.Header().Set("Cache-Control", "public, max-age=15")
	} else {
		w.Header().Set("Cache-Control", "no-store")
	}
	_ = json.NewEncoder(w).Encode(v)
}

func (a *API) me(w http.ResponseWriter, r *http.Request) {
	u, owner := a.owner(r)
	out := map[string]any{"signed_in": u != nil, "owner": owner}
	if u != nil {
		out["name"] = u.DisplayName
	}
	writeJSON(w, out, false)
}

func (a *API) stream(w http.ResponseWriter, r *http.Request) {
	_, owner := a.owner(r)
	a.Hub.ServeSSE(w, r, owner)
}

func (a *API) scorecard(w http.ResponseWriter, r *http.Request) {
	_, owner := a.owner(r)
	m := &a.scorePublic
	if owner {
		m = &a.scoreOwner
	}
	v, err := m.get(60*time.Second, func() (any, error) { return a.Engine.Scorecard(r.Context(), owner) })
	if err != nil {
		http.Error(w, "no results yet", http.StatusServiceUnavailable)
		return
	}
	writeJSON(w, v, !owner)
}

func (a *API) floorState(w http.ResponseWriter, r *http.Request) {
	v, err := a.floor.get(20*time.Second, func() (any, error) { return a.Engine.FloorState(r.Context()) })
	if err != nil {
		http.Error(w, "floor unavailable", http.StatusServiceUnavailable)
		return
	}
	writeJSON(w, v, true)
}

// tickerBoard is the pit's board: the markets' prices, read at most once a minute.
func (a *API) tickerBoard(w http.ResponseWriter, r *http.Request) {
	v, err := a.tickers.get(60*time.Second, func() (any, error) { return a.Engine.Tickers(r.Context()) })
	if err != nil {
		http.Error(w, "prices unavailable", http.StatusServiceUnavailable)
		return
	}
	writeJSON(w, v, true)
}

// DashPosition is an open trade on the dashboard.
type DashPosition struct {
	DealID    string   `json:"deal_id"`
	Epic      string   `json:"epic"`
	Name      string   `json:"name"`
	Direction string   `json:"direction"`
	Size      float64  `json:"size"`
	Entry     float64  `json:"entry"`
	Price     float64  `json:"price"` // the side it would close at
	PnL       float64  `json:"pnl"`
	Stop      *float64 `json:"stop,omitempty"`
	Target    *float64 `json:"target,omitempty"`
	// Progress: -1 at the stop, 0 at the entry, 1 at the target.
	Progress float64 `json:"progress"`
	Team     string  `json:"team"` // the autopilot team, or "manual"
	Opened   string  `json:"opened"`
}

func (a *API) dashboard(w http.ResponseWriter, r *http.Request) {
	u, owner := a.owner(r)
	if u == nil {
		http.Error(w, "sign in", http.StatusUnauthorized)
		return
	}
	if !owner {
		http.Error(w, "owner only", http.StatusForbidden)
		return
	}
	acct := a.Account.Get()
	st, err := a.Engine.Status(r.Context(), u.ID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	teamOf := map[string]string{}
	for _, v := range st.OpenLive {
		teamOf[v.DealID] = v.Team
	}
	var ps []DashPosition
	for _, p := range acct.Positions {
		dp := DashPosition{DealID: p.DealID, Epic: p.Epic, Name: p.Instrument, Direction: p.Direction, Size: p.Size,
			Entry: p.Level, PnL: p.UPL, Stop: p.StopLevel, Target: p.ProfitLevel, Team: teamOf[p.DealID], Opened: p.OpenedUTC}
		if dp.Team == "" {
			dp.Team = "manual"
		}
		dp.Price = p.Bid
		if strings.EqualFold(p.Direction, "SELL") {
			dp.Price = p.Offer
		}
		dp.Progress = progress(dp)
		ps = append(ps, dp)
	}
	today, err := a.today.get(60*time.Second, func() (any, error) {
		pnl, n, err := a.Engine.TodayRealized(r.Context())
		if err != nil {
			return nil, err
		}
		return map[string]any{"realized": pnl, "trades": n}, nil
	})
	if err != nil {
		today = map[string]any{"error": "unavailable"}
	}
	writeJSON(w, map[string]any{
		"account": acct, "positions": ps, "today": today, "mode": st.Mode, "in_entry_window": st.InEntryWindow,
		"ai_spend": st.Spend, "rounds_today": st.RoundsToday, "policy": map[string]any{
			"max_daily_loss_pct": st.Policy.MaxDailyLossPct, "max_margin_pct": st.Policy.MaxMarginPct,
			"max_aggregate_risk_pct": st.Policy.MaxAggregateRiskPct},
	}, false)
}

// human is the owner's own trading board (owner only), with the account's
// overall result: the autopilot's live trades plus the owner's.
func (a *API) human(w http.ResponseWriter, r *http.Request) {
	u, owner := a.owner(r)
	if u == nil {
		http.Error(w, "sign in", http.StatusUnauthorized)
		return
	}
	if !owner {
		http.Error(w, "owner only", http.StatusForbidden)
		return
	}
	b, err := a.Engine.HumanBoard(r.Context(), u.ID, time.Now().AddDate(-1, 0, 0))
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, b, false)
}

// progress places the price between the stop (-1), the entry (0) and the target (1).
func progress(p DashPosition) float64 {
	sign := 1.0
	if strings.EqualFold(p.Direction, "SELL") {
		sign = -1
	}
	move := (p.Price - p.Entry) * sign
	switch {
	case move >= 0 && p.Target != nil && (*p.Target-p.Entry)*sign > 0:
		return clamp(move / ((*p.Target - p.Entry) * sign))
	case move < 0 && p.Stop != nil && (p.Entry-*p.Stop)*sign > 0:
		return clamp(move / ((p.Entry - *p.Stop) * sign))
	}
	return 0
}

func clamp(v float64) float64 {
	if v > 1 {
		return 1
	}
	if v < -1 {
		return -1
	}
	return float64(int(v*1000)) / 1000
}
