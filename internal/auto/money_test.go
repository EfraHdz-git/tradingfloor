package auto

import (
	"encoding/json"
	"testing"

	"github.com/EfraHdz-git/tradingbud/internal/capital"
	"github.com/EfraHdz-git/tradingbud/internal/store"
)

func TestPaperRiskMatchesTheRiskEngine(t *testing.T) {
	// The Risk Engine's own example: GOLD, 10-point stop, 18 MXN per USD,
	// 6000 MXN balance -> the owner's size of 1 applies and risks 180 MXN.
	rb := &riskBasis{balance: 6000, rate: 18, ccy: "MXN", m: &capital.MarketRules{MinDealSize: 0.01, MinSizeIncrement: 0.01}}
	pol := DefaultPolicy()
	if got := rb.risk(pol, "GOLD", 2650, 2640); got != 180 {
		t.Fatalf("risk %v, want 180", got)
	}
	// Without an owner's size, the 10% risk budget sets it: 3.33 units (the broker's increment), 599.40 MXN.
	delete(pol.InstrumentSizes, "GOLD")
	if got := rb.risk(pol, "GOLD", 2650, 2640); got != 599.4 {
		t.Fatalf("budget risk %v, want 599.4", got)
	}
	p := &store.Proposal{PaperStatus: "closed", R: ptr(-0.5)}
	setRisk(p, 180, "MXN")
	var d map[string]any
	_ = json.Unmarshal(p.Detail, &d)
	if m, ok := Money(p); !ok || m != -90 || d["account_currency"] != "MXN" {
		t.Fatalf("money %v %v %v", m, ok, d)
	}
}

func ptr(v float64) *float64 { return &v }
