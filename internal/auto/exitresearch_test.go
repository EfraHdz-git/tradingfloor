package auto

import (
	"context"
	"encoding/json"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/EfraHdz-git/tradingbud/internal/ai"
	"github.com/EfraHdz-git/tradingbud/internal/capital"
	"github.com/EfraHdz-git/tradingbud/internal/store"
)

func near(a, b float64) bool { return math.Abs(a-b) < 1e-6 }

func variantOf(t *testing.T, ps []*store.Proposal, name string) *store.Proposal {
	t.Helper()
	for _, p := range ps {
		var d struct {
			Variant string `json:"variant"`
		}
		_ = json.Unmarshal(p.Detail, &d)
		if d.Variant == name {
			return p
		}
	}
	return nil
}

// The rule's exit variants: wider stops, a stop beyond the swing (skipped
// on the wrong side or too far), and an 8-hour hold; same entry, paper only.
func TestExitVariantLevels(t *testing.T) {
	rule := &store.Proposal{Team: BaselineRule, Kind: store.KindRule, Action: "BUY", EntryMin: 99, EntryMax: 101, Stop: 98,
		Target: 103, MaxHoldMin: 240, Thesis: "Breakout"}
	v := &marketView{ATRH: 2, SwingLo: 97, SwingHi: 105}
	vs := exitVariants(rule, v)
	if len(vs) != 4 {
		t.Fatalf("want 4 variants, got %d", len(vs))
	}
	for _, x := range vs {
		if x.Kind != store.KindExitVariant || x.Team != BaselineRule || x.EntryMin != 99 || x.EntryMax != 101 || x.Winner {
			t.Fatalf("variant %+v", x)
		}
	}
	if a := variantOf(t, vs, "stop_1_5atr"); !near(a.Stop, 97) || !near(a.Target, 104.5) {
		t.Fatalf("1.5 ATR: %v %v", a.Stop, a.Target)
	}
	if a := variantOf(t, vs, "stop_2atr"); !near(a.Stop, 96) || !near(a.Target, 106) {
		t.Fatalf("2 ATR: %v %v", a.Stop, a.Target)
	}
	// swing low 97 - 0.1 ATR = 96.8; distance 3.2; target 100 + 4.8
	if a := variantOf(t, vs, "stop_beyond_swing"); a == nil || !near(a.Stop, 96.8) || !near(a.Target, 104.8) {
		t.Fatalf("beyond the swing: %+v", a)
	}
	if a := variantOf(t, vs, "hold_8h"); a.MaxHoldMin != 480 || a.Stop != 98 || a.Target != 103 {
		t.Fatalf("8h: %+v", a)
	}
	v.SwingLo = 101 // above the entry: wrong side
	if a := variantOf(t, exitVariants(rule, v), "stop_beyond_swing"); a != nil {
		t.Fatal("a swing on the wrong side is skipped")
	}
	v.SwingLo = 93 // 3.5 ATR away
	if a := variantOf(t, exitVariants(rule, v), "stop_beyond_swing"); a != nil {
		t.Fatal("a swing more than 3 ATR away is skipped")
	}
}

// Every paper check records the trade's best and worst point in R.
func TestPaperRecordsExcursions(t *testing.T) {
	opened := time.Date(2026, 12, 30, 15, 0, 0, 0, time.UTC)
	p := &store.Proposal{Action: "BUY", Entry: 100, Stop: 98, InitStop: 98, Target: 103, CreatedAt: opened}
	cs := []capital.Candle{
		{Time: opened, Open: 100, High: 101.5, Low: 99, Close: 100.5},
		{Time: opened.Add(time.Minute), Open: 100.5, High: 100.8, Low: 99.6, Close: 100},
	}
	if stepPaper(p, cs, 0, nil, opened.Add(5*time.Minute)) {
		t.Fatal("not closed")
	}
	var d struct {
		MFE float64 `json:"mfe_r"`
		MAE float64 `json:"mae_r"`
	}
	_ = json.Unmarshal(p.Detail, &d)
	if !near(d.MFE, 0.75) || !near(d.MAE, -0.5) {
		t.Fatalf("excursions %+v", d)
	}
}

// The guardian is asked once near its time limit and once near its stop.
func TestGuardianTriggers(t *testing.T) {
	now := time.Date(2026, 12, 30, 15, 0, 0, 0, time.UTC)
	until := now.Add(50 * time.Minute) // 190 of 240 minutes used
	p := &store.Proposal{Action: "BUY", Entry: 100, Stop: 98, Target: 103, MaxHoldMin: 240, HoldUntil: &until}
	if k, _ := guardTrigger(p, 100.5, now); k != "guard:time" {
		t.Fatalf("time trigger: %q", k)
	}
	p.Triggers = "guard:time"
	if k, _ := guardTrigger(p, 100.5, now); k != "" {
		t.Fatalf("asked once: %q", k)
	}
	if k, _ := guardTrigger(p, 98.4, now); k != "guard:stop" { // 0.4 of a 2-point stop distance away
		t.Fatalf("stop trigger: %q", k)
	}
	p.Triggers = "guard:time,guard:stop"
	if k, _ := guardTrigger(p, 98.4, now); k != "" {
		t.Fatalf("stop asked once: %q", k)
	}
}

// The guardian's decisions stay within bounds: one extension, one widening
// of at most half an hourly ATR, never closer.
func TestGuardianBounds(t *testing.T) {
	now := time.Date(2026, 12, 30, 15, 0, 0, 0, time.UTC)
	until := now.Add(time.Hour)
	p := &store.Proposal{Action: "BUY", Entry: 100, Stop: 98, InitStop: 98, Target: 103, MaxHoldMin: 240, HoldUntil: &until}
	if note := applyGuardian(p, guardianDecision{Action: "WIDEN_STOP", NewStop: 98.5}, 2, 98.6, now); note != "" || p.Stop != 98 {
		t.Fatalf("closer is refused: %q %v", note, p.Stop)
	}
	if note := applyGuardian(p, guardianDecision{Action: "WIDEN_STOP", NewStop: 95}, 2, 98.6, now); note == "" || !near(p.Stop, 97) {
		t.Fatalf("widened by at most 0.5 ATR (to 97): %q %v", note, p.Stop)
	}
	if note := applyGuardian(p, guardianDecision{Action: "WIDEN_STOP", NewStop: 96.5}, 2, 98.6, now); note != "" || !near(p.Stop, 97) {
		t.Fatalf("widened once: %q %v", note, p.Stop)
	}
	if note := applyGuardian(p, guardianDecision{Action: "EXTEND_TIME"}, 2, 98.6, now); note == "" || !p.HoldUntil.Equal(until.Add(4*time.Hour)) {
		t.Fatalf("extended by the original hold: %q %v", note, p.HoldUntil)
	}
	if note := applyGuardian(p, guardianDecision{Action: "EXTEND_TIME"}, 2, 98.6, now); note != "" {
		t.Fatalf("extended once: %q", note)
	}
	if note := applyGuardian(p, guardianDecision{Action: "CLOSE"}, 2, 98.6, now); note == "" || p.PaperStatus != "closed" ||
		p.ExitReason != "closed by guardian" {
		t.Fatalf("close: %q %+v", note, p)
	}
}

// In rule-only mode the shadow copy is managed by the guardian, asked near
// its time limit, and its extension is scored as extended_time.
func TestGuardianManagesTheShadowCopy(t *testing.T) {
	ctx := context.Background()
	x, eb := newExec(t)
	st := x.Store
	code, _ := st.CreateInvite(ctx, "", "owner", "", time.Hour, 1)
	user, _ := st.RedeemInvite(ctx, code, "", "Owner")
	b := &seasonBroker{execBroker: *eb}
	e := &Engine{Store: st, Brokers: oneBroker{b}, Pub: &pubs{},
		AI: ai.NewGateway(&scripted{name: "google"}, &scripted{name: "openai"}, &scripted{name: "anthropic"}), Exec: x}
	l := DefaultLineup()
	l.Structure = 3
	l.ShadowManager = ai.Route{Provider: "anthropic", Model: "claude-sonnet-5-5"}
	now := time.Now().UTC()
	until := now.Add(20 * time.Minute) // 220 of 240 minutes used
	r := &store.Round{UserID: user.ID, Season: 1, Epic: "GOLD", Status: "decided", WinnerTeam: BaselineRule, Labels: map[string]string{}}
	if err := st.SaveRound(ctx, r); err != nil {
		t.Fatal(err)
	}
	c := &store.Proposal{UserID: user.ID, RoundID: r.ID, Team: BaselineRule, Kind: store.KindRuleManaged, Epic: "GOLD", Action: "BUY",
		Entry: 2640, Stop: 2600, InitStop: 2600, Target: 2700, MaxHoldMin: 240, HoldUntil: &until, PaperStatus: "open", Valid: true}
	setDetail(c, "study_team", ShadowTeam)
	setDetail(c, "shadow", true)
	if err := st.SaveProposal(ctx, c); err != nil {
		t.Fatal(err)
	}
	n, _, errs := e.Manage(ctx, user.ID, b, l)
	if n != 1 || len(errs) != 0 {
		t.Fatalf("managed %d errs %v", n, errs)
	}
	got, _ := st.Proposals(ctx, store.ProposalFilter{UserID: user.ID, Kind: store.KindRuleManaged})
	if len(got) != 1 || !strings.Contains(got[0].Triggers, "guard:time") || got[0].HoldUntil == nil ||
		!got[0].HoldUntil.After(until.Add(3*time.Hour)) {
		t.Fatalf("guardian copy: %+v", got)
	}
	decs, _ := st.Decisions(ctx, user.ID, time.Time{}, 10)
	if len(decs) != 1 || decs[0].Role != "rule_manager" || decs[0].Team != ShadowTeam {
		t.Fatalf("one guardian call recorded: %+v", decs)
	}
	// Asked again only on the other trigger: a second pass makes no call.
	if n, _, _ := e.Manage(ctx, user.ID, b, l); n != 0 {
		t.Fatalf("second pass asked again: %d", n)
	}
}

// The owner's interventions: live result minus the untouched paper trade.
func TestOwnerInterventions(t *testing.T) {
	ctx := context.Background()
	x, _ := newExec(t)
	st := x.Store
	code, _ := st.CreateInvite(ctx, "", "owner", "", time.Hour, 1)
	user, _ := st.RedeemInvite(ctx, code, "", "Owner")
	e := &Engine{Store: st}
	_ = st.PutSetting(ctx, user.ID, "autopilot_season", Season{Number: 2, StartedAt: time.Now().Add(-24 * time.Hour)})
	paperClose := time.Now().UTC().Add(-3 * time.Hour)
	liveClose := paperClose.Add(2 * time.Hour) // the owner gave it room
	liveR, paperR := 0.8, -1.0
	r := &store.Round{UserID: user.ID, Season: 2, Epic: "SILVER", Status: "decided", WinnerTeam: BaselineRule, LiveStatus: "closed",
		LiveDealID: "D1", LiveR: &liveR, LiveClosedAt: &liveClose, Labels: map[string]string{}}
	if err := st.SaveRound(ctx, r); err != nil {
		t.Fatal(err)
	}
	p := &store.Proposal{UserID: user.ID, RoundID: r.ID, Season: 2, Team: BaselineRule, Kind: store.KindRule, Epic: "SILVER", Action: "SELL",
		Winner: true, Valid: true, PaperStatus: "closed", R: &paperR, ClosedAt: &paperClose}
	if err := st.SaveProposal(ctx, p); err != nil {
		t.Fatal(err)
	}
	got, err := e.OwnerInterventions(ctx, user.ID)
	if err != nil || got.Rounds != 1 || !near(got.Value, 1.8) || got.Helped != 1 || len(got.Recent) != 1 || got.Recent[0].Epic != "SILVER" {
		t.Fatalf("interventions %+v %v", got, err)
	}
}
