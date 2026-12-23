// Package health keeps running counters of what TradingFloor does (monitor
// passes, Capital.com calls, event deliveries, approvals) for the
// system_status tool. Log lines written alongside them feed Cloud Monitoring
// log-based metrics and alerts. Counters reset when the server restarts.
package health

import (
	"os"
	"sync"
	"time"
)

type Stats struct {
	mu sync.Mutex
	s  Snapshot
}

type Snapshot struct {
	Revision  string    `json:"revision"`
	StartedAt time.Time `json:"started_at"`

	MonitorPasses      int       `json:"monitor_passes"`
	MonitorErrors      int       `json:"monitor_errors"`
	LastMonitorAt      time.Time `json:"last_monitor_at,omitempty"`
	LastMonitorMillis  int64     `json:"last_monitor_ms"`
	SlowestMonitorMs   int64     `json:"slowest_monitor_ms"`
	LastMonitorErrorAt time.Time `json:"last_monitor_error_at,omitempty"`

	CapitalCalls      int       `json:"capital_calls"`
	CapitalErrors     int       `json:"capital_errors"`
	CapitalAvgMillis  int64     `json:"capital_avg_ms"`
	CapitalSlowCalls  int       `json:"capital_slow_calls_over_2s"`
	LastCapitalError  string    `json:"last_capital_error,omitempty"`
	LastCapitalErrAt  time.Time `json:"last_capital_error_at,omitempty"`
	capitalTotalMills int64

	EventsDelivered int       `json:"events_delivered"`
	EventsFailed    int       `json:"events_failed"`
	LastEventFailAt time.Time `json:"last_event_failure_at,omitempty"`

	ApprovalsExecuted int `json:"approvals_executed"`
	ApprovalsFailed   int `json:"approvals_failed"`
}

// Default is the process-wide counter set.
var Default = New()

func New() *Stats {
	return &Stats{s: Snapshot{Revision: os.Getenv("K_REVISION"), StartedAt: time.Now().UTC()}}
}

func (h *Stats) Monitor(d time.Duration, errors int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.s.MonitorPasses++
	h.s.MonitorErrors += errors
	h.s.LastMonitorAt = time.Now().UTC()
	h.s.LastMonitorMillis = d.Milliseconds()
	if d.Milliseconds() > h.s.SlowestMonitorMs {
		h.s.SlowestMonitorMs = d.Milliseconds()
	}
	if errors > 0 {
		h.s.LastMonitorErrorAt = h.s.LastMonitorAt
	}
}

func (h *Stats) Capital(d time.Duration, failed bool, msg string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.s.CapitalCalls++
	h.s.capitalTotalMills += d.Milliseconds()
	h.s.CapitalAvgMillis = h.s.capitalTotalMills / int64(h.s.CapitalCalls)
	if d > 2*time.Second {
		h.s.CapitalSlowCalls++
	}
	if failed {
		h.s.CapitalErrors++
		h.s.LastCapitalError = msg
		h.s.LastCapitalErrAt = time.Now().UTC()
	}
}

func (h *Stats) Event(ok bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if ok {
		h.s.EventsDelivered++
	} else {
		h.s.EventsFailed++
		h.s.LastEventFailAt = time.Now().UTC()
	}
}

func (h *Stats) Approval(ok bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if ok {
		h.s.ApprovalsExecuted++
	} else {
		h.s.ApprovalsFailed++
	}
}

func (h *Stats) Snapshot() Snapshot {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.s
}
