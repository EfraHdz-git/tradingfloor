package auto

import (
	"context"
	"testing"
	"time"

	"github.com/EfraHdz-git/tradingbud/internal/store"
)

// A round cut off mid-way (a restart) is marked interrupted after an hour and
// stops counting as running; a round in progress is left alone.
func TestStuckRoundsAreMarkedInterrupted(t *testing.T) {
	ctx := context.Background()
	x, _ := newExec(t)
	st := x.Store
	code, _ := st.CreateInvite(ctx, "", "owner", "", time.Hour, 1)
	user, err := st.RedeemInvite(ctx, code, "", "Owner")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	old := &store.Round{UserID: user.ID, Epic: "EURUSD", Status: "running", Labels: map[string]string{}}
	fresh := &store.Round{UserID: user.ID, Epic: "GOLD", Status: "running", Labels: map[string]string{}}
	for _, r := range []*store.Round{old, fresh} {
		if err := st.SaveRound(ctx, r); err != nil {
			t.Fatal(err)
		}
	}
	e := &Engine{Store: st, Now: func() time.Time { return now.Add(30 * time.Minute) }}
	if n := e.expireStuckRounds(ctx, user.ID); n != 0 {
		t.Fatalf("nothing is stuck after 30 minutes, got %d", n)
	}
	e.Now = func() time.Time { return now.Add(3 * time.Hour) }
	if n := e.expireStuckRounds(ctx, user.ID); n != 2 {
		t.Fatalf("both rounds are stuck after 3 hours, got %d", n)
	}
	r, _ := st.Round(ctx, old.ID)
	if r.Status != "interrupted" {
		t.Fatalf("status %q", r.Status)
	}
}
