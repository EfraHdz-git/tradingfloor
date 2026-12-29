package auto

import (
	"context"
	"encoding/json"
	"math"

	"github.com/EfraHdz-git/tradingbud/internal/brokers"
	"github.com/EfraHdz-git/tradingbud/internal/capital"
	"github.com/EfraHdz-git/tradingbud/internal/store"
)

// Money for paper trades: what an idea would have made or lost had it been
// real. Each paper trade records, when it opens, what it would have risked in
// the account currency at the Risk Engine's size; its money is then R times
// that risk (R already includes spread and overnight funding).

// riskBasis holds what sizing needs for one market at one moment.
type riskBasis struct {
	balance, rate float64 // account balance; instrument-to-account currency rate
	ccy           string
	m             *capital.MarketRules
}

func newRiskBasis(ctx context.Context, b brokers.Client, m *capital.MarketRules) (*riskBasis, error) {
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
	rate, err := fxRate(ctx, b, m.Currency, acct.Currency)
	if err != nil {
		return nil, err
	}
	return &riskBasis{balance: acct.Balance, rate: rate, ccy: acct.Currency, m: m}, nil
}

// risk is the Risk Engine's sizing without its exposure checks: the risk
// budget, capped by the owner's size for the market, on the broker's
// increment, times the loss at the stop.
func (rb *riskBasis) risk(pol Policy, epic string, entry, stop float64) float64 {
	unit := math.Abs(entry-stop) * rb.rate
	if unit <= 0 || rb.balance <= 0 {
		return 0
	}
	size := rb.balance * pol.MaxRiskPerTradePct / 100 / unit
	if us := pol.InstrumentSizes[epic]; us > 0 && (us < size || pol.MaxRiskPerTradePct <= 0) {
		size = us // with no risk-per-trade limit, the owner's size as it is
	}
	inc := rb.m.MinSizeIncrement
	if inc <= 0 {
		inc = rb.m.MinDealSize
	}
	if inc > 0 {
		size = math.Floor(size/inc+1e-9) * inc
	}
	if rb.m.MaxDealSize > 0 && size > rb.m.MaxDealSize {
		size = rb.m.MaxDealSize
	}
	if rb.m.MinDealSize > 0 && size < rb.m.MinDealSize {
		size = rb.m.MinDealSize // the smallest trade possible (the Risk Engine would refuse it live)
	}
	return round(size*unit, 2)
}

// setRisk records a paper trade's would-be risk in its detail.
func setRisk(p *store.Proposal, risk float64, ccy string) {
	d := map[string]any{}
	_ = json.Unmarshal(p.Detail, &d)
	d["risk_account"], d["account_currency"] = risk, ccy
	p.Detail, _ = json.Marshal(d)
}

// Money is a settled paper trade's would-be profit or loss in the account
// currency (false if it isn't settled or its risk wasn't recorded).
func Money(p *store.Proposal) (float64, bool) {
	if p.R == nil || p.PaperStatus != "closed" {
		return 0, false
	}
	var d struct {
		Risk float64 `json:"risk_account"`
	}
	if json.Unmarshal(p.Detail, &d) != nil || d.Risk <= 0 {
		return 0, false
	}
	return round(*p.R*d.Risk, 2), true
}
