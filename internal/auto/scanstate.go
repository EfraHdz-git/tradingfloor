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
		if r.Status == "running" && e.now().Sub(r.CreatedAt) < stuckAfter {
			n++
		}
	}
	return n, nil
}

// stuckAfter: a round still "running" this long after it started was cut
// off (the service restarted in the middle of it); a real round takes
// minutes.
const stuckAfter = time.Hour

// expireStuckRounds marks rounds cut off mid-way as interrupted, so they no
// longer count as running (the dashboard, the deploy's quiet check). Their
// trades are not touched: a round placed no order before its decision.
func (e *Engine) expireStuckRounds(ctx context.Context, uid string) int {
	rs, err := e.Store.Rounds(ctx, uid, e.now().AddDate(0, 0, -60), "", 100000)
	if err != nil {
		return 0
	}
	n := 0
	for _, r := range rs {
		if r.Status != "running" || e.now().Sub(r.CreatedAt) < stuckAfter {
			continue
		}
		r.Status = "interrupted"
		if e.Store.SaveRound(ctx, r) == nil {
			n++
			if e.Log != nil {
				e.Log.Warn("round interrupted", "round_id", r.ID, "epic", r.Epic, "started", r.CreatedAt)
			}
		}
	}
	return n
}
