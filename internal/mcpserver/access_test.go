package mcpserver

import (
	"context"
	"io"
	"log/slog"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/EfraHdz-git/tradingbud/internal/store"
)

func TestPendingGate(t *testing.T) {
	ctx := context.Background()
	st, _ := store.Open(ctx, ":memory:")
	defer st.Close()
	_ = st.RequestAccess(ctx, "usr_p", "Pat", "p@example.com", "")
	s := New(st, oneBroker{&fakeBroker{}}, nil, slog.New(slog.NewTextHandler(io.Discard, nil)))
	reached := 0
	h := s.pendingGate(func(context.Context, string, mcp.Request) (mcp.Result, error) {
		reached++
		return &mcp.CallToolResult{}, nil
	})
	call := func(user, tool string) *mcp.CallToolResult {
		req := &mcp.ServerRequest[*mcp.CallToolParamsRaw]{Params: &mcp.CallToolParamsRaw{Name: tool},
			Extra: &mcp.RequestExtra{TokenInfo: &auth.TokenInfo{UserID: user}}}
		res, _ := h(ctx, "tools/call", req)
		return res.(*mcp.CallToolResult)
	}
	if r := call("usr_p", "list_positions"); !r.IsError || !strings.Contains(r.Content[0].(*mcp.TextContent).Text, "pending") || reached != 0 {
		t.Fatal("pending user reached a tool")
	}
	if call("usr_p", "access_status"); reached != 1 {
		t.Fatal("access_status blocked")
	}
	_ = st.DecideAccess(ctx, "usr_p", true)
	if call("usr_p", "list_positions"); reached != 2 {
		t.Fatal("approved user still blocked")
	}
}

func TestMarketNames(t *testing.T) {
	for in, want := range map[string]string{"gas": "NATURALGAS", "EUR/USD": "EURUSD", "cable": "GBPUSD", "yen": "USDJPY",
		"aussie": "AUDUSD", "copper": "COPPER", "s&p 500": "US500", "nasdaq": "US100", "gold": "GOLD", "crude oil": "OIL_CRUDE"} {
		if got := normalizeEpic(in); got != want {
			t.Errorf("%q -> %q, want %q", in, got, want)
		}
	}
	if len(Markets) != 11 {
		t.Fatalf("%d markets", len(Markets))
	}
}
