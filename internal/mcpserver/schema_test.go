package mcpserver

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/EfraHdz-git/tradingbud/internal/ai"
	"github.com/EfraHdz-git/tradingbud/internal/auto"
	"github.com/EfraHdz-git/tradingbud/internal/events"
	"github.com/EfraHdz-git/tradingbud/internal/store"
	"github.com/EfraHdz-git/tradingbud/internal/store/storetest"
	"github.com/EfraHdz-git/tradingbud/internal/trading"
)

type bearer struct{ tok string }

func (b bearer) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+b.tok)
	return http.DefaultTransport.RoundTrip(r)
}

// TestOutputsMatchDeclaredSchemas calls tools as a signed-in user and checks
// each structured result against the tool's output schema, as ChatGPT does.
func TestOutputsMatchDeclaredSchemas(t *testing.T) {
	ctx := context.Background()
	st := storetest.Open(t)
	defer st.Close()
	code, _ := st.CreateInvite(ctx, "", "owner", "", time.Hour, 1)
	u, _ := st.RedeemInvite(ctx, code, "", "Owner")
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	tr := trading.New(st, oneBroker{&fakeBroker{}}, nil, "https://tb.example", log)
	s := New(st, oneBroker{&fakeBroker{}}, tr, log)
	s.SetAutopilot(&auto.Engine{Store: st, Brokers: oneBroker{&fakeBroker{}}, AI: ai.NewGateway(), Exec: &auto.Executor{Store: st}})
	_ = st.PutSetting(ctx, u.ID, "autopilot_season", auto.Season{Number: 1, StartedAt: time.Now().Add(-time.Hour), Seed: "gemini"})
	rnd := &store.Round{UserID: u.ID, Season: 1, Epic: "GOLD", Trigger: "screener", Status: "decided",
		Labels: map[string]string{"A": "gemini"}, Committee: json.RawMessage(`{"winner":"A"}`), WinnerTeam: "gemini", LiveStatus: "skipped"}
	_ = st.SaveRound(ctx, rnd)
	r1, js := 1.5, 7.5
	_ = st.SaveProposal(ctx, &store.Proposal{RoundID: rnd.ID, UserID: u.ID, Season: 1, Team: "gemini", Label: "A", Epic: "GOLD",
		Action: "BUY", Entry: 2650, Stop: 2640, Target: 2670, Valid: true, Winner: true, JudgeScore: &js, PaperStatus: "closed", R: &r1,
		Detail: json.RawMessage(`{"discovery":{"action":"BUY"}}`)})

	// Data the tools will return.
	_ = st.SaveUpdate(ctx, u.ID, "watch", events.Update{Kind: "watch", Title: "Watching NATURALGAS", Text: "status"}, 1)
	ap, _ := st.CreateApproval(ctx, u.ID, "set_stop", map[string]any{"title": "Stop 3.45", "summary": []string{"a"}}, time.Minute)
	_, _ = st.ClaimApproval(ctx, ap.ID, u.ID)
	_ = st.FinishApproval(ctx, ap.ID, "executed", map[string]string{"message": "done"})

	verify := func(_ context.Context, tok string, _ *http.Request) (*auth.TokenInfo, error) {
		return &auth.TokenInfo{UserID: tok, Expiration: time.Now().Add(time.Hour)}, nil
	}
	ts := httptest.NewServer(auth.RequireBearerToken(verify, nil)(s.Handler()))
	defer ts.Close()
	c := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "0"}, nil)
	cs, err := c.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: ts.URL,
		HTTPClient: &http.Client{Transport: bearer{u.ID}}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()
	tools, err := cs.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	schemas := map[string]*jsonschema.Resolved{}
	for _, tl := range tools.Tools {
		if tl.OutputSchema == nil {
			continue
		}
		b, _ := json.Marshal(tl.OutputSchema)
		var sc jsonschema.Schema
		if err := json.Unmarshal(b, &sc); err != nil {
			t.Fatalf("%s schema: %v", tl.Name, err)
		}
		r, err := sc.Resolve(nil)
		if err != nil {
			t.Fatalf("%s resolve: %v", tl.Name, err)
		}
		schemas[tl.Name] = r
	}
	calls := map[string]map[string]any{
		"get_quote": {"epic": "gas"}, "get_candles": {"epic": "gas", "count": 5}, "get_account": {},
		"list_positions": {}, "get_performance": {"days": 7}, "get_trade_history": {}, "get_updates": {},
		"get_approval": {"approval_id": ap.ID}, "get_limits": {}, "list_alerts": {}, "access_status": {},
		"get_indicators": {"epic": "gas"}, "scan_all_setups": {}, "list_markets": {}, "system_status": {}, "place_trade": {"epic": "oil", "direction": "BUY", "size": 30, "stop_level": 80.5, "profit_level": 81.4}, "scan_setups": {"epic": "cable"},
		"autopilot_status": {}, "autopilot_rounds": {}, "autopilot_leaderboard": {},
		"autopilot_set_sizes": {"sizes": map[string]any{"GOLD": 0.1}}, "autopilot_set_mode": {"mode": "PAPER"},
		"autopilot_request_round": {"epic": "GOLD"}, "autopilot_check_providers": {}, "autopilot_dashboard": {}, "autopilot_security_events": {},
		"propose_trade": {"epic": "GOLD", "direction": "BUY", "entry_min": 2649, "entry_max": 2651, "stop_loss": 2640,
			"take_profit": 2670, "rationale": "test"},
		"list_candidates": {}, "request_market_scan": {}, "request_position_review": {"round_id": "rnd_x"},
		"get_decision_history": {}, "get_execution_history": {}, "get_agent_performance": {}, "get_model_evaluations": {},
		"get_ai_costs": {}, "get_latency_metrics": {}, "get_orchestration_status": {}, "get_risk_exceptions": {},
	}
	for name, args := range calls {
		res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if res.IsError {
			t.Errorf("%s returned an error: %v", name, res.Content[0].(*mcp.TextContent).Text)
			continue
		}
		sch, ok := schemas[name]
		if !ok {
			t.Errorf("%s has no output schema", name)
			continue
		}
		b, _ := json.Marshal(res.StructuredContent)
		var inst any
		_ = json.Unmarshal(b, &inst)
		if err := sch.Validate(inst); err != nil {
			t.Errorf("%s output does not match its schema: %v", name, err)
		}
		if name == "get_updates" && !strings.Contains(string(b), `"text":"status"`) {
			t.Errorf("get_updates content: %s", b)
		}
	}
}
