package mcpserver

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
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
	s := New(nil, oneBroker{b}, slog.New(slog.NewTextHandler(io.Discard, nil)))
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
	for _, want := range []string{"get_quote", "get_candles", "get_account", "list_positions"} {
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
