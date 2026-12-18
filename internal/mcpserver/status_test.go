package mcpserver

import (
	"testing"
	"time"

	"github.com/EfraHdz-git/tradingbud/internal/health"
)

func TestStatusJudgement(t *testing.T) {
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	ok := health.Snapshot{StartedAt: now.Add(-time.Hour), LastMonitorAt: now.Add(-30 * time.Second), MonitorPasses: 60}
	if s := Status(ok, now); !s.Healthy {
		t.Fatalf("healthy flagged: %v", s.Problems)
	}
	stale := ok
	stale.LastMonitorAt = now.Add(-10 * time.Minute)
	stale.LastCapitalErrAt, stale.LastCapitalError = now.Add(-time.Minute), "GET /api/v1/positions: HTTP 500"
	s := Status(stale, now)
	if s.Healthy || len(s.Problems) != 2 {
		t.Fatalf("%+v", s.Problems)
	}
	fresh := health.Snapshot{StartedAt: now.Add(-time.Minute)}
	if s := Status(fresh, now); !s.Healthy {
		t.Fatal("just started counted as broken")
	}
}
