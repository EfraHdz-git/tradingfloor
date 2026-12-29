package auto

import (
	"context"
	"encoding/json"
	"testing"
	"time"
)

// The owner's passkey turns limits off (0) or changes them; untouched
// limits keep their value.
func TestRiskLimitsFromTheDashboard(t *testing.T) {
	ctx := context.Background()
	x, _ := newExec(t)
	st := x.Store
	code, _ := st.CreateInvite(ctx, "", "owner", "", time.Hour, 1)
	user, _ := st.RedeemInvite(ctx, code, "", "Owner")
	ap := &fakeApprover{}
	e := &Engine{Store: st, Pub: &pubs{}, Approve: ap}
	zero := 0.0
	if _, err := e.RequestRiskLimits(ctx, user.ID, RiskLimits{DailyLoss: &zero, Margin: &zero}); err != nil || ap.action != RiskLimitsAction {
		t.Fatalf("request: %v %q", err, ap.action)
	}
	if _, err := e.ApproveRiskLimits(ctx, user.ID, json.RawMessage(ap.data)); err != nil {
		t.Fatal(err)
	}
	pol, _ := loadPolicy(ctx, st, user.ID)
	if pol.MaxDailyLossPct != 0 || pol.MaxMarginPct != 0 || pol.MaxAggregateRiskPct != DefaultPolicy().MaxAggregateRiskPct {
		t.Fatalf("policy %+v", pol)
	}
	if _, err := e.RequestRiskLimits(ctx, user.ID, RiskLimits{DailyLoss: &zero}); err == nil {
		t.Fatal("nothing changes: no approval")
	}
}
