package auto

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// The owner's trading schedule from the Settings page (2026-12-30): pause at
// once, resume with the passkey, and an entry window entered in the owner's
// own time zone. The window is stored with that time zone and checked in it
// (InEntryWindow), so the server's clock and daylight saving never shift it.

// ResumeAction and ScheduleAction are their passkey approvals.
const (
	ResumeAction   = "autopilot_resume"
	ScheduleAction = "autopilot_schedule"
)

// RequestResume asks for the passkey to switch the autopilot to LIVE or PAPER.
func (e *Engine) RequestResume(ctx context.Context, uid, mode string) (string, error) {
	if e.Approve == nil {
		return "", errors.New("approvals are not available")
	}
	_, warnings, err := e.ModeChange(ctx, uid, mode)
	if err != nil {
		return "", err
	}
	p, err := e.Approve.RequestAction(ctx, uid, ResumeAction, "Autopilot: switch to "+strings.ToUpper(mode),
		[]string{"Trading resumes in " + strings.ToUpper(mode) + " mode at the next pass."}, warnings, map[string]string{"mode": mode})
	if err != nil {
		return "", err
	}
	return p.ApprovalURL, nil
}

// ApproveResume switches the mode (after the passkey).
func (e *Engine) ApproveResume(ctx context.Context, uid string, data json.RawMessage) (string, error) {
	var d struct{ Mode string }
	if err := json.Unmarshal(data, &d); err != nil {
		return "", err
	}
	st, _, err := e.ModeChange(ctx, uid, d.Mode)
	if err != nil {
		return "", err
	}
	if err := e.Store.PutSetting(ctx, uid, "autopilot_state", st); err != nil {
		return "", err
	}
	_ = e.Store.Audit(ctx, uid, "user:"+uid, "autopilot.mode", map[string]any{"mode": st.Mode})
	msg := "Autopilot is " + st.Mode + "."
	e.publish(ctx, uid, "autopilot_mode", "Autopilot "+st.Mode, msg, "")
	return msg, nil
}

// Schedule is the entry window in the owner's time zone; empty start and end
// mean every broker trading hour.
type Schedule struct {
	Start    string `json:"start"`    // "09:00"
	End      string `json:"end"`      // "17:30"
	Timezone string `json:"timezone"` // IANA, e.g. America/Mexico_City
}

func (s Schedule) check() error {
	if _, err := time.LoadLocation(s.Timezone); err != nil || s.Timezone == "" {
		return fmt.Errorf("unknown time zone %q", s.Timezone)
	}
	if (s.Start == "") != (s.End == "") {
		return errors.New("give both a start and an end, or neither for all market hours")
	}
	for _, t := range []string{s.Start, s.End} {
		if t == "" {
			continue
		}
		if _, err := minutesOfDay(t); err != nil {
			return fmt.Errorf("time %q must be HH:MM", t)
		}
	}
	if s.Start != "" && s.Start == s.End {
		return errors.New("start and end can't be the same")
	}
	return nil
}

// RequestSchedule asks for the passkey to change the trading hours.
func (e *Engine) RequestSchedule(ctx context.Context, uid string, s Schedule) (string, error) {
	if e.Approve == nil {
		return "", errors.New("approvals are not available")
	}
	if err := s.check(); err != nil {
		return "", err
	}
	what := "All market hours (no window)."
	if s.Start != "" {
		what = fmt.Sprintf("New trades only between %s and %s, %s time.", s.Start, s.End, s.Timezone)
	}
	p, err := e.Approve.RequestAction(ctx, uid, ScheduleAction, "Autopilot: trading hours",
		[]string{what, "Daily limits and the trading day also follow " + s.Timezone + "."}, nil, s)
	if err != nil {
		return "", err
	}
	return p.ApprovalURL, nil
}

// ApproveSchedule stores the trading hours (after the passkey).
func (e *Engine) ApproveSchedule(ctx context.Context, uid string, data json.RawMessage) (string, error) {
	var s Schedule
	if err := json.Unmarshal(data, &s); err != nil {
		return "", err
	}
	if err := s.check(); err != nil {
		return "", err
	}
	pol, err := loadPolicy(ctx, e.Store, uid)
	if err != nil {
		return "", err
	}
	pol.Timezone, pol.EntryWindowStart, pol.EntryWindowEnd = s.Timezone, s.Start, s.End
	if err := e.Store.PutSetting(ctx, uid, "autopilot_policy", pol); err != nil {
		return "", err
	}
	_ = e.Store.Audit(ctx, uid, "user:"+uid, "autopilot.schedule", s)
	msg := "Trading hours: all market hours."
	if s.Start != "" {
		msg = fmt.Sprintf("Trading hours: %s to %s, %s time.", s.Start, s.End, s.Timezone)
	}
	e.publish(ctx, uid, "autopilot_schedule", "Trading hours updated", msg, "")
	return msg, nil
}
