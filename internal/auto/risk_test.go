package auto

import (
	"context"
	"fmt"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/EfraHdz-git/tradingbud/internal/brokers"
	"github.com/EfraHdz-git/tradingbud/internal/capital"
)

// riskBroker is a fake account in MXN with USD-priced markets.
type riskBroker struct {
	brokers.Client // unused methods panic
	markets        map[string]*capital.MarketRules
	quotes         map[string]*capital.Quote
	acct           capital.Account
	positions      []capital.Position
	prefs          *capital.Preferences
}

func (b *riskBroker) Market(ctx context.Context, epic string) (*capital.MarketRules, error) {
	m, ok := b.markets[epic]
	if !ok {
		return nil, fmt.Errorf("no market %s", epic)
	}
	c := *m
	return &c, nil
}
func (b *riskBroker) Quote(ctx context.Context, epic string) (*capital.Quote, error) {
	if q, ok := b.quotes[epic]; ok {
		return q, nil
	}
	return nil, fmt.Errorf("no quote %s", epic)
}
func (b *riskBroker) Accounts(ctx context.Context) ([]capital.Account, error) {
	return []capital.Account{b.acct}, nil
}
func (b *riskBroker) Positions(ctx context.Context) ([]capital.Position, error) {
	return b.positions, nil
}
func (b *riskBroker) Preferences(ctx context.Context) (*capital.Preferences, error) {
	return b.prefs, nil
}

func newRiskBroker() *riskBroker {
	gold := &capital.MarketRules{Epic: "GOLD", Currency: "USD", Type: "COMMODITIES", MarginFactor: 10,
		MinDealSize: 0.01, MinSizeIncrement: 0.01, MaxDealSize: 1000, Bid: 2649.7, Offer: 2650, MarketStatus: "TRADEABLE"}
	us100 := &capital.MarketRules{Epic: "US100", Currency: "USD", Type: "INDICES", MarginFactor: 5,
		MinDealSize: 0.01, MinSizeIncrement: 0.01, MaxDealSize: 1000, Bid: 21000, Offer: 21001, MarketStatus: "TRADEABLE"}
	us500 := &capital.MarketRules{Epic: "US500", Currency: "USD", Type: "INDICES", MarginFactor: 5,
		MinDealSize: 0.1, MinSizeIncrement: 0.1, MaxDealSize: 1000, Bid: 6000, Offer: 6000.5, MarketStatus: "TRADEABLE"}
	return &riskBroker{
		markets: map[string]*capital.MarketRules{"GOLD": gold, "US100": us100, "US500": us500},
		quotes:  map[string]*capital.Quote{"USDMXN": {Bid: 17.99, Offer: 18.01}},
		acct:    capital.Account{ID: "a", Currency: "MXN", Preferred: true, Balance: 1600, Available: 1600},
		prefs:   &capital.Preferences{HedgingMode: true, Leverages: map[string]int{"COMMODITIES": 20, "INDICES": 100}},
	}
}

var now = time.Date(2026, 12, 21, 15, 0, 0, 0, time.UTC)

func eval(t *testing.T, b *riskBroker, pol Policy, p Proposal, pnl float64) *Verdict {
	t.Helper()
	v, err := Evaluate(context.Background(), b, pol, p, pnl, 0, now)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func TestEvaluateSizesDownInsteadOfTighteningStop(t *testing.T) {
	b := newRiskBroker()
	p := Proposal{Epic: "GOLD", Direction: "BUY", Entry: 2650, Stop: 2640, Target: 2670}
	v := eval(t, b, testPolicy(), p, 0)
	if !v.Allowed {
		t.Fatalf("refused: %v %v", v.Reasons, v.ExceptionMsg)
	}
	// 2% of 1600 = 32 MXN; 10 points x 18 MXN = 180 MXN per unit -> 0.177 -> 0.17.
	if v.Size != 0.17 {
		t.Fatalf("size %v want 0.17", v.Size)
	}
	if v.RiskPct > 2 || v.RiskPct < 1.8 {
		t.Fatalf("risk %v%%", v.RiskPct)
	}
	// Margin uses the account's 20:1 commodities leverage (5%), not the 10% default.
	want := round(0.17*2650*0.05*18, 2)
	if math.Abs(v.MarginAcct-want) > 0.01 {
		t.Fatalf("margin %v want %v", v.MarginAcct, want)
	}
}

func TestEvaluateInstrumentSizeCap(t *testing.T) {
	b := newRiskBroker()
	pol := testPolicy()
	pol.InstrumentSizes = map[string]float64{"GOLD": 0.05}
	v := eval(t, b, pol, Proposal{Epic: "GOLD", Direction: "BUY", Entry: 2650, Stop: 2640, Target: 2670}, 0)
	if !v.Allowed || v.Size != 0.05 {
		t.Fatalf("want 0.05 allowed, got %v %v", v.Size, v.Reasons)
	}
}

func TestEvaluateRefusesWhenMinimumSizeRisksTooMuch(t *testing.T) {
	b := newRiskBroker()
	// 300-point stop: the 0.01 minimum risks 54 MXN = 3.4% > 2%.
	v := eval(t, b, testPolicy(), Proposal{Epic: "GOLD", Direction: "SELL", Entry: 2649.7, Stop: 2949.7, Target: 2000}, 0)
	if v.Allowed || len(v.Reasons) == 0 || !strings.Contains(v.Reasons[0], "minimum size") {
		t.Fatalf("want refusal on minimum size, got %+v", v)
	}
}

func TestEvaluateGeometry(t *testing.T) {
	b := newRiskBroker()
	v := eval(t, b, testPolicy(), Proposal{Epic: "GOLD", Direction: "BUY", Entry: 2650, Stop: 2660, Target: 2670}, 0)
	if v.Allowed {
		t.Fatal("stop above a long entry must be refused")
	}
	v = eval(t, b, testPolicy(), Proposal{Epic: "GOLD", Direction: "BUY", Entry: 2650, Stop: 2640, Target: 2655}, 0)
	if v.Allowed || !strings.Contains(strings.Join(v.Reasons, ";"), "reward/risk") {
		t.Fatalf("reward/risk 0.5 must be refused: %v", v.Reasons)
	}
	// Spread 0.3 vs stop 1.0 = 30% > 25%.
	v = eval(t, b, testPolicy(), Proposal{Epic: "GOLD", Direction: "BUY", Entry: 2650, Stop: 2649, Target: 2652}, 0)
	if v.Allowed || !strings.Contains(strings.Join(v.Reasons, ";"), "spread") {
		t.Fatalf("wide spread must be refused: %v", v.Reasons)
	}
}

func TestEvaluateMarginIsOverridable(t *testing.T) {
	b := newRiskBroker()
	b.acct.Available = 900 // 700 MXN already used as margin
	p := Proposal{Epic: "GOLD", Direction: "BUY", Entry: 2650, Stop: 2640, Target: 2670}
	v := eval(t, b, testPolicy(), p, 0)
	if v.Allowed || len(v.Exceptions) != 1 || v.Exceptions[0] != "margin" || len(v.Reasons) != 0 {
		t.Fatalf("want a margin exception only, got %+v", v)
	}
	p.Overrides = []string{"margin"}
	if v = eval(t, b, testPolicy(), p, 0); !v.Allowed {
		t.Fatalf("approved override must pass: %+v", v)
	}
	b.acct.Available = 100 // not even enough funds: a hard refusal
	if v = eval(t, b, testPolicy(), p, 0); v.Allowed {
		t.Fatal("margin above available funds must be refused even with the override")
	}
}

func TestEvaluateDailyLossCountsOpenLosses(t *testing.T) {
	b := newRiskBroker()
	stop := 20990.0
	b.positions = []capital.Position{{Epic: "US100", Direction: "BUY", Size: 0.01, Level: 21000, StopLevel: &stop,
		Currency: "USD", UPL: -50}}
	p := Proposal{Epic: "GOLD", Direction: "BUY", Entry: 2650, Stop: 2640, Target: 2670}
	// Realized -40 plus open -50 = 90 >= 5% of 1600 (80).
	v := eval(t, b, testPolicy(), p, -40)
	if v.Allowed || len(v.Exceptions) != 1 || v.Exceptions[0] != "daily_loss" {
		t.Fatalf("want a daily_loss exception, got %+v", v)
	}
	p.Overrides = []string{"daily_loss"}
	if v = eval(t, b, testPolicy(), p, -40); !v.Allowed {
		t.Fatalf("approved override must pass: %+v", v)
	}
}

func TestEvaluateCorrelatedAndAggregateRisk(t *testing.T) {
	b := newRiskBroker()
	// Open US100 long risking 10 points x 0.2 x 18 = 36 MXN (2.25%).
	stop := 20990.0
	b.positions = []capital.Position{{Epic: "US100", Direction: "BUY", Size: 0.2, Level: 21000, StopLevel: &stop, Currency: "USD"}}
	// A US500 long risking ~1.1% would put same-direction US index risk above 3%.
	long := Proposal{Epic: "US500", Direction: "BUY", Entry: 6000.5, Stop: 5990.5, Target: 6030}
	v := eval(t, b, testPolicy(), long, 0)
	if v.Allowed || !strings.Contains(strings.Join(v.Reasons, ";"), "us_indices") {
		t.Fatalf("correlated long must be refused: %+v", v)
	}
	// The opposite direction is a hedge, not added correlated risk.
	short := Proposal{Epic: "US500", Direction: "SELL", Entry: 6000, Stop: 6010, Target: 5970}
	if v = eval(t, b, testPolicy(), short, 0); !v.Allowed {
		t.Fatalf("opposite direction must pass: %+v", v)
	}
	// Aggregate: a position with no stop counts as a full 2% budget. (The
	// daily loss room is off here: it would shrink the trade first.)
	b.positions = append(b.positions, capital.Position{Epic: "GOLD", Direction: "SELL", Size: 0.01, Level: 2650, Currency: "USD"})
	noDay := testPolicy()
	noDay.MaxDailyLossPct = 0
	v = eval(t, b, noDay, Proposal{Epic: "GOLD", Direction: "BUY", Entry: 2650, Stop: 2640, Target: 2670}, 0)
	if v.Allowed || !strings.Contains(strings.Join(v.Reasons, ";"), "open risk") {
		t.Fatalf("aggregate above 5%% must be refused: %+v", v)
	}
}

func TestTradingHours(t *testing.T) {
	cases := map[string]bool{
		"2026-12-19T12:00:00Z": false, // Saturday
		"2026-12-20T22:59:00Z": false, // Sunday before open
		"2026-12-20T23:00:00Z": true,
		"2026-12-21T22:30:00Z": false, // maintenance hour
		"2026-12-25T18:59:00Z": true,  // Friday before 19:00
		"2026-12-25T19:00:00Z": false,
	}
	for s, want := range cases {
		tm, _ := time.Parse(time.RFC3339, s)
		if got := TradingHours(tm); got != want {
			t.Errorf("%s: got %v want %v", s, got, want)
		}
	}
}

func TestEntryWindow(t *testing.T) {
	pol := testPolicy() // 22:00-11:00 Mexico City (UTC-6)
	cases := map[string]bool{
		"2026-12-21T03:59:00Z": false, // Sun 21:59 MX
		"2026-12-21T04:00:00Z": true,  // Sun 22:00 MX
		"2026-12-21T14:30:00Z": true,  // Mon 08:30 MX, New York open
		"2026-12-21T17:00:00Z": false, // Mon 11:00 MX
		"2026-12-25T16:59:00Z": true,  // Fri 10:59 MX
		"2026-12-26T05:00:00Z": false, // Fri 23:00 MX: broker closed (Saturday UTC)
	}
	for s, want := range cases {
		tm, _ := time.Parse(time.RFC3339, s)
		if got := pol.InEntryWindow(tm); got != want {
			t.Errorf("%s: got %v want %v", s, got, want)
		}
	}
}

// testPolicy is the original 2% policy without size ceilings, which the risk
// tests' numbers are written for.
func testPolicy() Policy {
	p := DefaultPolicy()
	p.MaxRiskPerTradePct, p.MaxAggregateRiskPct, p.MaxCorrelatedRiskPct = 2, 5, 3
	p.InstrumentSizes = map[string]float64{}
	return p
}

func TestOwnerSizesApplyAtTenPercent(t *testing.T) {
	b := newRiskBroker()
	b.acct.Balance, b.acct.Available = 6000, 6000
	// Gold 10-point stop: 1 unit risks 180 MXN = 3% of 6000, under 10%: the owner's size (1) applies in full
	// (its margin, 2650 x 5% x 18 = 2385 MXN, is 40% of equity, under the 50% limit).
	v := eval(t, b, DefaultPolicy(), Proposal{Epic: "GOLD", Direction: "BUY", Entry: 2650, Stop: 2640, Target: 2670}, 0)
	if !v.Allowed || v.Size != 1 {
		t.Fatalf("want the owner's size 1, got %v %v %v", v.Size, v.Reasons, v.ExceptionMsg)
	}
}

func TestFridayCloseAndWeekendReview(t *testing.T) {
	for in, want := range map[string]string{
		"2026-12-21T15:00:00Z": "2026-12-25T19:00:00Z", // Monday
		"2026-12-25T10:00:00Z": "2026-12-25T19:00:00Z", // Friday morning
		"2026-12-27T23:30:00Z": "2027-01-01T19:00:00Z", // Sunday open
	} {
		tm, _ := time.Parse(time.RFC3339, in)
		if got := FridayClose(tm).Format(time.RFC3339); got != want {
			t.Errorf("%s: got %s want %s", in, got, want)
		}
	}
	for in, want := range map[string]bool{
		"2026-12-25T17:59:00Z": false, "2026-12-25T18:00:00Z": true, "2026-12-25T18:59:00Z": true,
		"2026-12-25T19:00:00Z": false, "2026-12-24T18:30:00Z": false,
	} {
		tm, _ := time.Parse(time.RFC3339, in)
		if got := inWeekendReview(tm); got != want {
			t.Errorf("weekend review %s: got %v want %v", in, got, want)
		}
	}
}

func TestDailyRoomSizesTheTradeBeforeTheLimitIsHit(t *testing.T) {
	// The owner's example: 5% of 6451 = 322.55; realized -100 and 80 at risk
	// in open positions leave 142.55 for the next trade.
	b := newRiskBroker()
	b.acct.Balance, b.acct.Available = 6451, 6451
	stop := 21000 - 80/18.0/0.5 // 0.5 x US100 x (21000-stop) x 18 MXN = 80 MXN at its stop
	b.positions = []capital.Position{{Epic: "US100", Direction: "BUY", Size: 0.5, Level: 21000, StopLevel: &stop, Currency: "USD"}}
	pol := testPolicy()
	pol.MaxRiskPerTradePct, pol.MaxAggregateRiskPct = 10, 50
	p := Proposal{Epic: "GOLD", Direction: "BUY", Entry: 2650, Stop: 2640, Target: 2670, DayStartEquity: 6451}
	v := eval(t, b, pol, p, -100)
	if !v.Allowed || !v.SizedForDay {
		t.Fatalf("want a trade sized to the day's room: %+v", v)
	}
	if v.DailyRoom < 142.4 || v.DailyRoom > 142.7 {
		t.Fatalf("daily room %v, want 142.55", v.DailyRoom)
	}
	// Its loss at the stop with spread and the slippage allowance fits the room
	// (the stop is unchanged; only the size shrank).
	worst := v.Size * (10 + 0.3 + 0.05*10) * 18
	if worst > v.DailyRoom+0.01 || v.RiskAcct > v.DailyRoom {
		t.Fatalf("size %v risks %v (worst %v) over room %v", v.Size, v.RiskAcct, worst, v.DailyRoom)
	}
	// With no room left even the minimum size can't fit: passkey.
	if v := eval(t, b, pol, p, -250); v.Allowed || !has(v.Exceptions, "daily_loss") {
		t.Fatalf("want the daily_loss exception, got %+v", v)
	}
}

func (f *riskBroker) Activity(context.Context, time.Time, time.Time) ([]capital.Activity, error) {
	return nil, nil
}
