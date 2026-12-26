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
