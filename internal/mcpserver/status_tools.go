package mcpserver

import (
	"context"
	"errors"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/EfraHdz-git/tradingbud/internal/health"
)

type statusOut struct {
	Healthy  bool            `json:"healthy"`
	Problems []string        `json:"problems,omitempty"`
	Stats    health.Snapshot `json:"since_start"`
	Note     string          `json:"note"`
}

// Status judges the running counters: is the monitor running, are
// Capital.com and event delivery working?
func Status(snap health.Snapshot, now time.Time) statusOut {
	out := statusOut{Healthy: true, Stats: snap,
		Note: "Counters since the server last started (deploys restart it). Alerts for outages go to the owner's email."}
	problem := func(s string) { out.Healthy = false; out.Problems = append(out.Problems, s) }
	if up := now.Sub(snap.StartedAt); up > 3*time.Minute {
		if snap.LastMonitorAt.IsZero() || now.Sub(snap.LastMonitorAt) > 3*time.Minute {
			problem("the every-minute monitor has not run in the last 3 minutes (alerts, take-profits, watches are paused)")
		}
	}
	if !snap.LastMonitorErrorAt.IsZero() && now.Sub(snap.LastMonitorErrorAt) < 10*time.Minute {
		problem("the monitor reported errors in the last 10 minutes")
	}
	if !snap.LastCapitalErrAt.IsZero() && now.Sub(snap.LastCapitalErrAt) < 10*time.Minute {
		problem("Capital.com returned errors in the last 10 minutes: " + snap.LastCapitalError)
	}
	if !snap.LastEventFailAt.IsZero() && now.Sub(snap.LastEventFailAt) < 30*time.Minute {
		problem("an update could not be delivered to an assistant in the last 30 minutes")
	}
	return out
}

func (s *Server) addStatusTools(srv *mcp.Server) {
	mcp.AddTool(srv, &mcp.Tool{Name: "system_status", Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
		Description: "Owner only: is TradingFloor healthy? Last monitor run and its duration, Capital.com call errors and latency, " +
			"update deliveries, approvals, and any current problems."},
		func(ctx context.Context, req *mcp.CallToolRequest, _ emptyIn) (*mcp.CallToolResult, *statusOut, error) {
			if s.store != nil {
				if u, err := s.store.User(ctx, userID(req)); err != nil || u.Role != "owner" {
					return toolErr(errors.New("only the owner can see system status")), nil, nil
				}
			}
			out := Status(health.Default.Snapshot(), time.Now().UTC())
			return nil, &out, nil
		})
}
