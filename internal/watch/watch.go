// Package watch keeps an eye on the markets a user subscribes to ("watch
// natural gas") and tells their assistant when something meaningful changes:
// new setups, important moves and structure on their open positions there,
// storage reports, weather shifts and scheduled releases. Moves are measured
// in hourly ATR (how much the market normally moves), not fixed percentages.
// It only informs: it never trades.
package watch

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/EfraHdz-git/tradingbud/internal/analysis"
	"github.com/EfraHdz-git/tradingbud/internal/brokers"
	"github.com/EfraHdz-git/tradingbud/internal/capital"
	"github.com/EfraHdz-git/tradingbud/internal/events"
	"github.com/EfraHdz-git/tradingbud/internal/intel"
	"github.com/EfraHdz-git/tradingbud/internal/store"
)

const (
	// Quiet is the least time between two non-urgent messages for one watch.
	Quiet    = 15 * time.Minute
	MaxWatch = 10
)

type BrokerSource interface {
	For(ctx context.Context, userID string) (brokers.Client, error)
}

type Publisher interface {
	Publish(ctx context.Context, userID string, u events.Update) int
}

type Watcher struct {
	store   *store.Store
	brokers BrokerSource
	intel   *intel.Service
	pub     Publisher
	log     *slog.Logger
	now     func() time.Time

	mu      sync.Mutex
	candles map[string]cachedCandles
}

type cachedCandles struct {
	cs  []capital.Candle
	exp time.Time
}

func New(st *store.Store, b BrokerSource, in *intel.Service, pub Publisher, log *slog.Logger) *Watcher {
	return &Watcher{store: st, brokers: b, intel: in, pub: pub, log: log, now: time.Now, candles: map[string]cachedCandles{}}
}

// Watch is one subscription.
type Watch struct {
	Epic           string    `json:"epic"`
	Since          time.Time `json:"since"`
	HeartbeatHours int       `json:"heartbeat_hours,omitempty"` // 0: 4 h with a position there, else 24 h
}

func (w *Watcher) watches(ctx context.Context, userID string) (map[string]Watch, error) {
	m := map[string]Watch{}
	_, err := w.store.Setting(ctx, userID, "watches", &m)
	return m, err
}

func (w *Watcher) List(ctx context.Context, userID string) ([]Watch, error) {
	m, err := w.watches(ctx, userID)
	var out []Watch
	for _, v := range m {
		out = append(out, v)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Epic < out[j].Epic })
	return out, err
}

// Add starts (or updates) a watch and returns a briefing to start from.
func (w *Watcher) Add(ctx context.Context, userID, epic string, heartbeatHours int) (*Briefing, error) {
	if heartbeatHours < 0 || heartbeatHours > 168 {
		return nil, errors.New("heartbeat_hours must be between 1 and 168 (0 = automatic)")
	}
	b, err := w.brokers.For(ctx, userID)
	if err != nil {
		return nil, err
	}
	if _, err := b.Quote(ctx, epic); err != nil {
		return nil, fmt.Errorf("unknown market %s: %w", epic, err)
	}
	m, err := w.watches(ctx, userID)
	if err != nil {
		return nil, err
	}
	if _, ok := m[epic]; !ok && len(m) >= MaxWatch {
		return nil, fmt.Errorf("at most %d watched markets", MaxWatch)
	}
	m[epic] = Watch{Epic: epic, Since: w.now().UTC(), HeartbeatHours: heartbeatHours}
	if err := w.store.PutSetting(ctx, userID, "watches", m); err != nil {
		return nil, err
	}
	br, err := w.Brief(ctx, userID, epic)
	if err != nil {
		return nil, err
	}
	// Start from what the briefing already told the user.
	st := newState()
	st.LastSent = w.now().UTC()
	st.PriceRef = br.Price
	st.SetupDay = br.SetupDay
	if br.Storage != nil {
		st.StorageWeek = br.Storage.WeekEnding
	}
	if br.Weather != nil {
		st.Weather7, st.Weather14 = br.Weather.Next7.VsNormalPct, br.Weather.Days8_14.VsNormalPct
	}
	_ = w.store.PutSetting(ctx, userID, "watchstate:"+epic, st)
	_ = w.store.Audit(ctx, userID, "chat", "watch.add", map[string]string{"epic": epic})
	return br, nil
}

func (w *Watcher) Remove(ctx context.Context, userID, epic string) error {
	m, err := w.watches(ctx, userID)
	if err != nil {
		return err
	}
	if _, ok := m[epic]; !ok {
		return fmt.Errorf("%s is not being watched", epic)
	}
	delete(m, epic)
	if err := w.store.PutSetting(ctx, userID, "watches", m); err != nil {
		return err
	}
	_ = w.store.PutSetting(ctx, userID, "watchstate:"+epic, map[string]any{})
	return nil
}

// --- market data shared by briefings and passes ---

type tech struct {
	Close, EMA9, EMA21, EMA50, ATR, RSI float64
	SwingHigh, SwingLow                 float64
	Trend                               string
}

func (w *Watcher) hourly(ctx context.Context, b brokers.Client, epic string) ([]capital.Candle, error) {
	w.mu.Lock()
	c, ok := w.candles[epic]
	w.mu.Unlock()
	if ok && w.now().Before(c.exp) {
		return c.cs, nil
	}
	cs, err := b.Candles(ctx, epic, "HOUR", 120)
	if err != nil {
		return nil, err
	}
	w.mu.Lock()
	w.candles[epic] = cachedCandles{cs: cs, exp: w.now().Add(5 * time.Minute)}
	w.mu.Unlock()
	return cs, nil
}

func technicals(cs []capital.Candle) (*tech, error) {
	if len(cs) < 60 {
		return nil, fmt.Errorf("only %d hourly bars", len(cs))
	}
	bars := analysis.FromCandles(cs, time.Hour)
	ser := analysis.Compute(bars)
	i := len(bars) - 1
	t := &tech{Close: bars[i].Close, EMA9: ser.EMA9[i], EMA21: ser.EMA21[i], EMA50: ser.EMA50[i], ATR: ser.ATR[i], RSI: ser.RSI[i]}
	switch {
	case t.EMA9 > t.EMA21 && t.EMA21 > t.EMA50:
		t.Trend = "up (EMA9 > EMA21 > EMA50, hourly)"
	case t.EMA9 < t.EMA21 && t.EMA21 < t.EMA50:
		t.Trend = "down (EMA9 < EMA21 < EMA50, hourly)"
	default:
		t.Trend = "mixed (hourly EMAs not stacked)"
	}
	for _, s := range analysis.Swings(bars) { // oldest first: the last ones win
		if s.Kind == "high" {
			t.SwingHigh = s.Price
		} else {
			t.SwingLow = s.Price
		}
	}
	if math.IsNaN(t.ATR) || t.ATR <= 0 {
		return nil, errors.New("no ATR")
	}
	return t, nil
}

type setupLine struct {
	Day       string  `json:"day"`
	EMA       string  `json:"ema"`
	Direction string  `json:"direction"`
	Tested    bool    `json:"tested_strategy"`
	Close     float64 `json:"close"`
	Stop      float64 `json:"stop_1atr,omitempty"`
	Target    float64 `json:"target_3atr,omitempty"`
}

// dailySetups returns EMA bounces on the last closed UTC day.
func (w *Watcher) dailySetups(ctx context.Context, b brokers.Client, epic string) (string, []setupLine, error) {
	now := w.now().UTC()
	cs, err := b.CandlesRange(ctx, epic, "HOUR", now.Add(-150*24*time.Hour), now)
	if err != nil {
		return "", nil, err
	}
	bars := analysis.ClosedDaily(cs, now)
	if len(bars) < 60 {
		return "", nil, fmt.Errorf("only %d daily bars", len(bars))
	}
	ser := analysis.Compute(bars)
	last := len(bars) - 1
	day := bars[last].Time.Format("2006-01-02")
	var out []setupLine
	for _, bo := range ser.Bounces(last) {
		l := setupLine{Day: day, EMA: bo.EMA, Direction: bo.Direction, Close: bars[last].Close,
			Tested: epic == "NATURALGAS" && bo.EMA == "EMA21"}
		if l.Tested {
			sign := 1.0
			if bo.Direction == "short" {
				sign = -1
			}
			a := ser.ATR[last]
			l.Stop, l.Target = round5(l.Close-sign*a), round5(l.Close+sign*3*a)
		}
		out = append(out, l)
	}
	return day, out, nil
}

func round5(x float64) float64 { return math.Round(x*1e5) / 1e5 }

func num(x float64) string {
	s := fmt.Sprintf("%.5f", x)
	return strings.TrimRight(strings.TrimRight(s, "0"), ".")
}

func sign(dir string) float64 {
	if dir == "SELL" {
		return -1
	}
	return 1
}

func mid(p *capital.Position) float64 { return (p.Bid + p.Offer) / 2 }

func fav(p *capital.Position) float64 { return (mid(p) - p.Level) * sign(p.Direction) }

func pct(p *capital.Position) float64 {
	if p.Level == 0 {
		return 0
	}
	return fav(p) / p.Level * 100
}

func describe(p *capital.Position) string {
	return fmt.Sprintf("%s %s %s from %s", p.Direction, num(p.Size), p.Epic, num(p.Level))
}

func setupText(l setupLine) string {
	t := fmt.Sprintf("%s daily close %s: %s bounce on the %s", l.Day, num(l.Close), l.Direction, l.EMA)
	if l.Tested {
		t += fmt.Sprintf(". This is TradingFloor's tested NATURALGAS rule (about +0.35R per trade historically, ~11 a year, not guaranteed): "+
			"stop %s (1 ATR), target %s (3 ATR)", num(l.Stop), num(l.Target))
	} else {
		t += " (untested for trading; context only)"
	}
	return t
}
