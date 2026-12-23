package trading

import (
	"context"
	"errors"
	"fmt"
	"math"
	"sort"
	"time"

	"github.com/EfraHdz-git/tradingbud/internal/analysis"
	"github.com/EfraHdz-git/tradingbud/internal/brokers"
	"github.com/EfraHdz-git/tradingbud/internal/capital"
	"github.com/EfraHdz-git/tradingbud/internal/events"
)

// hourlyATR is the 14-period ATR of hourly candles, the "normal move" unit.
func hourlyATR(ctx context.Context, b brokers.Client, epic string) (float64, error) {
	cs, err := b.Candles(ctx, epic, "HOUR", 120)
	if err != nil {
		return 0, err
	}
	if len(cs) < 30 {
		return 0, fmt.Errorf("only %d hourly bars for %s", len(cs), epic)
	}
	ser := analysis.Compute(analysis.FromCandles(cs, time.Hour))
	a := ser.ATR[len(cs)-1]
	if math.IsNaN(a) || a <= 0 {
		return 0, errors.New("no ATR")
	}
	return a, nil
}

// RequestTrailingStop creates the approval for a broker-side trailing stop on
// one position. Give exactly one of distance (price units), atrMult (hourly
// ATR multiples) or pct (% of the current price).
func (s *Service) RequestTrailingStop(ctx context.Context, userID, dealID string, distance, atrMult, pct *float64) (*Pending, error) {
	n := 0
	for _, v := range []*float64{distance, atrMult, pct} {
		if v != nil {
			n++
			if *v <= 0 {
				return nil, errors.New("the trailing distance must be positive")
			}
		}
	}
	if n != 1 {
		return nil, errors.New("give exactly one of distance, atr or pct")
	}
	b, p, err := s.position(ctx, userID, dealID)
	if err != nil {
		return nil, err
	}
	m, err := b.Market(ctx, p.Epic)
	if err != nil {
		return nil, err
	}
	if !m.TrailingAllowed {
		return nil, fmt.Errorf("Capital.com does not offer trailing stops on %s; a fixed stop (set_stop) or the breakeven rule work instead", p.Epic)
	}
	price := (p.Bid + p.Offer) / 2
	atr, atrErr := hourlyATR(ctx, b, p.Epic)
	var d float64
	switch {
	case distance != nil:
		d = *distance
	case pct != nil:
		d = price * *pct / 100
	default:
		if atrErr != nil {
			return nil, fmt.Errorf("can't measure ATR: %w", atrErr)
		}
		d = *atrMult * atr
	}
	decimals := m.Decimals
	if decimals <= 0 {
		decimals = 5
	}
	d = roundTo(d, decimals)
	if m.MinStopDistance > 0 && (m.StopDistanceUnit == "" || m.StopDistanceUnit == "POINTS") && d < m.MinStopDistance {
		return nil, fmt.Errorf("Capital.com's minimum stop distance on %s is %s", p.Epic, fmtNum(m.MinStopDistance))
	}
	sign := sign(p.Direction)
	exit := p.Bid
	if sign < 0 {
		exit = p.Offer
	}
	start := exit - sign*d
	pl := Payload{DealID: dealID, Epic: p.Epic, Trail: &d,
		Title: fmt.Sprintf("Trailing stop %s behind price on %s", fmtNum(d), describe(p))}
	line := fmt.Sprintf("Trailing stop %s behind the price (%.2f%% of price", fmtNum(d), d/price*100)
	if atrErr == nil {
		line += fmt.Sprintf(", %.1f hourly ATR", d/atr)
	}
	pl.Summary = []string{line + "), moved by Capital.com as the price goes your way, never back.",
		fmt.Sprintf("Starts at about %s; result there vs entry: about %s.", fmtNum(start),
			money(ctx, b, (start-p.Level)*sign*p.Size, p.Currency))}
	if p.StopLevel != nil && !p.Trailing {
		pl.Summary = append(pl.Summary, "Replaces the fixed stop at "+fmtNum(*p.StopLevel)+".")
	}
	if p.ProfitLevel != nil {
		pl.Summary = append(pl.Summary, "The take-profit at "+fmtNum(*p.ProfitLevel)+" is kept.")
	}
	if atrErr == nil && d < 0.5*atr {
		pl.Warnings = append(pl.Warnings, "That is under half of gas's normal hourly move: ordinary noise may stop you out.")
	}
	return s.request(ctx, userID, "set_trailing_stop", pl)
}

func sign(direction string) float64 {
	if direction == "SELL" {
		return -1
	}
	return 1
}

// BreakevenRule moves a position's stop to its entry once it is TriggerPct in profit.
type BreakevenRule struct {
	DealID     string    `json:"deal_id"`
	Epic       string    `json:"epic"`
	TriggerPct float64   `json:"trigger_pct"`
	Created    time.Time `json:"created"`
}

func (s *Service) stopRules(ctx context.Context, userID string) (map[string]BreakevenRule, error) {
	m := map[string]BreakevenRule{}
	_, err := s.store.Setting(ctx, userID, "breakeven_rules", &m)
	return m, err
}

// StopRules lists the user's breakeven rules.
func (s *Service) StopRules(ctx context.Context, userID string) ([]BreakevenRule, error) {
	m, err := s.stopRules(ctx, userID)
	var out []BreakevenRule
	for _, r := range m {
		out = append(out, r)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Created.Before(out[j].Created) })
	return out, err
}

// CancelBreakeven drops a rule (nothing changes at the broker).
func (s *Service) CancelBreakeven(ctx context.Context, userID, dealID string) error {
	m, err := s.stopRules(ctx, userID)
	if err != nil {
		return err
	}
	if _, ok := m[dealID]; !ok {
		return errors.New("no breakeven rule on that position")
	}
	delete(m, dealID)
	return s.store.PutSetting(ctx, userID, "breakeven_rules", m)
}

// RequestBreakeven creates the approval for a breakeven rule on one position.
func (s *Service) RequestBreakeven(ctx context.Context, userID, dealID string, triggerPct float64) (*Pending, error) {
	if triggerPct <= 0 || triggerPct > 50 {
		return nil, errors.New("trigger_pct must be between 0 and 50")
	}
	_, p, err := s.position(ctx, userID, dealID)
	if err != nil {
		return nil, err
	}
	sign := sign(p.Direction)
	trigger := p.Level * (1 + sign*triggerPct/100)
	pl := Payload{DealID: dealID, Epic: p.Epic, Pct: &triggerPct,
		Title: fmt.Sprintf("Breakeven at %+.2f%% on %s", triggerPct, describe(p)),
		Summary: []string{
			fmt.Sprintf("When the price reaches about %s (%.2f%% in your favour), TradingFloor moves the stop to your entry %s.",
				fmtNum(trigger), triggerPct, fmtNum(p.Level)),
			"Checked every minute; you get a message when it happens. One-time: it ends once applied or when the position closes.",
		}}
	if p.Trailing {
		pl.Warnings = append(pl.Warnings, "This position has a trailing stop; moving to breakeven would replace it with a fixed stop.")
	}
	if move(p) >= triggerPct {
		pl.Warnings = append(pl.Warnings, "The position is already past that level: the stop moves on the next check.")
	}
	return s.request(ctx, userID, "set_breakeven", pl)
}

// applyStopRules runs breakeven rules for one user (called by the monitor).
func (s *Service) applyStopRules(ctx context.Context, rep *MonitorReport, uid string, b brokers.Client, open map[string]*capital.Position) {
	rules, err := s.stopRules(ctx, uid)
	if err != nil || len(rules) == 0 {
		return
	}
	changed := false
	for id, r := range rules {
		p := open[id]
		if p == nil {
			delete(rules, id) // closed
			changed = true
			continue
		}
		if move(p) < r.TriggerPct {
			continue
		}
		sg := sign(p.Direction)
		if p.StopLevel != nil && !p.Trailing && (*p.StopLevel-p.Level)*sg >= 0 {
			delete(rules, id) // already at or past breakeven
			changed = true
			continue
		}
		entry := p.Level
		_, err := b.UpdateLevels(ctx, id, &entry, p.ProfitLevel)
		delete(rules, id)
		changed = true
		u := events.Update{Kind: "breakeven", DealID: id, Epic: p.Epic}
		if err != nil {
			rep.Errors++
			u.Title = "Breakeven stop failed on " + p.Epic
			u.Text = fmt.Sprintf("%s is %+.2f%% in profit but moving the stop to %s failed: %v. Set it by hand if you want it.",
				describe(p), move(p), fmtNum(entry), err)
		} else {
			u.Title = "Stop moved to breakeven on " + p.Epic
			u.Text = fmt.Sprintf("%s reached %+.2f%%: the stop is now at your entry %s, so this trade can't turn into a loss "+
				"(before slippage and funding).", describe(p), move(p), fmtNum(entry))
			_ = s.store.Audit(ctx, uid, "monitor", "breakeven.applied", map[string]any{"deal": id, "stop": entry})
		}
		s.publish(ctx, rep, uid, u)
	}
	if changed {
		_ = s.store.PutSetting(ctx, uid, "breakeven_rules", rules)
	}
}
