package auto

import (
	"context"
	"encoding/json"
	"testing"
	"time"
)

// Trading hours from the Settings page are stored in the owner's time zone
// and checked there; pause is instant and resume goes through the passkey.
func TestTradingScheduleFromSettings(t *testing.T) {
	ctx := context.Background()
	x, _ := newExec(t)
	st := x.Store
	code, _ := st.CreateInvite(ctx, "", "owner", "", time.Hour, 1)
	user, _ := st.RedeemInvite(ctx, code, "", "Owner")
	ap := &fakeApprover{}
	e := &Engine{Store: st, Pub: &pubs{}, Approve: ap}

	for _, bad := range []Schedule{{Start: "09:00", End: "", Timezone: "UTC"}, {Start: "9am", End: "17:00", Timezone: "UTC"}, {Start: "09:00", End: "17:00", Timezone: "Mars/Base"}, {Start: "09:00", End: "09:00", Timezone: "UTC"}} {
		if _, err := e.RequestSchedule(ctx, user.ID, bad); err == nil {
			t.Fatalf("%+v should be refused", bad)
		}
	}
	if _, err := e.RequestSchedule(ctx, user.ID, Schedule{Start: "08:00", End: "15:00", Timezone: "America/Mexico_City"}); err != nil || ap.action != ScheduleAction {
		t.Fatalf("request: %v %q", err, ap.action)
	}
	if _, err := e.ApproveSchedule(ctx, user.ID, json.RawMessage(ap.data)); err != nil {
		t.Fatal(err)
	}
	pol, _ := loadPolicy(ctx, st, user.ID)
	if pol.Timezone != "America/Mexico_City" || pol.EntryWindowStart != "08:00" || pol.EntryWindowEnd != "15:00" {
		t.Fatalf("policy %+v", pol)
	}
	// Tuesday 2026-12-29: 14:30 UTC is 08:30 in Mexico City (open), 21:30 UTC is 15:30 (closed).
	if !pol.InEntryWindow(time.Date(2026, 12, 29, 14, 30, 0, 0, time.UTC)) || pol.InEntryWindow(time.Date(2026, 12, 29, 21, 30, 0, 0, time.UTC)) {
		t.Fatal("window not checked in the owner's time zone")
	}
	// Back to all market hours.
	if _, err := e.RequestSchedule(ctx, user.ID, Schedule{Timezone: "America/Mexico_City"}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.ApproveSchedule(ctx, user.ID, json.RawMessage(ap.data)); err != nil {
		t.Fatal(err)
	}
	if pol, _ = loadPolicy(ctx, st, user.ID); pol.EntryWindowStart != "" || pol.EntryWindowEnd != "" {
		t.Fatalf("policy %+v", pol)
	}

	if err := e.Pause(ctx, user.ID, "test"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.RequestResume(ctx, user.ID, "PAPER"); err != nil || ap.action != ResumeAction {
		t.Fatalf("resume: %v %q", err, ap.action)
	}
	if _, err := e.ApproveResume(ctx, user.ID, json.RawMessage(ap.data)); err != nil {
		t.Fatal(err)
	}
	if s, err := loadState(ctx, st, user.ID); err != nil || s.Mode != ModePaper {
		t.Fatalf("mode %q %v", s.Mode, err)
	}
}
