package mcpserver

import (
	"context"
	"errors"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/EfraHdz-git/tradingbud/internal/shadow"
)

// SetShadow adds the shadow AI trader scorecard tool.
func (s *Server) SetShadow(t *shadow.Trader) { s.shadow = t }

func (s *Server) addShadowTools(srv *mcp.Server) {
	mcp.AddTool(srv, &mcp.Tool{Name: "shadow_scorecard", Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
		Description: "Owner only: results of the shadow AI trader test (round 17): Gemini decides BUY/SELL/NONE at fixed times on " +
			"live prices, trades are simulated (no orders) against a random-direction control. Shows trades, win rate, mean R, " +
			"per market, probability of beating the control, model cost, the latest decisions with reasoning, and the verdict " +
			"(judged once at 100 agent trades). Early numbers are noise: say so."},
		func(ctx context.Context, req *mcp.CallToolRequest, _ emptyIn) (*mcp.CallToolResult, *shadow.Scorecard, error) {
			if u, err := s.store.User(ctx, userID(req)); err != nil || u.Role != "owner" {
				return toolErr(errors.New("only the owner can see the shadow test")), nil, nil
			}
			sc, err := s.shadow.Scorecard(ctx)
			return toolErr(err), sc, nil
		})
}
