package auto

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/EfraHdz-git/tradingbud/internal/ai"
	"github.com/EfraHdz-git/tradingbud/internal/store"
)

// A season ends at its round limit: no new rounds, then the review and the
// planner run one step per pass, and only the owner's approval starts the
// next season with the proposed lineup (invalid teams dropped, the teams
// that left kept as managers of their open trades).
func TestSeasonEndsEvaluatesAndWaitsForApproval(t *testing.T) {
	ctx := context.Background()
	x, eb := newExec(t)
	st := x.Store
	code, _ := st.CreateInvite(ctx, "", "owner", "", time.Hour, 1)
	user, err := st.RedeemInvite(ctx, code, "", "Owner")
	if err != nil {
		t.Fatal(err)
	}
	b := &seasonBroker{execBroker: *eb}
	pub := &pubs{}
	ap := &fakeApprover{}
	e := &Engine{Store: st, Brokers: oneBroker{b}, Pub: pub, Approve: ap,
		AI: ai.NewGateway(&scripted{name: "google"}, &scripted{name: "openai"}, &scripted{name: "anthropic"}), Exec: x}
	l := loadLineup(ctx, st, user.ID)
	s := Season{Number: 1, StartedAt: time.Now().UTC().Add(-time.Hour), Seed: "gemini", MaxRounds: 2}
	if err := st.PutSetting(ctx, user.ID, "autopilot_state", State{Mode: ModePaper}); err != nil {
		t.Fatal(err)
	}
	if err := st.PutSetting(ctx, user.ID, "autopilot_season", s); err != nil {
		t.Fatal(err)
	}
	if left, why, _ := e.seasonGate(ctx, user.ID, l); left != 2 || why != "" {
		t.Fatalf("an empty season has 2 rounds left, got %d %q", left, why)
	}
	for i := 0; i < 2; i++ {
		if err := st.SaveRound(ctx, &store.Round{UserID: user.ID, Season: 1, Epic: "GOLD", Status: "decided", Labels: map[string]string{}}); err != nil {
			t.Fatal(err)
		}
	}
	// Pass 1: the season ends and the review runs.
	if _, why, _ := e.seasonGate(ctx, user.ID, l); !strings.Contains(why, "evaluation in progress") {
		t.Fatalf("pass 1: %q", why)
	}
	if _, err := e.RunHit(ctx, Hit{Epic: "GOLD"}); err == nil || !strings.Contains(err.Error(), "has ended") {
		t.Fatalf("no round may start after the season ended, got %v", err)
	}
	p := e.loadPlan(ctx, user.ID, 1)
	if p.ReviewID == "" || len(p.Review) == 0 || len(p.Plan) != 0 {
		t.Fatalf("pass 1 runs the review only: %+v", p)
	}
	// Pass 2: the planner; the invalid team is rejected.
	if _, why, _ := e.seasonGate(ctx, user.ID, l); !strings.Contains(why, "waiting for your approval") {
		t.Fatalf("pass 2: %q", why)
	}
	p = e.loadPlan(ctx, user.ID, 1)
	if len(p.Teams) != 2 || p.Teams[0].Name != "mixed-1" || p.Teams[0].Confirmation.Provider != "anthropic" ||
		len(p.Rejected) != 1 || !strings.Contains(p.Rejected[0], "gemini-9") || len(p.Committees) != 1 {
		t.Fatalf("plan: %+v", p)
	}
	// The openai team kept its route, so it keeps the route's fallback.
	if p.Teams[1].Confirmation.Fallback != nil {
		t.Fatalf("gpt-6.2-sol@medium had no fallback in the lineup: %+v", p.Teams[1].Confirmation)
	}
	// The owner approves the proposed lineup with the passkey.
	if _, err := e.RequestNewSeason(ctx, user.ID, "proposed"); err != nil || ap.action != NewSeasonAction {
		t.Fatalf("request: %v %q", err, ap.action)
	}
	msg, err := e.ApproveNewSeason(ctx, user.ID, json.RawMessage(ap.data))
	if err != nil {
		t.Fatal(err)
	}
	var next Season
	_, _ = st.Setting(ctx, user.ID, "autopilot_season", &next)
	if next.Number != 2 || next.Phase != "" || next.Rounds() != SeasonRounds {
		t.Fatalf("season 2: %+v (%s)", next, msg)
	}
	nl := loadLineup(ctx, st, user.ID)
	var retired []string
	for _, t := range nl.Retired {
		retired = append(retired, t.Name)
	}
	if len(nl.Teams) != 2 || nl.Teams[0].Name != "mixed-1" || strings.Join(retired, ",") != "gemini,anthropic" {
		t.Fatalf("lineup: teams %s, retired %v", teamNames(nl.Teams), retired)
	}
	if _, err := e.ApproveNewSeason(ctx, user.ID, json.RawMessage(ap.data)); err == nil {
		t.Fatal("an approval must not start a season twice")
	}
	if left, why, _ := e.seasonGate(ctx, user.ID, nl); left != SeasonRounds || why != "" {
		t.Fatalf("season 2 plays: %d %q", left, why)
	}
}
