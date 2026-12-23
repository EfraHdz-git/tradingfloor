package auto

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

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

func TestPaperRespectsAWaitVerdict(t *testing.T) {
	// The natural gas case: price inside the range, but the confirmation said
	// WAIT (re-check in 15 min). The paper trade must not open at once.
	now := time.Date(2026, 12, 23, 15, 31, 0, 0, time.UTC)
	p := &store.Proposal{Action: "SELL", EntryMin: 3.195, EntryMax: 3.205, Stop: 3.222, Target: 3.14, MaxHoldMin: 240,
		Detail: []byte(`{"wait_minutes":15}`)}
	openPaper(p, &capital.Quote{Bid: 3.2005, Offer: 3.2055}, nil, now)
	if p.PaperStatus != "waiting" {
		t.Fatalf("paper opened despite WAIT: %s", p.PaperStatus)
	}
	var d struct {
		NB int64 `json:"not_before"`
	}
	_ = json.Unmarshal(p.Detail, &d)
	if d.NB != now.Add(15*time.Minute).Unix() {
		t.Fatalf("not_before %v", d.NB)
	}
	// Once held back, a later entry in range opens normally.
	if openPaper(p, &capital.Quote{Bid: 3.2, Offer: 3.205}, nil, now.Add(16*time.Minute)); p.PaperStatus != "open" {
		t.Fatalf("after the wait: %s", p.PaperStatus)
	}
	// Computed reward/risk for the confirmer: 0.0905 / 0.0395 = 2.29 from 3.2005.
	if got := levelsLine(idea{Action: "SELL", EntryMin: 3.2005, EntryMax: 3.2005, Stop: 3.24, Target: 3.11}, 3.2005, 3.2055); !strings.Contains(got, "reward/risk 2.29") {
		t.Fatalf("levels: %s", got)
	}
}
