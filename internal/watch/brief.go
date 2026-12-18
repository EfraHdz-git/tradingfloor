package watch

import (
	"context"
	"time"

	"github.com/EfraHdz-git/tradingbud/internal/intel"
)

type PositionBrief struct {
	DealID      string   `json:"deal_id"`
	Direction   string   `json:"direction"`
	Size        float64  `json:"size"`
	Entry       float64  `json:"entry"`
	MovePct     float64  `json:"move_from_entry_pct"`
	PnL         float64  `json:"unrealized_pnl"`
	StopLevel   *float64 `json:"stop_level,omitempty"`
	ProfitLevel *float64 `json:"profit_level,omitempty"`
}

type WeatherBrief struct {
	Next7    intel.DemandWindow `json:"days_1_7"`
	Days8_14 intel.DemandWindow `json:"days_8_14"`
}

type StorageBrief struct {
	WeekEnding     string  `json:"week_ending"`
	Bcf            float64 `json:"bcf"`
	WeekChange     float64 `json:"week_change_bcf"`
	VsFiveYrAvgPct float64 `json:"vs_five_year_avg_pct"`
	VsYearAgoPct   float64 `json:"vs_year_ago_pct"`
}

// Briefing is the starting picture when a market is watched (or on request).
type Briefing struct {
	Epic        string          `json:"epic"`
	Price       float64         `json:"price"`
	DayChange   float64         `json:"day_change_pct"`
	Trend       string          `json:"trend"`
	RSI         float64         `json:"rsi_hourly"`
	ATRHourly   float64         `json:"atr_hourly"`
	SwingHigh   float64         `json:"last_swing_high"`
	SwingLow    float64         `json:"last_swing_low"`
	Positions   []PositionBrief `json:"your_positions"`
	SetupDay    string          `json:"last_closed_day"`
	Setups      []setupLine     `json:"setups_last_closed_day"`
	Storage     *StorageBrief   `json:"gas_storage,omitempty"`
	Weather     *WeatherBrief   `json:"weather_demand,omitempty"`
	Upcoming    []intel.Event   `json:"high_impact_us_releases_48h"`
	Unavailable []string        `json:"unavailable,omitempty"`
	Watching    string          `json:"what_happens_next"`
}

// Brief builds the current picture of a market for a user.
func (w *Watcher) Brief(ctx context.Context, userID, epic string) (*Briefing, error) {
	b, err := w.brokers.For(ctx, userID)
	if err != nil {
		return nil, err
	}
	q, err := b.Quote(ctx, epic)
	if err != nil {
		return nil, err
	}
	br := &Briefing{Epic: epic, Price: round5((q.Bid + q.Offer) / 2), DayChange: q.ChangePct,
		Watching: "TradingBud checks every minute and sends an update only when something meaningful happens: setups after each " +
			"daily close, moves of about one hourly ATR, breakeven, new best or giving back half of it, structure breaks, " +
			"nearing a stop or take-profit, storage reports and weather shifts (gas), high-impact US releases 30 min ahead, " +
			"and a status every 4 hours with a position there (else daily). It never trades."}
	if cs, err := w.hourly(ctx, b, epic); err == nil {
		if t, err := technicals(cs); err == nil {
			br.Trend, br.RSI, br.ATRHourly = t.Trend, round1(t.RSI), round5(t.ATR)
			br.SwingHigh, br.SwingLow = t.SwingHigh, t.SwingLow
		} else {
			br.Unavailable = append(br.Unavailable, "technicals: "+err.Error())
		}
	} else {
		br.Unavailable = append(br.Unavailable, "candles: "+err.Error())
	}
	if ps, err := b.Positions(ctx); err == nil {
		for i := range ps {
			p := &ps[i]
			if p.Epic != epic {
				continue
			}
			br.Positions = append(br.Positions, PositionBrief{DealID: p.DealID, Direction: p.Direction, Size: p.Size,
				Entry: p.Level, MovePct: round2(pct(p)), PnL: p.UPL, StopLevel: p.StopLevel, ProfitLevel: p.ProfitLevel})
		}
	}
	if day, setups, err := w.dailySetups(ctx, b, epic); err == nil {
		br.SetupDay, br.Setups = day, setups
	} else {
		br.Unavailable = append(br.Unavailable, "daily setups: "+err.Error())
	}
	if w.intel != nil {
		if epic == "NATURALGAS" {
			if s, err := w.intel.GasStorage(ctx); err == nil {
				br.Storage = &StorageBrief{WeekEnding: s.WeekEnding, Bcf: s.Lower48.Bcf, WeekChange: s.Lower48.WeekChange,
					VsFiveYrAvgPct: s.Lower48.VsFiveYrAvgPct, VsYearAgoPct: s.Lower48.VsYearAgoPct}
			}
			if wd, err := w.intel.WeatherDemand(ctx); err == nil {
				br.Weather = &WeatherBrief{Next7: wd.Next7, Days8_14: wd.Days8_14}
			}
		}
		if cal, err := w.intel.EconomicCalendar(ctx, []string{"USD"}, "high"); err == nil {
			now := w.now().UTC()
			for _, e := range cal.Events {
				if e.Time.After(now) && e.Time.Sub(now) <= 48*time.Hour {
					br.Upcoming = append(br.Upcoming, e)
				}
			}
		}
	}
	return br, nil
}

func round1(x float64) float64 { return float64(int64(x*10+0.5*sgn(x))) / 10 }
func round2(x float64) float64 { return float64(int64(x*100+0.5*sgn(x))) / 100 }

func sgn(x float64) float64 {
	if x < 0 {
		return -1
	}
	return 1
}
