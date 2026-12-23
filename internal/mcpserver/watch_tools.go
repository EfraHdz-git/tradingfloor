package mcpserver

import (
	"context"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/EfraHdz-git/tradingbud/internal/watch"
)

// SetWatcher adds the market watch tools.
func (s *Server) SetWatcher(w *watch.Watcher) { s.watcher = w }

type watchIn struct {
	Epic           string `json:"epic" jsonschema:"market epic or common name, e.g. NATURALGAS or gas"`
	HeartbeatHours int    `json:"heartbeat_hours,omitempty" jsonschema:"status message every N hours when nothing else happens (default: 4 with a position there, else 24)"`
}

type watchesOut struct {
	Watches []watch.Watch `json:"watches"`
}

func (s *Server) addWatchTools(srv *mcp.Server) {
	w := s.watcher
	ro := &mcp.ToolAnnotations{ReadOnlyHint: true}
	change := &mcp.ToolAnnotations{DestructiveHint: ptr(false)}

	mcp.AddTool(srv, &mcp.Tool{Name: "watch_market", Annotations: change,
		Description: "Subscribe to a market (\"watch natural gas\", \"keep an eye on my gas trade\"): returns a briefing now, then " +
			"TradingFloor sends trading.update events when something meaningful happens there: new daily setups, important moves " +
			"and structure on the user's open positions in it, storage and weather changes (gas), high-impact US releases, and a " +
			"periodic status. Informational only: it never trades."},
		func(ctx context.Context, req *mcp.CallToolRequest, in watchIn) (*mcp.CallToolResult, *watch.Briefing, error) {
			b, err := w.Add(ctx, userID(req), normalizeEpic(in.Epic), in.HeartbeatHours)
			return toolErr(err), b, nil
		})

	mcp.AddTool(srv, &mcp.Tool{Name: "unwatch_market", Annotations: change,
		Description: "Stop watching a market."},
		func(ctx context.Context, req *mcp.CallToolRequest, in watchIn) (*mcp.CallToolResult, *okOut, error) {
			if err := w.Remove(ctx, userID(req), normalizeEpic(in.Epic)); err != nil {
				return toolErr(err), nil, nil
			}
			return nil, &okOut{OK: true, Message: "No longer watching " + normalizeEpic(in.Epic) + "."}, nil
		})

	mcp.AddTool(srv, &mcp.Tool{Name: "list_watches", Annotations: ro,
		Description: "Markets the user is watching."},
		func(ctx context.Context, req *mcp.CallToolRequest, _ emptyIn) (*mcp.CallToolResult, *watchesOut, error) {
			ws, err := w.List(ctx, userID(req))
			return toolErr(err), &watchesOut{Watches: ws}, nil
		})

	mcp.AddTool(srv, &mcp.Tool{Name: "market_briefing", Annotations: ro,
		Description: "Everything important about one market right now: price, trend, the user's positions there, last daily setups, " +
			"storage and weather (gas), and high-impact US releases in the next 48 h. Does not subscribe."},
		func(ctx context.Context, req *mcp.CallToolRequest, in watchIn) (*mcp.CallToolResult, *watch.Briefing, error) {
			b, err := w.Brief(ctx, userID(req), normalizeEpic(in.Epic))
			return toolErr(err), b, nil
		})
}
