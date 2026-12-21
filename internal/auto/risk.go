package auto

import (
	"context"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/EfraHdz-git/tradingbud/internal/brokers"
	"github.com/EfraHdz-git/tradingbud/internal/capital"
	"github.com/EfraHdz-git/tradingbud/internal/tracing"
)

// Proposal is what the Risk Engine is asked to authorize.
type Proposal struct {
	Epic      string
	Direction string
	Entry     float64 // expected fill: offer for BUY, bid for SELL
	Stop      float64
	Target    float64
	Overrides []string // limits the user approved bypassing for this trade (margin, daily_loss)
}

// Verdict is the Risk Engine's answer.
type Verdict struct {
	Allowed      bool      `json:"allowed"`
	Size         float64   `json:"size"`
	RiskAcct     float64   `json:"risk_account_ccy"`
	RiskPct      float64   `json:"risk_pct_of_balance"`
	MarginAcct   float64   `json:"margin_account_ccy"`
	MarginPct    float64   `json:"margin_in_use_pct_after"`
	RewardRisk   float64   `json:"reward_risk"`
	Currency     string    `json:"account_currency"`
	Reasons      []string  `json:"reasons,omitempty"`    // why it was refused (hard limits)
	Exceptions   []string  `json:"exceptions,omitempty"` // overridable with the passkey: margin, daily_loss
	ExceptionMsg []string  `json:"exception_details,omitempty"`
	At           time.Time `json:"at"`
}

// ExceptionList is the limits only a passkey can waive (for the event log).
func (v *Verdict) ExceptionList() []string { return v.Exceptions }

func (v *Verdict) refuse(format string, a ...any) {
	v.Reasons = append(v.Reasons, fmt.Sprintf(format, a...))
}

// fxRate converts 1 unit of from into to with Capital.com FX markets (via USD if needed).
func fxRate(ctx context.Context, b brokers.Client, from, to string) (float64, error) {
	from, to = strings.ToUpper(from), strings.ToUpper(to)
	if from == "" || to == "" || from == to {
		return 1, nil
	}
	if q, err := b.Quote(ctx, from+to); err == nil && q.Bid > 0 {
		return (q.Bid + q.Offer) / 2, nil
	}
	if q, err := b.Quote(ctx, to+from); err == nil && q.Bid > 0 {
		return 2 / (q.Bid + q.Offer), nil
	}
	if from != "USD" && to != "USD" {
		a, e1 := fxRate(ctx, b, from, "USD")
		c, e2 := fxRate(ctx, b, "USD", to)
		if e1 == nil && e2 == nil {
			return a * c, nil
		}
	}
	return 0, fmt.Errorf("no exchange rate for %s/%s", from, to)
}

// positionRisk is a position's loss at its stop in account currency; a
// position without a stop counts as one full per-trade risk budget.
func positionRisk(ctx context.Context, b brokers.Client, p capital.Position, acctCcy string, fallback float64) float64 {
	rate, err := fxRate(ctx, b, p.Currency, acctCcy)
	if err != nil {
		return fallback
	}
	switch {
	case p.Trailing && p.TrailDist != nil:
		return *p.TrailDist * p.Size * rate
	case p.StopLevel != nil:
		sign := 1.0
		if p.Direction == "SELL" {
			sign = -1
		}
		// Loss from entry to stop; a stop already past entry (locked profit) risks nothing.
		return math.Max(0, (p.Level-*p.StopLevel)*sign*p.Size*rate)
	}
	return fallback
}

// Evaluate sizes a proposal and checks it against the policy. It never
// tightens the stop: it shrinks the size, and refuses when even the
// broker's minimum size would risk too much.
func Evaluate(ctx context.Context, b brokers.Client, pol Policy, pr Proposal, todayPnL float64, tradesToday int,
	now time.Time) (v *Verdict, err error) {
	ctx, span := tracing.Start(ctx, "risk.evaluate", tracing.S("epic", pr.Epic), tracing.S("direction", pr.Direction))
	defer func() {
		if v != nil {
			span.SetAttributes(tracing.B("allowed", v.Allowed), tracing.F("size", v.Size), tracing.F("risk_pct", v.RiskPct))
		}
		tracing.End(span, err)
	}()
	return evaluate(ctx, b, pol, pr, todayPnL, tradesToday, now)
}

func evaluate(ctx context.Context, b brokers.Client, pol Policy, pr Proposal, todayPnL float64, tradesToday int,
	now time.Time) (*Verdict, error) {
	v := &Verdict{At: now.UTC()}
	m, err := b.Market(ctx, pr.Epic)
	if err != nil {
		return nil, err
	}
	accts, err := b.Accounts(ctx)
	if err != nil {
		return nil, err
	}
	var acct capital.Account
	for _, a := range accts {
		if a.Preferred || acct.ID == "" {
			acct = a
		}
	}
	v.Currency = acct.Currency
	if acct.Balance <= 0 {
		v.refuse("account balance unavailable")
		return v, nil
	}
	if m.MarketStatus != "TRADEABLE" {
		v.refuse("%s is %s", pr.Epic, strings.ToLower(m.MarketStatus))
	}
	sign := 1.0
	if pr.Direction == "SELL" {
		sign = -1
	}
	stopDist, targetDist := (pr.Entry-pr.Stop)*sign, (pr.Target-pr.Entry)*sign
	if stopDist <= 0 || targetDist <= 0 {
		v.refuse("the stop and target must be on opposite sides of the entry")
		return v, nil
	}
	v.RewardRisk = round(targetDist/stopDist, 2)
	if pol.MinRewardRisk > 0 && v.RewardRisk < pol.MinRewardRisk {
		v.refuse("reward/risk %.2f is below the minimum %.2f", v.RewardRisk, pol.MinRewardRisk)
	}
	if m.MinStopDistance > 0 && (m.StopDistanceUnit == "" || m.StopDistanceUnit == "POINTS") && stopDist < m.MinStopDistance {
		v.refuse("stop distance %s is under Capital.com's minimum %s", num(stopDist), num(m.MinStopDistance))
	}
	if spread := m.Offer - m.Bid; pol.MaxSpreadOfStopPct > 0 && spread > stopDist*pol.MaxSpreadOfStopPct/100 {
		v.refuse("spread %s is over %.0f%% of the stop distance %s", num(spread), pol.MaxSpreadOfStopPct, num(stopDist))
	}
	rate, err := fxRate(ctx, b, m.Currency, acct.Currency)
	if err != nil {
		v.refuse("can't convert %s to %s: %v", m.Currency, acct.Currency, err)
		return v, nil
	}

	// Size from risk, capped by the user's size for this market, on the broker's increment.
	budget := acct.Balance * pol.MaxRiskPerTradePct / 100
	unitRisk := stopDist * rate
	size := budget / unitRisk
	if us := pol.InstrumentSizes[pr.Epic]; us > 0 && us < size {
		size = us
	}
	inc := m.MinSizeIncrement
	if inc <= 0 {
		inc = m.MinDealSize
	}
	if inc > 0 {
		size = math.Floor(size/inc+1e-9) * inc
	}
	if m.MaxDealSize > 0 && size > m.MaxDealSize {
		size = m.MaxDealSize
	}
	if m.MinDealSize > 0 && size < m.MinDealSize {
		minRisk := m.MinDealSize * unitRisk
		v.refuse("even the minimum size %s would risk %.2f %s (%.1f%% of balance; the limit is %.1f%%)", num(m.MinDealSize),
			minRisk, acct.Currency, 100*minRisk/acct.Balance, pol.MaxRiskPerTradePct)
		return v, nil
	}
	if size <= 0 {
		v.refuse("position size rounds to zero")
		return v, nil
	}
	v.Size = round(size, 6)
	v.RiskAcct = round(size*unitRisk, 2)
	v.RiskPct = round(100*v.RiskAcct/acct.Balance, 2)

	// Exposure across open positions.
	ps, err := b.Positions(ctx)
	if err != nil {
		return nil, err
	}
	if pol.MaxOpenPositions > 0 && len(ps) >= pol.MaxOpenPositions {
		v.refuse("%d positions already open (limit %d)", len(ps), pol.MaxOpenPositions)
	}
	if pol.MaxTradesPerDay > 0 && tradesToday >= pol.MaxTradesPerDay {
		v.refuse("%d trades opened today (limit %d)", tradesToday, pol.MaxTradesPerDay)
	}
	fallback := budget
	var openRisk, groupRisk, upl float64
	g := groups[pr.Epic]
	for _, p := range ps {
		r := positionRisk(ctx, b, p, acct.Currency, fallback)
		openRisk += r
		upl += p.UPL
		if g != "" && groups[p.Epic] == g && exposureSign(p.Epic, p.Direction) == exposureSign(pr.Epic, pr.Direction) {
			groupRisk += r
		}
	}
	if agg := openRisk + v.RiskAcct; pol.MaxAggregateRiskPct > 0 && agg > acct.Balance*pol.MaxAggregateRiskPct/100 {
		v.refuse("open risk would be %.2f %s (%.1f%% of balance; the limit is %.1f%%)", agg, acct.Currency,
			100*agg/acct.Balance, pol.MaxAggregateRiskPct)
	}
	if g != "" && pol.MaxCorrelatedRiskPct > 0 {
		if cr := groupRisk + v.RiskAcct; cr > acct.Balance*pol.MaxCorrelatedRiskPct/100 {
			v.refuse("same-direction risk in %s would be %.1f%% of balance (limit %.1f%%)", g, 100*cr/acct.Balance,
				pol.MaxCorrelatedRiskPct)
		}
	}

	// Margin, with the account's real leverage. Overridable with the passkey.
	prefs, _ := b.Preferences(ctx)
	if mp := capital.MarginPct(m, prefs); mp > 0 {
		v.MarginAcct = round(size*pr.Entry*mp/100*rate, 2)
		equity := acct.Balance + acct.ProfitLoss
		used := math.Max(0, equity-acct.Available)
		if equity > 0 {
			v.MarginPct = round(100*(used+v.MarginAcct)/equity, 1)
		}
		if pol.MaxMarginPct > 0 && v.MarginPct > pol.MaxMarginPct && !has(pr.Overrides, "margin") {
			v.Exceptions = append(v.Exceptions, "margin")
			v.ExceptionMsg = append(v.ExceptionMsg, fmt.Sprintf("margin in use would be %.1f%% of equity (limit %.0f%%)",
				v.MarginPct, pol.MaxMarginPct))
		}
		if v.MarginAcct > acct.Available {
			v.refuse("not enough available funds for the margin (%.2f needed, %.2f available)", v.MarginAcct, acct.Available)
		}
	}

	// Daily loss, realized plus unrealized. Overridable with the passkey.
	if lossToday := -(todayPnL + upl); pol.MaxDailyLossPct > 0 && lossToday >= acct.Balance*pol.MaxDailyLossPct/100 &&
		!has(pr.Overrides, "daily_loss") {
		v.Exceptions = append(v.Exceptions, "daily_loss")
		v.ExceptionMsg = append(v.ExceptionMsg, fmt.Sprintf("today's loss is %.2f %s including open positions (limit %.1f%% = %.2f)",
			lossToday, acct.Currency, pol.MaxDailyLossPct, acct.Balance*pol.MaxDailyLossPct/100))
	}
	v.Allowed = len(v.Reasons) == 0 && len(v.Exceptions) == 0
	return v, nil
}

func has(xs []string, x string) bool {
	for _, y := range xs {
		if y == x {
			return true
		}
	}
	return false
}

func round(x float64, n int) float64 {
	p := math.Pow(10, float64(n))
	return math.Round(x*p) / p
}

func num(x float64) string {
	s := fmt.Sprintf("%.5f", x)
	s = strings.TrimRight(strings.TrimRight(s, "0"), ".")
	return s
}
