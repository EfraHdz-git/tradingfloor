package mcpserver

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"math"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/EfraHdz-git/tradingbud/internal/brokers"
	"github.com/EfraHdz-git/tradingbud/internal/capital"
)

type fakeBroker struct{ failQuote bool }

func (f *fakeBroker) Quote(_ context.Context, epic string) (*capital.Quote, error) {
	if f.failQuote {
		return nil, errors.New("market closed")
	}
	return &capital.Quote{Epic: epic, Bid: 3.15, Offer: 3.155}, nil
}
func (f *fakeBroker) Candles(_ context.Context, epic, res string, max int) ([]capital.Candle, error) {
	out := make([]capital.Candle, max)
	for i := range out {
		out[i] = capital.Candle{Time: time.Unix(int64(i)*3600, 0).UTC(), Close: 3 + float64(i)/100}
	}
	return out, nil
}
func (f *fakeBroker) Accounts(context.Context) ([]capital.Account, error) {
	return []capital.Account{{ID: "a1", Currency: "MXN", Balance: 370.55}}, nil
}
func (f *fakeBroker) Positions(context.Context) ([]capital.Position, error) {
	return []capital.Position{{DealID: "d1", Epic: "NATURALGAS", Direction: "SELL", Size: 150}}, nil
}

func (f *fakeBroker) CandlesRange(_ context.Context, epic, res string, from, to time.Time) ([]capital.Candle, error) {
	var out []capital.Candle
	for t, i := from.Truncate(time.Hour), 0; t.Before(to); t, i = t.Add(time.Hour), i+1 {
		c := 3 + float64(i)/2000 + 0.05*math.Sin(float64(i)/30)
		out = append(out, capital.Candle{Time: t, Open: c, High: c + 0.02, Low: c - 0.02, Close: c})
	}
	return out, nil
}
func (f *fakeBroker) Transactions(context.Context, time.Time, time.Time) ([]capital.Transaction, error) {
	return []capital.Transaction{
		{Date: "2026-12-10T10:00:00", Type: "TRADE", Instrument: "Natural Gas", Amount: 120},
		{Date: "2026-12-11T10:00:00", Type: "TRADE", Instrument: "Natural Gas", Amount: -50},
		{Date: "2026-12-12T10:00:00", Type: "TRADE", Instrument: "Gold", Amount: -30},
		{Date: "2026-12-12T22:00:00", Type: "SWAP", Amount: -4.5},
		{Date: "2026-12-01T09:00:00", Type: "DEPOSIT", Amount: 1000},
	}, nil
}

func (f *fakeBroker) Market(_ context.Context, epic string) (*capital.MarketRules, error) {
	return &capital.MarketRules{Epic: epic, Name: "Crude oil", Currency: "USD", MarginFactor: 10, MinDealSize: 1,
		MaxDealSize: 1000, MinSizeIncrement: 1, Bid: 80.9, Offer: 80.91, MarketStatus: "TRADEABLE", TrailingAllowed: true}, nil
}
func (f *fakeBroker) Open(context.Context, capital.OrderRequest) (*capital.Confirmation, error) {
	return nil, nil
}
func (f *fakeBroker) Close(context.Context, string) (*capital.Confirmation, error) { return nil, nil }
func (f *fakeBroker) UpdateLevels(context.Context, string, *float64, *float64) (*capital.Confirmation, error) {
	return nil, nil
}

// oneBroker gives every caller the same broker (or a not-connected error).
type oneBroker struct{ b brokers.Client }

func (o oneBroker) For(context.Context, string) (brokers.Client, error) {
	if o.b == nil {
		return nil, &brokers.NotConnectedError{URL: "https://tradingbud.example.com/connect"}
	}
	return o.b, nil
}

func session(t *testing.T, b brokers.Client) *mcp.ClientSession {
	t.Helper()
	s := New(nil, oneBroker{b}, nil, slog.New(slog.NewTextHandler(io.Discard, nil)))
	ts := httptest.NewServer(s.Handler())
	t.Cleanup(ts.Close)
	c := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "0"}, nil)
	cs, err := c.Connect(context.Background(), &mcp.StreamableClientTransport{Endpoint: ts.URL}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cs.Close() })
	return cs
}

func call(t *testing.T, cs *mcp.ClientSession, name string, args map[string]any) *mcp.CallToolResult {
	t.Helper()
	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	return res
}

func TestToolsListedAndReadOnly(t *testing.T) {
	cs := session(t, &fakeBroker{})
	tools, err := cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for _, tl := range tools.Tools {
		got[tl.Name] = true
		if tl.Annotations == nil || !tl.Annotations.ReadOnlyHint {
			t.Errorf("%s should be read-only", tl.Name)
		}
	}
	for _, want := range []string{"get_quote", "get_candles", "get_account", "list_positions",
		"get_indicators", "scan_setups", "get_performance", "get_trade_history"} {
		if !got[want] {
			t.Errorf("missing tool %s", want)
		}
	}
}

func TestCandlesAliasAndDefaults(t *testing.T) {
	cs := session(t, &fakeBroker{})
	res := call(t, cs, "get_candles", map[string]any{"epic": "gas", "count": 5})
	if res.IsError {
		t.Fatalf("error result: %+v", res.Content)
	}
	b, _ := json.Marshal(res.StructuredContent)
	var out candlesOut
	json.Unmarshal(b, &out)
	if out.Epic != "NATURALGAS" || out.Resolution != "HOUR" || out.Count != 5 {
		t.Fatalf("got %+v", out)
	}
}

func TestBrokerErrorIsReadableToolError(t *testing.T) {
	cs := session(t, &fakeBroker{failQuote: true})
	res := call(t, cs, "get_quote", map[string]any{"epic": "GOLD"})
	if !res.IsError {
		t.Fatal("expected IsError")
	}
	text := res.Content[0].(*mcp.TextContent).Text
	if !strings.Contains(text, "market closed") {
		t.Fatalf("message = %q", text)
	}
}

func TestPositionsPnLLabeledInAccountCurrency(t *testing.T) {
	cs := session(t, &fakeBroker{})
	res := call(t, cs, "list_positions", map[string]any{})
	b, _ := json.Marshal(res.StructuredContent)
	var out positionsOut
	json.Unmarshal(b, &out)
	if len(out.Positions) != 1 || out.Positions[0].PnLCurrency != "MXN" {
		t.Fatalf("got %+v", out.Positions)
	}
}

func TestNotConnectedGivesLinkNotCredentialRequest(t *testing.T) {
	cs := session(t, nil)
	res := call(t, cs, "list_positions", map[string]any{})
	text := res.Content[0].(*mcp.TextContent).Text
	if !res.IsError || !strings.Contains(text, "/connect") || !strings.Contains(text, "Never ask") {
		t.Fatalf("got %v %q", res.IsError, text)
	}
}

func decode[T any](t *testing.T, res *mcp.CallToolResult) T {
	t.Helper()
	if res.IsError {
		t.Fatalf("error result: %v", res.Content[0].(*mcp.TextContent).Text)
	}
	var out T
	b, _ := json.Marshal(res.StructuredContent)
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestPerformanceCountsTradesOnly(t *testing.T) {
	cs := session(t, &fakeBroker{})
	out := decode[perfOut](t, call(t, cs, "get_performance", map[string]any{"days": 7}))
	if out.ClosedTrades != 3 || out.Wins != 1 || out.Losses != 2 || out.RealizedPnL != 40 ||
		out.FundingFees != -4.5 || out.NetResult != 35.5 || out.BestTrade != 120 || out.WorstTrade != -50 ||
		out.Currency != "MXN" || out.WinRatePct != 33.3 || len(out.ByInstrument) != 2 {
		t.Fatalf("got %+v", out)
	}
}

func TestTradeHistoryFiltersAndSorts(t *testing.T) {
	cs := session(t, &fakeBroker{})
	out := decode[historyOut](t, call(t, cs, "get_trade_history", map[string]any{"type": "trade"}))
	if out.Count != 3 || out.Transactions[0].Date != "2026-12-12T10:00:00" {
		t.Fatalf("got %+v", out)
	}
}

func TestIndicatorsAndScanRun(t *testing.T) {
	cs := session(t, &fakeBroker{})
	ind := decode[indicatorsOut](t, call(t, cs, "get_indicators", map[string]any{"epic": "gas"}))
	if ind.Epic != "NATURALGAS" || ind.EMA21 == 0 || ind.ATR14 <= 0 || ind.Trend == "" {
		t.Fatalf("got %+v", ind)
	}
	sc := decode[setupsOut](t, call(t, cs, "scan_setups", map[string]any{}))
	if sc.Epic != "NATURALGAS" || sc.LastClosedDay == "" || sc.StrategyEvidence == "" {
		t.Fatalf("got %+v", sc)
	}
	today := time.Now().UTC().Format("2006-01-02")
	if sc.LastClosedDay >= today {
		t.Fatalf("last closed day %s must be before today %s", sc.LastClosedDay, today)
	}
}

func (f *fakeBroker) SetTrailing(context.Context, string, float64, *float64) (*capital.Confirmation, error) {
	return nil, nil
}

func (f *fakeBroker) Preferences(context.Context) (*capital.Preferences, error) {
	return &capital.Preferences{Leverages: map[string]int{"COMMODITIES": 20}}, nil
}

func (f *fakeBroker) Activity(context.Context, time.Time, time.Time) ([]capital.Activity, error) {
	return nil, nil
}
