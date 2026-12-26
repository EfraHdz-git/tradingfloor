package auto

import (
	"context"
	"time"
)

// ScanHit is one market a scan flagged.
type ScanHit struct {
	Epic    string `json:"epic"`
	Reason  string `json:"reason"`
	Trigger string `json:"trigger"`
	Picked  bool   `json:"picked"` // it got a round
}

// LastScan is the latest pass's scan (stored each pass).
type LastScan struct {
	At   time.Time `json:"at"`
	Hits []ScanHit `json:"hits"`
	Note string    `json:"note,omitempty"` // why nothing was picked
}

// TodayRealized is the owner's realized profit or loss today (broker hours in
// the policy's time zone) and the number of trades it counts.
func (e *Engine) TodayRealized(ctx context.Context) (float64, int, error) {
	uid, b, err := e.owner(ctx)
	if err != nil {
		return 0, 0, err
	}
	pol, err := loadPolicy(ctx, e.Store, uid)
	if err != nil {
		return 0, 0, err
	}
	return todayPnL(ctx, b, pol, e.now())
}

// RoundsRunning is how many of the owner's rounds are still running (the
// last 48 hours). Public and a count only: the deploy waits for zero so it
// never restarts the service in the middle of a round.
func (e *Engine) RoundsRunning(ctx context.Context) (int, error) {
	uid, _, err := e.owner(ctx)
	if err != nil {
		return 0, err
	}
	rs, err := e.Store.Rounds(ctx, uid, e.now().Add(-48*time.Hour), "", 12)
	if err != nil {
		return 0, err
	}
	n := 0
	for _, r := range rs {
		if r.Status == "running" {
			n++
		}
	}
	return n, nil
}
