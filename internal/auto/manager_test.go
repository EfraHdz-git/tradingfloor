package auto

import (
	"testing"
	"time"

	"github.com/EfraHdz-git/tradingbud/internal/capital"
	"github.com/EfraHdz-git/tradingbud/internal/store"
)

func TestManagerPacingAndStopRule(t *testing.T) {
	now := time.Now()
	p := &store.Proposal{Action: "BUY", Epic: "GOLD", Entry: 2650, Stop: 2640, InitStop: 2640, Target: 2670,
		CreatedAt: now.Add(-10 * time.Minute)}
	if reviewDue(p, progress(p, 2655), now) {
		t.Fatal("25% of the way, 10 minutes in: not due")
	}
	if !reviewDue(p, progress(p, 2661), now) {
		t.Fatal("55% of the way: the 50% milestone is due")
	}
	p.Milestone = 1
	if reviewDue(p, progress(p, 2662), now) {
		t.Fatal("milestone 50% already reviewed")
	}
	p.CreatedAt = now.Add(-61 * time.Minute)
	if !reviewDue(p, progress(p, 2652), now) {
		t.Fatal("an hour without review: due")
	}
	m := &capital.MarketRules{Bid: 2660, Offer: 2660.3, MinStopDistance: 1}
	if err := checkStop(p, m, 2635, 2660); err == nil {
		t.Fatal("widening the stop must be refused")
	}
	if err := checkStop(p, m, 2659.5, 2660); err == nil {
		t.Fatal("a stop inside the minimum distance must be refused")
	}
	if err := checkStop(p, m, 2650, 2660); err != nil {
		t.Fatalf("breakeven stop must pass: %v", err)
	}
	// R stays measured against the initial stop after a move.
	p.Stop = 2650
	closePaper(p, 2670, "target hit", now)
	if p.R == nil || *p.R != 2 {
		t.Fatalf("R %v want 2", p.R)
	}
}
