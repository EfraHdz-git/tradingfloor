package mcpserver

import (
	"context"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/EfraHdz-git/tradingbud/internal/auto"
	"github.com/EfraHdz-git/tradingbud/internal/store"
)

type humanIn struct {
	Days      int  `json:"days,omitempty" jsonschema:"how far back, in days (default 90)"`
	Reconcile bool `json:"reconcile,omitempty" jsonschema:"read Capital.com first so trades from the last 3 days are current"`
}

type humanOut struct {
	Reconcile *auto.HumanReport `json:"reconcile,omitempty"`
	Board     *auto.HumanBoard  `json:"board"`
}

type annotateIn struct {
	DealID string `json:"deal_id" jsonschema:"the Capital.com deal id of the trade"`
	Note   string `json:"note,omitempty" jsonschema:"the owner's note"`
	Clear  bool   `json:"clear,omitempty" jsonschema:"remove the trade's notes instead"`
}

type classifyIn struct {
	DealID  string `json:"deal_id" jsonschema:"the Capital.com deal id of the trade"`
	Channel string `json:"channel" jsonschema:"HUMAN_MANUAL (the owner's own idea) or HUMAN_AI_ASSISTED (from an AI proposal)"`
	RoundID string `json:"round_id,omitempty" jsonschema:"for HUMAN_AI_ASSISTED: the autopilot round the trade was based on"`
}

type humanTradeOut struct {
	Message string            `json:"message"`
	Trade   *store.HumanTrade `json:"trade"`
}

func (s *Server) addHumanTools(srv *mcp.Server) {
	e := s.autopilot
	readOnly := &mcp.ToolAnnotations{ReadOnlyHint: true}
	change := &mcp.ToolAnnotations{DestructiveHint: ptr(false)}

	mcp.AddTool(srv, &mcp.Tool{Name: "human_trades", Annotations: readOnly,
		Description: "Owner only: the owner's own trades (not opened by the autopilot), reconciled from Capital.com, with " +
			"the Human Trading leaderboard per channel (HUMAN_MANUAL, HUMAN_AI_ASSISTED, HUMAN_UNCLASSIFIED): realized money, " +
			"win rate, profit factor, expectancy, cumulative R, max drawdown, risk compliance and intervention value against " +
			"the linked AI proposal. Kept apart from the AI teams' and committee's results."},
		func(ctx context.Context, req *mcp.CallToolRequest, in humanIn) (*mcp.CallToolResult, *humanOut, error) {
			uid, err := s.owner(ctx, req)
			if err != nil {
				return toolErr(err), nil, nil
			}
			out := &humanOut{}
			if in.Reconcile {
				if out.Reconcile, err = e.ReconcileHuman(ctx); err != nil {
					return toolErr(err), nil, nil
				}
			}
			days := in.Days
			if days <= 0 {
				days = 90
			}
			if out.Board, err = e.HumanBoard(ctx, uid, time.Now().AddDate(0, 0, -days)); err != nil {
				return toolErr(err), nil, nil
			}
			return nil, out, nil
		})

	mcp.AddTool(srv, &mcp.Tool{Name: "annotate_trade", Annotations: change,
		Description: "Owner only: add the owner's note to one of their own trades (a reason, a mistake, a lesson), or clear its notes."},
		func(ctx context.Context, req *mcp.CallToolRequest, in annotateIn) (*mcp.CallToolResult, *humanTradeOut, error) {
			uid, err := s.owner(ctx, req)
			if err != nil {
				return toolErr(err), nil, nil
			}
			if in.Clear {
				h, err := e.ClearHumanNotes(ctx, uid, strings.TrimSpace(in.DealID))
				if err != nil {
					return toolErr(err), nil, nil
				}
				return nil, &humanTradeOut{Message: "Notes removed.", Trade: h}, nil
			}
			h, err := e.AnnotateHuman(ctx, uid, strings.TrimSpace(in.DealID), in.Note)
			if err != nil {
				return toolErr(err), nil, nil
			}
			return nil, &humanTradeOut{Message: "Note saved.", Trade: h}, nil
		})

	mcp.AddTool(srv, &mcp.Tool{Name: "classify_trade", Annotations: change,
		Description: "Owner only: state the channel of one of the owner's trades. Intent is never guessed: a reconciled trade " +
			"stays HUMAN_UNCLASSIFIED until the owner says HUMAN_MANUAL, or HUMAN_AI_ASSISTED with the round it came from " +
			"(that links it to the round's winning proposal, for intervention value)."},
		func(ctx context.Context, req *mcp.CallToolRequest, in classifyIn) (*mcp.CallToolResult, *humanTradeOut, error) {
			uid, err := s.owner(ctx, req)
			if err != nil {
				return toolErr(err), nil, nil
			}
			h, err := e.ClassifyHuman(ctx, uid, strings.TrimSpace(in.DealID), strings.ToUpper(strings.TrimSpace(in.Channel)), strings.TrimSpace(in.RoundID))
			if err != nil {
				return toolErr(err), nil, nil
			}
			return nil, &humanTradeOut{Message: "Classified.", Trade: h}, nil
		})
}
