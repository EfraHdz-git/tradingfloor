package auto

import (
	"context"
	"encoding/json"
	"testing"
	"time"
)

// Sizes from the Settings page go through the passkey; sizes must be above 0
// and unchanged sizes don't count.
func TestSizesFromSettings(t *testing.T) {
	ctx := context.Background()
	x, _ := newExec(t)
	st := x.Store
	code, _ := st.CreateInvite(ctx, "", "owner", "", time.Hour, 1)
	user, _ := st.RedeemInvite(ctx, code, "", "Owner")
	ap := &fakeApprover{}
	e := &Engine{Store: st, Pub: &pubs{}, Approve: ap}
	def := DefaultSizes()
	if _, err := e.RequestSizes(ctx, user.ID, map[string]float64{"GOLD": def["GOLD"]}); err == nil {
		t.Fatal("nothing changes: no approval")
	}
	for _, bad := range []float64{-1, 0} {
		if _, err := e.RequestSizes(ctx, user.ID, map[string]float64{"GOLD": bad}); err == nil {
			t.Fatalf("size %v refused", bad)
		}
	}
	if _, err := e.RequestSizes(ctx, user.ID, map[string]float64{"gold": 2, "COPPER": 500}); err != nil || ap.action != SizesAction {
		t.Fatalf("request: %v %q", err, ap.action)
	}
	if _, err := e.ApproveSizes(ctx, user.ID, json.RawMessage(ap.data)); err != nil {
		t.Fatal(err)
	}
	pol, _ := loadPolicy(ctx, st, user.ID)
	if pol.InstrumentSizes["GOLD"] != 2 {
		t.Fatalf("gold %v", pol.InstrumentSizes["GOLD"])
	}
	if pol.InstrumentSizes["COPPER"] != 500 {
		t.Fatalf("copper %v", pol.InstrumentSizes["COPPER"])
	}
}
