package auto

import (
	"context"
	"testing"
	"time"

	"github.com/EfraHdz-git/tradingbud/internal/store"
)

// Spend goes to live or paper by the round each call belonged to; calls
// outside a round are counted on their own.
func TestSeasonSummarySplitsSpend(t *testing.T) {
	ctx := context.Background()
	x, _ := newExec(t)
	st := x.Store
	code, _ := st.CreateInvite(ctx, "", "owner", "", time.Hour, 1)
	user, err := st.RedeemInvite(ctx, code, "", "Owner")
	if err != nil {
		t.Fatal(err)
	}
	live := &store.Round{UserID: user.ID, Epic: "GOLD", Status: "done", LiveStatus: "open", LiveDealID: "d1", Labels: map[string]string{}}
	paper := &store.Round{UserID: user.ID, Epic: "US100", Status: "running", Labels: map[string]string{}}
	for _, r := range []*store.Round{live, paper} {
		if err := st.SaveRound(ctx, r); err != nil {
			t.Fatal(err)
		}
	}
	for _, d := range []store.AgentDecision{
		{CandidateID: live.ID, Agent: "gemini:discovery", CostUSD: 1},
		{CandidateID: live.ID, Agent: "gemini:manager", CostUSD: 0.5},
		{CandidateID: paper.ID, Agent: "openai:discovery", CostUSD: 2},
		{Agent: "scout", CostUSD: 4},
	} {
		d.UserID, d.Provider, d.Model, d.Status = user.ID, "openai", "m", "ok"
		if err := st.SaveDecision(ctx, &d); err != nil {
			t.Fatal(err)
		}
	}
	e := &Engine{Store: st}
	s, err := e.SeasonSummary(ctx, user.ID)
	if err != nil {
		t.Fatal(err)
	}
	if s.Rounds != 2 || s.LiveRounds != 1 || s.RoundsRunning != 1 {
		t.Fatalf("rounds: %+v", s)
	}
	if s.LiveUSD != 1.5 || s.PaperUSD != 2 || s.OtherUSD != 4 || s.TotalUSD != 7.5 {
		t.Fatalf("spend: %+v", s)
	}
	var o SpendSplit
	for _, m := range s.Month {
		if m.Provider == "openai" {
			o = m
		}
	}
	if len(s.Month) != 3 || o.LiveUSD != 1.5 || o.PaperUSD != 2 || o.OtherUSD != 4 {
		t.Fatalf("month: %+v", s.Month)
	}
}
