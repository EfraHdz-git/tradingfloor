// Package webapi serves the web UI's data: the live stream, the owner's
// dashboard and the money scorecard. Public endpoints carry no
// money, sizes or reasoning; the owner unlocks the rest with a passkey
// session.
package webapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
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
	TodayRealized(ctx context.Context) (float64, int, error)
	RoundsRunning(ctx context.Context) (int, error)
	SeasonSummary(ctx context.Context, uid string) (*auto.SeasonSummary, error)
	SeasonEnd(ctx context.Context, uid string) (*auto.SeasonPlan, error)
	RequestNewSeason(ctx context.Context, uid, choice string) (string, error)
	EndSeasonNow(ctx context.Context, uid string) (int, error)
	RequestRuleOnly(ctx context.Context, uid string) (string, error)
	RequestRiskLimits(ctx context.Context, uid string, in auto.RiskLimits) (string, error)
	Pause(ctx context.Context, uid, reason string) error
	PaperOnly(ctx context.Context, uid, reason string) error
	RequestResume(ctx context.Context, uid, mode string) (string, error)
	RequestSchedule(ctx context.Context, uid string, s auto.Schedule) (string, error)
	ToriBoardFor(ctx context.Context, uid string) (*auto.ToriBoard, error)
	RequestSizes(ctx context.Context, uid string, sizes map[string]float64) (string, error)
	WatchPrices(uid, epic string) (<-chan auto.Tick, func(), error)
	ToriChartFor(ctx context.Context, uid, epic, tf string, since time.Time, live bool) (*auto.ToriChart, error)
	SetLiveTimeLimit(ctx context.Context, uid, dealID, action string) (*time.Time, error)
	ShadowManager(ctx context.Context, uid string) (*auto.ShadowScore, error)
	OwnerInterventions(ctx context.Context, uid string) (*auto.Interventions, error)
	Rounds(ctx context.Context, uid string, limit int) ([]auto.RoundSummary, error)
	RoundDetail(ctx context.Context, uid, id string) (*auto.RoundDetail, error)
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
	// SameOrigin refuses cross-site requests on the API's POST routes.
	SameOrigin func(http.HandlerFunc) http.HandlerFunc

	scorePublic, scoreOwner, today, season memo
	once                                   sync.Once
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
				if e.Type == "position.closed" {
					a.today.invalidate()
				}
			}
		}
	}
}

// Routes adds the UI's API under /api/app/.
func (a *API) Routes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/app/me", a.me)
	mux.HandleFunc("GET /api/app/stream", a.stream)
	mux.HandleFunc("GET /api/app/scorecard", a.scorecard)
	mux.HandleFunc("GET /api/app/dashboard", a.dashboard)
	mux.HandleFunc("GET /api/app/human", a.human)
	mux.HandleFunc("GET /api/app/activity", a.activity)
	mux.HandleFunc("GET /api/app/season-end", a.seasonEnd)
	mux.HandleFunc("GET /api/app/rounds", a.rounds)
	mux.HandleFunc("GET /api/app/rounds/{id}", a.roundDetail)
	post := a.SameOrigin
	if post == nil {
		post = func(h http.HandlerFunc) http.HandlerFunc { return h }
	}
	mux.HandleFunc("POST /api/app/season/next", post(a.nextSeason))
	mux.HandleFunc("POST /api/app/season/end", post(a.endSeason))
	mux.HandleFunc("POST /api/app/rule-only", post(a.ruleOnly))
	mux.HandleFunc("POST /api/app/risk-limits", post(a.riskLimits))
	mux.HandleFunc("POST /api/app/trading/pause", post(a.pauseTrading))
	mux.HandleFunc("POST /api/app/trading/paper", post(a.paperTrading))
	mux.HandleFunc("GET /api/app/tori", a.tori)
	mux.HandleFunc("GET /api/app/tori/{epic}", a.toriChart)
	mux.HandleFunc("GET /api/app/tori/{epic}/ticks", a.toriTicks)
	mux.HandleFunc("POST /api/app/trading/resume", post(a.resumeTrading))
	mux.HandleFunc("POST /api/app/trading/schedule", post(a.tradingSchedule))
	mux.HandleFunc("POST /api/app/sizes", post(a.sizes))
	mux.HandleFunc("POST /api/app/positions/{deal}/time-limit", post(a.timeLimit))
}

// rounds lists the latest rounds (owner only).
func (a *API) rounds(w http.ResponseWriter, r *http.Request) {
	u, owner := a.owner(r)
	if u == nil {
		http.Error(w, "sign in", http.StatusUnauthorized)
		return
	}
	if !owner {
		http.Error(w, "owner only", http.StatusForbidden)
		return
	}
	rs, err := a.Engine.Rounds(r.Context(), u.ID, 60)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, map[string]any{"rounds": rs}, false)
}

// roundDetail is one round's flow, step by step (owner only). The live
// round panel reads it again each time an agent finishes.
func (a *API) roundDetail(w http.ResponseWriter, r *http.Request) {
	u, owner := a.owner(r)
	if u == nil {
		http.Error(w, "sign in", http.StatusUnauthorized)
		return
	}
	if !owner {
		http.Error(w, "owner only", http.StatusForbidden)
		return
	}
	d, err := a.Engine.RoundDetail(r.Context(), u.ID, r.PathValue("id"))
	if errors.Is(err, store.ErrNotFound) {
		http.Error(w, "no such round", http.StatusNotFound)
		return
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, d, false)
}

// seasonEnd is the ended season's evaluation and proposed lineup (owner
// only); 404 while the season plays.
func (a *API) seasonEnd(w http.ResponseWriter, r *http.Request) {
	u, owner := a.owner(r)
	if u == nil {
		http.Error(w, "sign in", http.StatusUnauthorized)
		return
	}
	if !owner {
		http.Error(w, "owner only", http.StatusForbidden)
		return
	}
	p, err := a.Engine.SeasonEnd(r.Context(), u.ID)
	if errors.Is(err, store.ErrNotFound) {
		http.Error(w, "the season is still playing", http.StatusNotFound)
		return
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, p, false)
}

// ruleOnly asks for the passkey to switch to rule-only trading (owner only).
func (a *API) ruleOnly(w http.ResponseWriter, r *http.Request) {
	u, owner := a.owner(r)
	if u == nil {
		http.Error(w, "sign in", http.StatusUnauthorized)
		return
	}
	if !owner {
		http.Error(w, "owner only", http.StatusForbidden)
		return
	}
	url, err := a.Engine.RequestRuleOnly(r.Context(), u.ID)
	if err != nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusConflict)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
		return
	}
	a.season.invalidate()
	writeJSON(w, map[string]string{"approval_url": url}, false)
}

// timeLimit restarts or removes an open live trade's time limit (owner only).
func (a *API) timeLimit(w http.ResponseWriter, r *http.Request) {
	u, owner := a.owner(r)
	if u == nil {
		http.Error(w, "sign in", http.StatusUnauthorized)
		return
	}
	if !owner {
		http.Error(w, "owner only", http.StatusForbidden)
		return
	}
	var in struct {
		Action string `json:"action"`
	}
	if json.NewDecoder(r.Body).Decode(&in) != nil {
		http.Error(w, "JSON expected", http.StatusBadRequest)
		return
	}
	until, err := a.Engine.SetLiveTimeLimit(r.Context(), u.ID, r.PathValue("deal"), in.Action)
	if err != nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusConflict)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, map[string]any{"closes_at": until}, false)
}

// tori is the Tori trend line strategy's page: lines watched and trades.
func (a *API) tori(w http.ResponseWriter, r *http.Request) {
	u, owner := a.owner(r)
	if u == nil || !owner {
		http.Error(w, "owner only", http.StatusForbidden)
		return
	}
	b, err := a.Engine.ToriBoardFor(r.Context(), u.ID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, b, false)
}

// toriChart is one market's 4-hour chart with the strategy's lines.
func (a *API) toriChart(w http.ResponseWriter, r *http.Request) {
	u, owner := a.owner(r)
	if u == nil || !owner {
		http.Error(w, "owner only", http.StatusForbidden)
		return
	}
	epic := r.PathValue("epic")
	if epic == "" || len(epic) > 32 {
		http.Error(w, "market expected", http.StatusBadRequest)
		return
	}
	var since time.Time
	if v := r.URL.Query().Get("since"); v != "" {
		since, _ = time.Parse(time.RFC3339, v)
	}
	c, err := a.Engine.ToriChartFor(r.Context(), u.ID, epic, r.URL.Query().Get("tf"), since, r.URL.Query().Get("live") == "1")
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	writeJSON(w, c, false)
}

// toriTicks streams a market's live quotes to the chart (server-sent events),
// at most four a second, from Capital.com's price stream.
func (a *API) toriTicks(w http.ResponseWriter, r *http.Request) {
	u, owner := a.owner(r)
	if u == nil || !owner {
		http.Error(w, "owner only", http.StatusForbidden)
		return
	}
	epic := r.PathValue("epic")
	if epic == "" || len(epic) > 32 {
		http.Error(w, "market expected", http.StatusBadRequest)
		return
	}
	fl, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	ch, cancel, err := a.Engine.WatchPrices(u.ID, epic)
	if err != nil {
		http.Error(w, err.Error(), http.StatusServiceUnavailable)
		return
	}
	defer cancel()
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Accel-Buffering", "no")
	fmt.Fprint(w, "retry: 5000\n\n")
	fl.Flush()
	ping := time.NewTicker(20 * time.Second)
	defer ping.Stop()
	send := time.NewTicker(250 * time.Millisecond)
	defer send.Stop()
	var last *auto.Tick
	for {
		select {
		case <-r.Context().Done():
			return
		case t := <-ch:
			last = &t
		case <-send.C:
			if last == nil {
				continue
			}
			b, _ := json.Marshal(last)
			last = nil
			fmt.Fprintf(w, "data: %s\n\n", b)
			fl.Flush()
		case <-ping.C:
			fmt.Fprint(w, ": ping\n\n")
			fl.Flush()
		}
	}
}

// pauseTrading pauses the autopilot at once (owner only, no passkey: it only
// reduces risk).
func (a *API) pauseTrading(w http.ResponseWriter, r *http.Request) {
	u, owner := a.owner(r)
	if u == nil || !owner {
		http.Error(w, "owner only", http.StatusForbidden)
		return
	}
	if err := a.Engine.Pause(r.Context(), u.ID, "paused from the Settings page"); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, map[string]string{"mode": "PAUSED"}, false)
}

// paperTrading stops real orders at once and keeps paper trading running
// (owner only, no passkey: it only reduces risk).
func (a *API) paperTrading(w http.ResponseWriter, r *http.Request) {
	u, owner := a.owner(r)
	if u == nil || !owner {
		http.Error(w, "owner only", http.StatusForbidden)
		return
	}
	if err := a.Engine.PaperOnly(r.Context(), u.ID, "paper only, from the Settings page"); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, map[string]string{"mode": "PAPER"}, false)
}

// resumeTrading asks for the passkey to switch to LIVE or PAPER.
func (a *API) resumeTrading(w http.ResponseWriter, r *http.Request) {
	u, owner := a.owner(r)
	if u == nil || !owner {
		http.Error(w, "owner only", http.StatusForbidden)
		return
	}
	var in struct {
		Mode string `json:"mode"`
	}
	if json.NewDecoder(r.Body).Decode(&in) != nil {
		http.Error(w, "JSON expected", http.StatusBadRequest)
		return
	}
	a.approval(w, func() (string, error) { return a.Engine.RequestResume(r.Context(), u.ID, in.Mode) })
}

// tradingSchedule asks for the passkey to change the trading hours.
func (a *API) tradingSchedule(w http.ResponseWriter, r *http.Request) {
	u, owner := a.owner(r)
	if u == nil || !owner {
		http.Error(w, "owner only", http.StatusForbidden)
		return
	}
	var in auto.Schedule
	if json.NewDecoder(r.Body).Decode(&in) != nil {
		http.Error(w, "JSON expected", http.StatusBadRequest)
		return
	}
	a.approval(w, func() (string, error) { return a.Engine.RequestSchedule(r.Context(), u.ID, in) })
}

// sizes asks for the passkey to change the default size per market.
func (a *API) sizes(w http.ResponseWriter, r *http.Request) {
	u, owner := a.owner(r)
	if u == nil || !owner {
		http.Error(w, "owner only", http.StatusForbidden)
		return
	}
	var in struct {
		Sizes map[string]float64 `json:"sizes"`
	}
	if json.NewDecoder(r.Body).Decode(&in) != nil {
		http.Error(w, "JSON expected", http.StatusBadRequest)
		return
	}
	a.approval(w, func() (string, error) { return a.Engine.RequestSizes(r.Context(), u.ID, in.Sizes) })
}

// approval writes an approval link, or the reason it couldn't be made.
func (a *API) approval(w http.ResponseWriter, f func() (string, error)) {
	url, err := f()
	if err != nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusConflict)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, map[string]string{"approval_url": url}, false)
}

// riskLimits asks for the passkey to change the risk limits (owner only).
func (a *API) riskLimits(w http.ResponseWriter, r *http.Request) {
	u, owner := a.owner(r)
	if u == nil {
		http.Error(w, "sign in", http.StatusUnauthorized)
		return
	}
	if !owner {
		http.Error(w, "owner only", http.StatusForbidden)
		return
	}
	var in auto.RiskLimits
	if json.NewDecoder(r.Body).Decode(&in) != nil {
		http.Error(w, "JSON expected", http.StatusBadRequest)
		return
	}
	url, err := a.Engine.RequestRiskLimits(r.Context(), u.ID, in)
	if err != nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusConflict)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, map[string]string{"approval_url": url}, false)
}

// endSeason ends the season at its current round count (owner only); the
// next pass starts the evaluation.
func (a *API) endSeason(w http.ResponseWriter, r *http.Request) {
	u, owner := a.owner(r)
	if u == nil {
		http.Error(w, "sign in", http.StatusUnauthorized)
		return
	}
	if !owner {
		http.Error(w, "owner only", http.StatusForbidden)
		return
	}
	n, err := a.Engine.EndSeasonNow(r.Context(), u.ID)
	if err != nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusConflict)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
		return
	}
	a.season.invalidate()
	writeJSON(w, map[string]int{"rounds": n}, false)
}

// nextSeason asks for the passkey to start the next season with the
// proposed lineup or the current one; the page goes to the approval.
func (a *API) nextSeason(w http.ResponseWriter, r *http.Request) {
	u, owner := a.owner(r)
	if u == nil {
		http.Error(w, "sign in", http.StatusUnauthorized)
		return
	}
	if !owner {
		http.Error(w, "owner only", http.StatusForbidden)
		return
	}
	var in struct {
		Choice string `json:"choice"`
	}
	if json.NewDecoder(r.Body).Decode(&in) != nil {
		http.Error(w, "JSON expected", http.StatusBadRequest)
		return
	}
	url, err := a.Engine.RequestNewSeason(r.Context(), u.ID, in.Choice)
	if err != nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusConflict)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, map[string]string{"approval_url": url}, false)
}

// activity is public and carries a count only: how many rounds are running
// now. The deploy reads it to wait for a quiet moment.
func (a *API) activity(w http.ResponseWriter, r *http.Request) {
	n, err := a.Engine.RoundsRunning(r.Context())
	if err != nil {
		http.Error(w, "activity unavailable", http.StatusServiceUnavailable)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(map[string]int{"rounds_running": n})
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
	Progress         float64    `json:"progress"`
	Team             string     `json:"team"`                // the autopilot team, or "manual"
	Reason           string     `json:"reason,omitempty"`    // why the autopilot opened it
	ClosesAt         *time.Time `json:"closes_at,omitempty"` // when its time limit closes it
	TimeLimitRemoved bool       `json:"time_limit_removed,omitempty"`
	Opened           string     `json:"opened"`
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
	teamOf, reasonOf, closesOf, removedOf := map[string]string{}, map[string]string{}, map[string]*time.Time{}, map[string]bool{}
	for _, v := range st.OpenLive {
		teamOf[v.DealID], reasonOf[v.DealID], closesOf[v.DealID], removedOf[v.DealID] = v.Team, v.Reason, v.ClosesAt, v.TimeLimitRemoved
	}
	var ps []DashPosition
	for _, p := range acct.Positions {
		dp := DashPosition{DealID: p.DealID, Epic: p.Epic, Name: p.Instrument, Direction: p.Direction, Size: p.Size,
			Entry: p.Level, PnL: p.UPL, Stop: p.StopLevel, Target: p.ProfitLevel, Team: teamOf[p.DealID], Reason: reasonOf[p.DealID], ClosesAt: closesOf[p.DealID], TimeLimitRemoved: removedOf[p.DealID],
			Opened: p.OpenedUTC}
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
	// The season and its AI spend read every decision since it started, so
	// they are cached for a minute.
	season, err := a.season.get(60*time.Second, func() (any, error) { return a.Engine.SeasonSummary(r.Context(), u.ID) })
	if err != nil {
		season = nil
	}
	shadow, _ := a.Engine.ShadowManager(r.Context(), u.ID)
	interventions, _ := a.Engine.OwnerInterventions(r.Context(), u.ID)
	writeJSON(w, map[string]any{
		"account": acct, "positions": ps, "today": today, "season": season, "shadow_manager": shadow, "interventions": interventions, "mode": st.Mode, "in_entry_window": st.InEntryWindow,
		"ai_spend": st.Spend, "rounds_today": st.RoundsToday, "policy": map[string]any{
			"max_daily_loss_pct": st.Policy.MaxDailyLossPct, "max_margin_pct": st.Policy.MaxMarginPct,
			"max_aggregate_risk_pct": st.Policy.MaxAggregateRiskPct, "max_correlated_risk_pct": st.Policy.MaxCorrelatedRiskPct,
			"max_pilot_drawdown_pct": st.Policy.MaxPilotDrawdownPct, "max_risk_per_trade_pct": st.Policy.MaxRiskPerTradePct,
			"instrument_sizes": st.Policy.InstrumentSizes, "markets": st.Policy.Markets,
			"timezone": st.Policy.Timezone, "entry_window_start": st.Policy.EntryWindowStart, "entry_window_end": st.Policy.EntryWindowEnd},
		"mode_reason": st.Reason,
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
