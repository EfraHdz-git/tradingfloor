package auto

import (
	"context"
	"testing"
	"time"

	"github.com/EfraHdz-git/tradingbud/internal/capital"
	"github.com/EfraHdz-git/tradingbud/internal/store"
)

// A WAIT gets an "enter now" copy: the idea at the market with its own stop
// and target, opened at once on paper; none when the price is already past
// the stop or the target.
func TestEnterNowCopyOfAWait(t *testing.T) {
	mk := func(d discovery, why string) *store.Proposal {
		return &store.Proposal{Team: "openai", Action: d.Action, EntryMin: d.EntryMin, EntryMax: d.EntryMax, Stop: d.Stop,
			Target: d.Target, MaxHoldMin: 60, Kind: store.KindDiscovery, PaperStatus: "none"}
	}
	d := discovery{idea: idea{Action: "BUY", EntryMin: 2640, EntryMax: 2642, Stop: 2630, Target: 2670, MaxHold: 60}}
	o := enterNow(d, 2649.5, 2650, mk)
	if o == nil || o.Kind != store.KindEnterNow || o.EntryMin != 2650 || o.Stop != 2630 || o.Target != 2670 {
		t.Fatalf("enter now: %+v", o)
	}
	now := time.Now()
	openPaper(o, &capital.Quote{Bid: 2651.5, Offer: 2652}, nil, now)
	if o.PaperStatus != "open" || o.Entry != 2652 {
		t.Fatalf("an enter-now copy opens at once at the offer: %+v", o)
	}
	if enterNow(d, 2671, 2671.5, mk) != nil {
		t.Fatal("no copy when the price is already past the target")
	}
	late := enterNow(d, 2649.5, 2650, mk)
	openPaper(late, &capital.Quote{Bid: 2628, Offer: 2628.5}, nil, now)
	if late.PaperStatus != "missed" {
		t.Fatalf("past the stop at the open, the copy is missed: %+v", late)
	}
}

// A wait that kept the team out of a losing trade is credited with the loss
// it avoided.
func TestWaitValueAgainstEnteringAtOnce(t *testing.T) {
	ctx := context.Background()
	x, _ := newExec(t)
	st := x.Store
	code, _ := st.CreateInvite(ctx, "", "owner", "", time.Hour, 1)
	user, err := st.RedeemInvite(ctx, code, "", "Owner")
	if err != nil {
		t.Fatal(err)
	}
	r := &store.Round{UserID: user.ID, Season: 1, Epic: "GOLD", Status: "decided", Labels: map[string]string{}}
	if err := st.SaveRound(ctx, r); err != nil {
		t.Fatal(err)
	}
	for _, d := range []store.AgentDecision{
		{Agent: "openai:discovery", Team: "openai", Role: "discovery", Output: map[string]any{"action": "BUY"}},
		{Agent: "openai:confirmation", Team: "openai", Role: "confirmation", Output: map[string]any{"verdict": "WAIT"}},
	} {
		d.UserID, d.CandidateID, d.Provider, d.Model, d.Effort, d.Status = user.ID, r.ID, "openai", "gpt-6.3-astra", "medium", "ok"
		if err := st.SaveDecision(ctx, &d); err != nil {
			t.Fatal(err)
		}
	}
	lost := -1.0
	props := []*store.Proposal{
		{RoundID: r.ID, Team: "openai", Kind: store.KindTeam, Action: "BUY", PaperStatus: "missed"},
		{RoundID: r.ID, Team: "openai", Kind: store.KindEnterNow, Action: "BUY", PaperStatus: "closed", R: &lost},
	}
	e := &Engine{Store: st}
	var c *RoleStats
	for _, rs := range e.roleStats(ctx, user.ID, Season{Number: 1}, props) {
		if rs.Role == "confirmation" && rs.Team == "openai" {
			c = &rs
		}
	}
	if c == nil || c.Waits != 1 || c.WaitPairs != 1 || c.WaitValueR != 1 {
		t.Fatalf("confirmation: %+v", c)
	}
}
