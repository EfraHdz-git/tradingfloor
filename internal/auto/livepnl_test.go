package auto

import (
	"context"
	"testing"
	"time"

	"github.com/EfraHdz-git/tradingbud/internal/capital"
	"github.com/EfraHdz-git/tradingbud/internal/store"
)

type lagBroker struct {
	seasonBroker
	txs []capital.Transaction
}

func (b *lagBroker) Transactions(ctx context.Context, from, to time.Time) ([]capital.Transaction, error) {
	return b.txs, nil
}

// A live trade that left the broker waits 30 minutes from its close (not
// from the round's last save) for its result, and a result that shows up
// later is filled in.
func TestLiveResultWaitsFromTheCloseAndIsBackfilled(t *testing.T) {
	ctx := context.Background()
	x, eb := newExec(t)
	st := x.Store
	code, _ := st.CreateInvite(ctx, "", "owner", "", time.Hour, 1)
	user, _ := st.RedeemInvite(ctx, code, "", "Owner")
	now := time.Date(2026, 12, 30, 18, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }
	st.SetClock(clock)
	b := &lagBroker{seasonBroker: seasonBroker{execBroker: *eb}}
	e := &Engine{Store: st, Brokers: oneBroker{b}, Pub: &pubs{}, Exec: x, Now: clock}
	opened := now.Add(-3 * time.Hour)
	st.SetClock(func() time.Time { return opened })
	r := &store.Round{UserID: user.ID, Epic: "GOLD", Status: "decided", LiveStatus: "open", LiveDealID: "D7", LiveRisk: 100,
		WinnerTeam: BaselineRule, Labels: map[string]string{}}
	if err := st.SaveRound(ctx, r); err != nil {
		t.Fatal(err)
	}
	st.SetClock(clock)
	reload := func() *store.Round { x, _ := st.Round(ctx, r.ID); return x }

	e.trackLive(ctx, user.ID, b, reload(), now) // gone from the positions, no result yet
	if got := reload(); got.LiveStatus != "open" {
		t.Fatalf("it must wait for the result, got %s %q", got.LiveStatus, got.LiveNote)
	}
	now = now.Add(10 * time.Minute)
	e.trackLive(ctx, user.ID, b, reload(), now)
	if got := reload(); got.LiveStatus != "open" {
		t.Fatalf("still waiting after 10 minutes, got %s", got.LiveStatus)
	}
	now = now.Add(25 * time.Minute)
	e.trackLive(ctx, user.ID, b, reload(), now)
	got := reload()
	if got.LiveStatus != "closed" || got.LivePnL != nil {
		t.Fatalf("after 30 minutes it closes without a result: %s %v %q", got.LiveStatus, got.LivePnL, got.LiveNote)
	}
	b.txs = []capital.Transaction{{Date: now.Format("2006-01-02T15:04:05"), Type: "TRADE", DealID: "D7", Amount: 55, Currency: "MXN"}}
	now = now.Add(5 * time.Minute)
	e.backfillLivePnL(ctx, user.ID, b, now)
	got = reload()
	if got.LivePnL == nil || *got.LivePnL != 55 || got.LiveR == nil || *got.LiveR != 0.55 {
		t.Fatalf("backfilled result: %v %v %q", got.LivePnL, got.LiveR, got.LiveNote)
	}
}
