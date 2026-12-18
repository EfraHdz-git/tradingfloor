package watch

import (
	"context"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/EfraHdz-git/tradingbud/internal/brokers"
	"github.com/EfraHdz-git/tradingbud/internal/capital"
	"github.com/EfraHdz-git/tradingbud/internal/events"
)

// state is remembered per user and watched market between passes.
type state struct {
	LastSent    time.Time            `json:"last_sent"`
	PriceRef    float64              `json:"price_ref"`
	SetupDay    string               `json:"setup_day"`
	StorageWeek string               `json:"storage_week"`
	Weather7    float64              `json:"weather_7"`
	Weather14   float64              `json:"weather_14"`
	Calendar    map[string]bool      `json:"calendar"`
	Weekend     string               `json:"weekend"`
	Positions   map[string]*posState `json:"positions"`
}

type posState struct {
	Ref          float64 `json:"ref"`           // price at the last move report
	Best         float64 `json:"best"`          // best favourable excursion (price units)
	BestReported float64 `json:"best_reported"` //
	GaveBack     bool    `json:"gave_back"`
	InProfit     bool    `json:"in_profit"`
	EMAAgainst   bool    `json:"ema_against"`
	SwingBroken  float64 `json:"swing_broken"`
	NearStop     bool    `json:"near_stop"`
	NearTP       bool    `json:"near_tp"`
}

func newState() *state {
	return &state{Calendar: map[string]bool{}, Positions: map[string]*posState{}}
}

type line struct {
	text   string
	urgent bool
}

// Report summarises a pass.
type Report struct {
	Watches   int `json:"watches"`
	Published int `json:"published"`
	Errors    int `json:"errors"`
}

// Run checks every watch once (called by the minute monitor).
func (w *Watcher) Run(ctx context.Context) (Report, error) {
	var rep Report
	users, err := w.store.BrokerUserIDs(ctx)
	if err != nil {
		return rep, err
	}
	for _, uid := range users {
		ws, err := w.watches(ctx, uid)
		if err != nil || len(ws) == 0 {
			continue
		}
		b, err := w.brokers.For(ctx, uid)
		if err != nil {
			rep.Errors++
			continue
		}
		positions, err := b.Positions(ctx)
		if err != nil {
			rep.Errors++
			continue
		}
		for epic, wt := range ws {
			rep.Watches++
			sent, err := w.check(ctx, uid, b, wt, positions)
			if err != nil {
				rep.Errors++
				w.log.Warn("watch", "epic", epic, "err", err)
			}
			if sent {
				rep.Published++
			}
		}
	}
	return rep, nil
}

func (w *Watcher) check(ctx context.Context, uid string, b brokers.Client, wt Watch, all []capital.Position) (bool, error) {
	epic := wt.Epic
	st := newState()
	if _, err := w.store.Setting(ctx, uid, "watchstate:"+epic, st); err != nil {
		return false, err
	}
	if st.Calendar == nil {
		st.Calendar = map[string]bool{}
	}
	if st.Positions == nil {
		st.Positions = map[string]*posState{}
	}
	cs, err := w.hourly(ctx, b, epic)
	if err != nil {
		return false, err
	}
	t, err := technicals(cs)
	if err != nil {
		return false, err
	}
	q, err := b.Quote(ctx, epic)
	if err != nil {
		return false, err
	}
	price := (q.Bid + q.Offer) / 2
	now := w.now().UTC()
	atr := t.ATR
	var lines []line
	add := func(urgent bool, f string, a ...any) { lines = append(lines, line{fmt.Sprintf(f, a...), urgent}) }

	// Positions in this market.
	var mine []*capital.Position
	open := map[string]bool{}
	for i := range all {
		if all[i].Epic == epic {
			mine = append(mine, &all[i])
			open[all[i].DealID] = true
		}
	}
	for id := range st.Positions {
		if !open[id] {
			delete(st.Positions, id) // closed: the trading monitor reports it
		}
	}
	for _, p := range mine {
		ps := st.Positions[p.DealID]
		f := fav(p)
		sg := sign(p.Direction)
		if ps == nil {
			ps = &posState{Ref: mid(p), Best: math.Max(f, 0), BestReported: math.Max(f, 0), InProfit: f > 0,
				EMAAgainst: sg*(t.Close-t.EMA21) < 0}
			st.Positions[p.DealID] = ps
			add(true, "Now watching your %s: %+.2f%% from entry, P&L %.2f.", describe(p), pct(p), p.UPL)
			continue
		}
		if d := mid(p) - ps.Ref; math.Abs(d) >= atr {
			way := "in your favour"
			if d*sg < 0 {
				way = "against you"
			}
			add(false, "%s moved %s %s (%.1f hourly ATR) since the last update, now %s: %+.2f%% from entry, P&L %.2f.",
				p.Epic, num(math.Abs(d)), way, math.Abs(d)/atr, num(mid(p)), pct(p), p.UPL)
			ps.Ref = mid(p)
		}
		if f > 0.1*atr && !ps.InProfit {
			add(true, "Your %s is back in profit (%+.2f%%, P&L %.2f).", describe(p), pct(p), p.UPL)
			ps.InProfit = true
		} else if f < -0.1*atr && ps.InProfit {
			add(true, "Your %s is now in loss (%+.2f%%, P&L %.2f).", describe(p), pct(p), p.UPL)
			ps.InProfit = false
		}
		if f > ps.Best {
			ps.Best = f
			ps.GaveBack = false
		}
		if ps.Best >= 0.5*atr && ps.Best-ps.BestReported >= 0.5*atr {
			add(false, "New best on your %s: %+.2f%% from entry.", describe(p), ps.Best/p.Level*100)
			ps.BestReported = ps.Best
		}
		if ps.Best >= atr && f <= ps.Best/2 && !ps.GaveBack {
			add(true, "Your %s gave back half of its best profit (best %+.2f%%, now %+.2f%%).", describe(p), ps.Best/p.Level*100, pct(p))
			ps.GaveBack = true
		}
		against := sg*(t.Close-t.EMA21) < 0
		if against && !ps.EMAAgainst {
			add(false, "%s closed the hour on the wrong side of the hourly EMA21 (%s) for your %s.", p.Epic, num(t.EMA21), strings.ToLower(p.Direction))
		}
		ps.EMAAgainst = against
		swing := t.SwingHigh
		if sg > 0 {
			swing = t.SwingLow
		}
		if swing > 0 && (price-swing)*sg < 0 && ps.SwingBroken != swing {
			kind := "above the last hourly swing high"
			if sg > 0 {
				kind = "below the last hourly swing low"
			}
			add(false, "%s broke %s (%s): structure against your %s.", p.Epic, kind, num(swing), strings.ToLower(p.Direction))
			ps.SwingBroken = swing
		}
		exit := p.Bid
		if sg < 0 {
			exit = p.Offer
		}
		if p.StopLevel != nil {
			d := math.Abs(exit - *p.StopLevel)
			if d <= 0.25*atr && !ps.NearStop {
				add(true, "Your %s is within %s of its stop at %s.", describe(p), num(d), num(*p.StopLevel))
				ps.NearStop = true
			} else if d > 0.5*atr {
				ps.NearStop = false
			}
		}
		if p.ProfitLevel != nil {
			d := math.Abs(exit - *p.ProfitLevel)
			if d <= 0.25*atr && !ps.NearTP {
				add(true, "Your %s is within %s of its take-profit at %s.", describe(p), num(d), num(*p.ProfitLevel))
				ps.NearTP = true
			} else if d > 0.5*atr {
				ps.NearTP = false
			}
		}
	}
	if len(mine) > 0 {
		y, wk := now.ISOWeek()
		key := fmt.Sprintf("%d-%d", y, wk)
		if now.Weekday() == time.Friday && now.Hour() >= 19 && st.Weekend != key {
			add(true, "Friday: markets close for the weekend soon. You hold %d %s position(s); weekend news can gap the price on Monday.",
				len(mine), epic)
			st.Weekend = key
		}
	} else if st.PriceRef > 0 && math.Abs(price-st.PriceRef) >= 1.5*atr {
		add(false, "%s moved %s to %s (%.1f hourly ATR) since the last update; trend %s.", epic,
			num(price-st.PriceRef), num(price), math.Abs(price-st.PriceRef)/atr, t.Trend)
		st.PriceRef = price
	}
	if st.PriceRef == 0 {
		st.PriceRef = price
	}

	// A new daily close: setups.
	today := now.Truncate(24 * time.Hour).Add(-24 * time.Hour).Format("2006-01-02")
	if st.SetupDay < today && now.Sub(now.Truncate(24*time.Hour)) >= 15*time.Minute {
		day, setups, err := w.dailySetups(ctx, b, epic)
		if err == nil {
			for _, s := range setups {
				add(true, "Setup on %s: %s.", epic, setupText(s))
			}
			st.SetupDay = day
		}
	}

	// Natural gas fundamentals.
	if epic == "NATURALGAS" && w.intel != nil {
		if s, err := w.intel.GasStorage(ctx); err == nil && s.WeekEnding != st.StorageWeek {
			if st.StorageWeek != "" {
				add(true, "New EIA storage report (week ending %s): %+.0f Bcf to %.0f Bcf, %+.1f%% vs 5-year average, %+.1f%% vs last year.",
					s.WeekEnding, s.Lower48.WeekChange, s.Lower48.Bcf, s.Lower48.VsFiveYrAvgPct, s.Lower48.VsYearAgoPct)
			}
			st.StorageWeek = s.WeekEnding
		}
		if wd, err := w.intel.WeatherDemand(ctx); err == nil {
			if math.Abs(wd.Next7.VsNormalPct-st.Weather7) >= 10 || math.Abs(wd.Days8_14.VsNormalPct-st.Weather14) >= 10 {
				add(false, "Weather outlook shifted: days 1-7 %+.0f%% vs normal degree days (was %+.0f%%), days 8-14 %+.0f%% (was %+.0f%%). "+
					"More heating demand is usually supportive for gas, less is bearish.",
					wd.Next7.VsNormalPct, st.Weather7, wd.Days8_14.VsNormalPct, st.Weather14)
				st.Weather7, st.Weather14 = wd.Next7.VsNormalPct, wd.Days8_14.VsNormalPct
			}
		}
	}

	// High-impact US releases in the next 30 minutes.
	if w.intel != nil {
		if cal, err := w.intel.EconomicCalendar(ctx, currencies(epic), "high"); err == nil {
			for _, e := range cal.Events {
				key := e.Time.Format(time.RFC3339) + " " + e.Title
				if until := e.Time.Sub(now); until > 0 && until <= 30*time.Minute && !st.Calendar[key] {
					add(true, "High-impact %s release in %d min: %s (forecast %s, previous %s). Expect volatility.",
						e.Currency, int(until.Minutes()), e.Title, dash(e.Forecast), dash(e.Previous))
					st.Calendar[key] = true
				}
			}
		}
		for k := range st.Calendar {
			if t, err := time.Parse(time.RFC3339, strings.SplitN(k, " ", 2)[0]); err == nil && now.Sub(t) > 48*time.Hour {
				delete(st.Calendar, k)
			}
		}
	}

	// Heartbeat.
	every := time.Duration(wt.HeartbeatHours) * time.Hour
	if every == 0 {
		every = 24 * time.Hour
		if len(mine) > 0 {
			every = 4 * time.Hour
		}
	}
	urgent := false
	for _, l := range lines {
		urgent = urgent || l.urgent
	}
	quietOver := now.Sub(st.LastSent) >= Quiet
	if len(lines) == 0 && now.Sub(st.LastSent) >= every {
		text := fmt.Sprintf("%s at %s, trend %s, RSI %.0f.", epic, num(price), t.Trend, t.RSI)
		for _, p := range mine {
			text += fmt.Sprintf(" Your %s: %+.2f%%, P&L %.2f.", describe(p), pct(p), p.UPL)
		}
		lines = append(lines, line{text: "Status: " + text})
		quietOver = true
	}
	if len(lines) == 0 {
		// Only bookkeeping changed (flags reset, setups checked): keep it.
		return false, w.store.PutSetting(ctx, uid, "watchstate:"+epic, st)
	}
	if !urgent && !quietOver {
		// Postponed: keep the old markers so these items come back after the
		// quiet period, but remember what was checked.
		old := newState()
		if _, err := w.store.Setting(ctx, uid, "watchstate:"+epic, old); err != nil {
			return false, err
		}
		old.SetupDay, old.StorageWeek = st.SetupDay, st.StorageWeek
		return false, w.store.PutSetting(ctx, uid, "watchstate:"+epic, old)
	}
	var parts []string
	for _, l := range lines {
		parts = append(parts, "• "+l.text)
	}
	st.LastSent = now
	if err := w.store.PutSetting(ctx, uid, "watchstate:"+epic, st); err != nil {
		return false, err
	}
	if w.pub != nil {
		w.pub.Publish(ctx, uid, events.Update{Kind: "watch", Epic: epic, Title: "Watching " + epic,
			Text: strings.Join(parts, "\n")})
	}
	return true, nil
}

func dash(s string) string {
	if s == "" {
		return "n/a"
	}
	return s
}

// currencies are the economies whose releases move a market.
func currencies(epic string) []string {
	if len(epic) == 6 && strings.ToUpper(epic) == epic && !strings.Contains(epic, "_") {
		switch epic[:3] + epic[3:] {
		case "EURUSD", "GBPUSD", "USDJPY", "AUDUSD", "USDCAD", "USDCHF", "NZDUSD", "EURGBP", "EURJPY", "GBPJPY":
			return []string{epic[:3], epic[3:]}
		}
	}
	return []string{"USD"}
}
