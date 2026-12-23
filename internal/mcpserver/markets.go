package mcpserver

import (
	"context"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Market is one of the markets TradingFloor knows well (TradeLab's 11).
type Market struct {
	Epic  string `json:"epic"`
	Name  string `json:"name"`
	Kind  string `json:"kind"`
	Notes string `json:"notes"`
}

var Markets = []Market{
	{"NATURALGAS", "US natural gas", "commodity", "Tested strategy: daily EMA21 bounce. EIA storage Thursdays 10:30 ET; weather-driven."},
	{"OIL_CRUDE", "US crude oil (WTI)", "commodity", "EIA petroleum inventories Wednesdays 10:30 ET; OPEC and macro news."},
	{"GOLD", "Gold", "commodity", "Moves with real yields, the dollar and risk sentiment."},
	{"SILVER", "Silver", "commodity", "Like gold but more volatile; partly industrial."},
	{"COPPER", "Copper", "commodity", "Industrial metal; sensitive to China and global growth."},
	{"US100", "Nasdaq 100", "index", "US tech stocks; reacts to rates, CPI, jobs and big-tech earnings."},
	{"US500", "S&P 500", "index", "Broad US stocks; reacts to the Fed, CPI and jobs reports."},
	{"EURUSD", "Euro / US dollar", "fx", "ECB and Fed decisions, euro-area and US data."},
	{"GBPUSD", "British pound / US dollar", "fx", "Bank of England and Fed; UK and US data."},
	{"USDJPY", "US dollar / Japanese yen", "fx", "Bank of Japan and Fed; US yields; priced in yen."},
	{"AUDUSD", "Australian dollar / US dollar", "fx", "RBA and Fed; China and commodity prices."},
}

func marketEpics() []string {
	out := make([]string, len(Markets))
	for i, m := range Markets {
		out[i] = m.Epic
	}
	return out
}

type marketsOut struct {
	Markets []Market `json:"markets"`
	Note    string   `json:"note"`
}

func (s *Server) addMarketTools(srv *mcp.Server) {
	mcp.AddTool(srv, &mcp.Tool{Name: "list_markets", Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
		Description: "The markets TradingFloor knows well, with what moves them. Any other Capital.com epic also works in the tools."},
		func(context.Context, *mcp.CallToolRequest, emptyIn) (*mcp.CallToolResult, *marketsOut, error) {
			return nil, &marketsOut{Markets: Markets, Note: "Common names work too: gas, oil, gold, silver, copper, nasdaq, " +
				"S&P 500, euro, pound or cable, yen, aussie, or pairs like EUR/USD."}, nil
		})
}
