package auto

import (
	"context"
	"testing"
	"time"

	"github.com/EfraHdz-git/tradingbud/internal/ai"
	"github.com/EfraHdz-git/tradingbud/internal/store"
)

// Season 2: a team that says NONE still proposes its setup, the starting
// champion's confirmed idea goes live, and no judge, committee, evaluator or
// rule-study call is made.
func TestSeason2ChampionLeadsWithoutJudgesOrCommittee(t *testing.T) {
	ctx := context.Background()
	x, eb := newExec(t)
	st := x.Store
	code, _ := st.CreateInvite(ctx, "", "owner", "", time.Hour, 1)
	user, err := st.RedeemInvite(ctx, code, "", "Owner")
	if err != nil {
		t.Fatal(err)
	}
	b := &seasonBroker{execBroker: *eb}
	e := &Engine{Store: st, Brokers: oneBroker{b}, Pub: &pubs{},
		AI: ai.NewGateway(&scripted{name: "google"}, &scripted{name: "openai"}, &scripted{name: "anthropic"}), Exec: x}
	lineup := DefaultLineup()
	lineup.Structure = 2
	if err := st.PutSetting(ctx, user.ID, "autopilot_lineup", lineup); err != nil {
		t.Fatal(err)
	}
	season := Season{Number: 2, StartedAt: time.Now().Add(-time.Hour), Seed: "openai", StartChampion: "anthropic"}
	r, err := e.RunRound(ctx, user.ID, b, testPolicy(), State{Mode: ModeLive}, lineup, season,
		Hit{Epic: "GOLD", Reason: "testing", Trigger: "screener"})
	if err != nil {
		t.Fatal(err)
	}
	if r.WinnerTeam != "anthropic" || r.LiveStatus != "open" {
		t.Fatalf("the starting champion's idea goes live: winner %q live %s %q", r.WinnerTeam, r.LiveStatus, r.LiveNote)
	}
	props, _ := st.Proposals(ctx, store.ProposalFilter{RoundID: r.ID, Kind: store.KindTeam})
	for _, p := range props {
		if p.Team == "anthropic" && (p.Action != "BUY" || !p.Winner) {
			t.Fatalf("anthropic's NONE goes on with its setup: %+v", p)
		}
	}
	decs, _ := st.Decisions(ctx, user.ID, time.Time{}, 1000)
	for _, d := range decs {
		switch d.Role {
		case "judge", "committee", "evaluator", "rule_check":
			t.Fatalf("season 2 makes no %s call", d.Role)
		}
	}
}

func TestStartChampionFromTheSeasonsEvidence(t *testing.T) {
	teams := []Team{{Name: "gemini", Discovery: ai.Route{Provider: "google", Model: "gemini-3.5-flash"}},
		{Name: "anthropic", Discovery: ai.Route{Provider: "anthropic", Model: "claude-opus-5-5"}}}
	roles := []RoleStats{
		{Role: "discovery", Team: "gemini", Provider: "google", Model: "gemini-3.5-flash", IdeasSettled: 68, IdeasR: -12.5, ForcedSettled: 67, ForcedR: 4},
		{Role: "discovery", Team: "anthropic", Provider: "anthropic", Model: "claude-opus-5-5", ForcedSettled: 133, ForcedR: 7.5},
	}
	if c := startChampion(teams, roles); c != "anthropic" {
		t.Fatalf("start champion %q", c)
	}
	roles[1].ForcedR = -1
	if c := startChampion(teams, roles); c != "" {
		t.Fatalf("no team made money: %q", c)
	}
}
