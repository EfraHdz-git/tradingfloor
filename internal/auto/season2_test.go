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

// Season 2: ChatGPT's setup never enters a round; when its price is in the
// range it trades directly at ChatGPT's own size, and its record is not a
// round of the season.
func TestSeason2ChatGPTTradesDirectlyAtItsOwnSize(t *testing.T) {
	ctx := context.Background()
	x, eb := newExec(t)
	st := x.Store
	code, _ := st.CreateInvite(ctx, "", "owner", "", time.Hour, 1)
	user, _ := st.RedeemInvite(ctx, code, "", "Owner")
	b := &seasonBroker{execBroker: *eb}
	e := &Engine{Store: st, Brokers: oneBroker{b}, AI: ai.NewGateway(&scripted{name: "google"}, &scripted{name: "openai"},
		&scripted{name: "anthropic"}), Exec: x, Pub: &pubs{}}
	base := time.Date(2026, 12, 29, 15, 0, 0, 0, time.UTC)
	e.Now = func() time.Time { return base }
	l := DefaultLineup()
	l.Structure = 2
	_ = st.PutSetting(ctx, user.ID, "autopilot_lineup", l)
	_ = st.PutSetting(ctx, user.ID, "autopilot_state", State{Mode: ModeLive})
	_ = st.PutSetting(ctx, user.ID, "autopilot_policy", testPolicy())
	season := Season{Number: 2, StartedAt: base.Add(-time.Hour)}
	_ = st.PutSetting(ctx, user.ID, "autopilot_season", season)
	c, err := e.ProposeTrade(ctx, user.ID, ProposalInput{Epic: "GOLD", Direction: "BUY", EntryMin: 2640, EntryMax: 2642,
		Stop: 2630, Target: 2670, Rationale: "pullback", Size: 0.5})
	if err != nil {
		t.Fatal(err)
	}
	if q := e.takeQueue(ctx, user.ID); len(q) != 0 {
		t.Fatalf("season 2 queues no round for ChatGPT: %+v", q)
	}
	// Out of range: it waits.
	b.quotes["GOLD"].Bid, b.quotes["GOLD"].Offer = 2649.5, 2650
	if rep := e.ProcessCandidates(ctx); rep.Executed != 0 || b.opens != 0 {
		t.Fatalf("out of range: %+v opens %d", rep, b.opens)
	}
	// In range: the order goes out at ChatGPT's size, no AI call.
	b.quotes["GOLD"].Bid, b.quotes["GOLD"].Offer = 2641, 2641.3
	b.markets["GOLD"].Bid, b.markets["GOLD"].Offer = 2641, 2641.3
	e.Now = func() time.Time { return base.Add(2 * time.Minute) }
	rep := e.ProcessCandidates(ctx)
	if rep.Executed != 1 || b.opens != 1 || b.lastOrder.Size != 0.5 {
		t.Fatalf("direct order: %+v opens %d size %v", rep, b.opens, b.lastOrder.Size)
	}
	c, _ = st.Candidate(ctx, c.ID)
	r, _ := st.Round(ctx, c.RoundID)
	if c.Status != CandOpen || r.Trigger != TriggerChatGPTDirect || r.WinnerTeam != ChatGPTTeam || r.LiveStatus != "open" {
		t.Fatalf("candidate %s %q round %+v", c.Status, c.LastReason, r)
	}
	if n, _ := e.seasonRounds(ctx, user.ID, season); n != 0 {
		t.Fatalf("a ChatGPT trade is not a round of the season, got %d", n)
	}
	decs, _ := st.Decisions(ctx, user.ID, time.Time{}, 100)
	if len(decs) != 0 {
		t.Fatalf("no AI call for a direct ChatGPT trade, got %d", len(decs))
	}
}
