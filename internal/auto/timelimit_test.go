package auto

import (
	"context"
	"testing"
	"time"

	"github.com/EfraHdz-git/tradingbud/internal/store"
)

// The owner restarts or removes a live trade's time limit; the paper trade
// keeps its own.
func TestLiveTimeLimitRestartAndRemove(t *testing.T) {
	ctx := context.Background()
	x, _ := newExec(t)
	st := x.Store
	code, _ := st.CreateInvite(ctx, "", "owner", "", time.Hour, 1)
	user, _ := st.RedeemInvite(ctx, code, "", "Owner")
	now := time.Date(2026, 12, 30, 15, 0, 0, 0, time.UTC)
	e := &Engine{Store: st, Pub: &pubs{}, Now: func() time.Time { return now }}
	r := &store.Round{UserID: user.ID, Epic: "GOLD", Status: "decided", LiveStatus: "open", LiveDealID: "D9", WinnerTeam: BaselineRule,
		Labels: map[string]string{}}
	if err := st.SaveRound(ctx, r); err != nil {
		t.Fatal(err)
	}
	paperUntil := now.Add(-time.Minute) // the 4 hours are up
	w := &store.Proposal{RoundID: r.ID, UserID: user.ID, Team: BaselineRule, Epic: "GOLD", Action: "BUY", Kind: store.KindRule,
		Winner: true, Valid: true, MaxHoldMin: 240, HoldUntil: &paperUntil, PaperStatus: "open"}
	if err := st.SaveProposal(ctx, w); err != nil {
		t.Fatal(err)
	}
	if u := liveHoldUntil(e.winner(ctx, r)); u == nil || !u.Equal(paperUntil) {
		t.Fatalf("before: %v", u)
	}
	u, err := e.SetLiveTimeLimit(ctx, user.ID, "D9", "restart")
	if err != nil || u == nil || !u.Equal(now.Add(4*time.Hour)) {
		t.Fatalf("restart: %v %v", u, err)
	}
	if u, err := e.SetLiveTimeLimit(ctx, user.ID, "D9", "remove"); err != nil || u != nil {
		t.Fatalf("remove: %v %v", u, err)
	}
	got := e.winner(ctx, r)
	if liveHoldUntil(got) != nil || got.HoldUntil == nil || !got.HoldUntil.Equal(paperUntil) {
		t.Fatalf("the live trade has no time limit and the paper one keeps its own: %v %v", liveHoldUntil(got), got.HoldUntil)
	}
	if _, err := e.SetLiveTimeLimit(ctx, user.ID, "nope", "remove"); err == nil {
		t.Fatal("unknown deal")
	}
}
