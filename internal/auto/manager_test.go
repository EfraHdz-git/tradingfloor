package auto

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/EfraHdz-git/tradingbud/internal/capital"
	"github.com/EfraHdz-git/tradingbud/internal/store"
)

func TestManagerPacingAndStopRule(t *testing.T) {
	now := time.Date(2026, 12, 22, 15, 0, 0, 0, time.UTC) // a Tuesday afternoon: no funding cutoff crossed
	p := &store.Proposal{Action: "BUY", Epic: "GOLD", Entry: 2650, Stop: 2640, InitStop: 2640, Target: 2670,
		CreatedAt: now.Add(-10 * time.Minute), Winner: true}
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
		t.Fatal("an hour without review: due for a live position")
	}
	paperOnly := *p
	paperOnly.Winner = false
	if reviewDue(&paperOnly, progress(&paperOnly, 2652), now) {
		t.Fatal("paper-only positions aren't reviewed hourly")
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

func TestGroundingFlagsInventedPrices(t *testing.T) {
	snap := "Now: bid 2649.7, offer 2650. Hourly last swing high 2661.4, last swing low 2631.2. RSI14 61."
	d := discovery{Thesis: "Rejection at 2661 after testing 2661.4; RSI 61", Invalidation: "close below 2631.2",
		Evidence: []string{"broke 2655.9 resistance"}}
	g := grounding(d, snap, 2650)
	if g.PriceClaims != 4 || g.Unverified != 1 || g.Values[0] != 2655.9 {
		t.Fatalf("%+v", g)
	}
}

func TestManagerEventTriggers(t *testing.T) {
	e := &Engine{}
	now := time.Date(2026, 12, 22, 15, 0, 0, 0, time.UTC)
	p := &store.Proposal{Action: "BUY", Epic: "GOLD", Entry: 2650, Stop: 2640, InitStop: 2640, Target: 2670, InitTarget: 2670}

	// Giveback: peaked at 60% of the way, now back to 30%.
	p.PeakProgress = 0.6
	k, why := e.eventTrigger(context.Background(), p, nil, 0.3, now)
	if k != "giveback:0.6" || !strings.Contains(why, "giveback") {
		t.Fatalf("giveback: %q %q", k, why)
	}
	p.Triggers = k
	if k, _ := e.eventTrigger(context.Background(), p, nil, 0.3, now); k != "" {
		t.Fatalf("a trigger is reviewed once, got %q", k)
	}

	// Structure break against a long, and a volatility shock.
	v := &marketView{Bid: 2644, Offer: 2644.3, SwingLo: 2645, ATR15: 2, LastRange: 1}
	if k, _ := e.eventTrigger(context.Background(), p, v, 0.1, now); k != "structure:2645" {
		t.Fatalf("structure: %q", k)
	}
	p.Triggers += ",structure:2645"
	v.LastRange = 6
	if k, _ := e.eventTrigger(context.Background(), p, v, 0.1, now); k != "volatility:2026122215" {
		t.Fatalf("volatility: %q", k)
	}

	// Milestones keep measuring against the original target after a TP change.
	p.Target = 2700
	if prog := progress(p, 2660); prog != 0.5 {
		t.Fatalf("progress %v want 0.5 of the original target", prog)
	}
	m := &capital.MarketRules{Bid: 2660, Offer: 2660.3, MinStopDistance: 1}
	if err := checkTarget(p, m, 2660.5, 2660); err == nil {
		t.Fatal("a target inside the minimum distance must be refused")
	}
	if err := checkTarget(p, m, 2690, 2660); err != nil {
		t.Fatalf("extending the target must pass: %v", err)
	}
}
