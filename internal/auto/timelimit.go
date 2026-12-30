package auto

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// SetLiveTimeLimit changes an open live trade's time limit (the owner's
// buttons): "restart" starts its hold again from now, "remove" leaves only
// its stop and target. The paper trade keeps its own time limit.
func (e *Engine) SetLiveTimeLimit(ctx context.Context, uid, dealID, action string) (*time.Time, error) {
	open, err := e.Store.Rounds(ctx, uid, time.Time{}, "open", 100)
	if err != nil {
		return nil, err
	}
	for _, r := range open {
		if r.LiveDealID != dealID || r.UserID != uid {
			continue
		}
		w := e.winner(ctx, r)
		if w == nil {
			return nil, errors.New("this trade has no recorded idea")
		}
		switch action {
		case "remove":
			setDetail(w, "live_no_time_limit", true)
			setDetail(w, "live_hold_until", 0)
		case "restart":
			hold := w.MaxHoldMin
			if hold <= 0 {
				hold = 240
			}
			until := e.now().UTC().Add(time.Duration(hold) * time.Minute)
			setDetail(w, "live_no_time_limit", false)
			setDetail(w, "live_hold_until", until.Unix())
		default:
			return nil, errors.New("action must be restart or remove")
		}
		if err := e.Store.SaveProposal(ctx, w); err != nil {
			return nil, err
		}
		_ = e.Store.Audit(ctx, uid, "user:"+uid, "autopilot.time_limit", map[string]any{"deal_id": dealID, "action": action})
		e.publish(ctx, uid, "autopilot_time_limit", "Time limit changed",
			fmt.Sprintf("%s %s: time limit %s.", w.Action, w.Epic, map[string]string{"remove": "removed (stop and target only)",
				"restart": "restarted"}[action]), w.Epic)
		return liveHoldUntil(w), nil
	}
	return nil, errors.New("no open autopilot trade with that deal")
}
