package auto

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/EfraHdz-git/tradingbud/internal/ai"
	"github.com/EfraHdz-git/tradingbud/internal/brokers"
	"github.com/EfraHdz-git/tradingbud/internal/capital"
	"github.com/EfraHdz-git/tradingbud/internal/events"
	"github.com/EfraHdz-git/tradingbud/internal/store"
	"github.com/EfraHdz-git/tradingbud/internal/trading"
)

// seasonBroker adds candles and history to the execution fake.
type seasonBroker struct {
	execBroker
	minute  []capital.Candle
	updates []float64
	byRes   map[string][]capital.Candle // fixed candles per resolution (entry-order tests)
}

func (b *seasonBroker) Candles(ctx context.Context, epic, res string, n int) ([]capital.Candle, error) {
	if res == "MINUTE" {
		return b.minute, nil
	}
	if cs, ok := b.byRes[res]; ok {
		return cs, nil
	}
	step := capital.Resolutions[res]
	start := time.Now().Add(-time.Duration(n) * step)
	out := make([]capital.Candle, n)
	for i := range out {
		px := 2600 + float64(i)
		out[i] = capital.Candle{Time: start.Add(time.Duration(i) * step), Open: px, High: px + 3, Low: px - 3, Close: px + 1}
	}
	return out, nil
}
func (b *seasonBroker) Transactions(ctx context.Context, from, to time.Time) ([]capital.Transaction, error) {
	return nil, nil
}

type oneBroker struct{ b brokers.Client }

func (o oneBroker) For(ctx context.Context, uid string) (brokers.Client, error) { return o.b, nil }

type pubs struct {
	mu  sync.Mutex
	ups []events.Update
}

func (p *pubs) Publish(ctx context.Context, uid string, u events.Update) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.ups = append(p.ups, u)
	return 1
}

// scripted plays every role for one provider and records what it was shown.
type scripted struct {
	name    string
	mu      sync.Mutex
	prompts []string
}

var labelRe = regexp.MustCompile(`Proposal ([A-D]): (BUY|SELL)`)

func (s *scripted) Name() string { return s.name }
func (s *scripted) Generate(ctx context.Context, model, effort string, req ai.Request) (json.RawMessage, ai.Usage, error) {
	s.mu.Lock()
	s.prompts = append(s.prompts, req.Prompt)
	s.mu.Unlock()
	u := ai.Usage{In: 5000, Out: 800}
	switch req.System {
	case discoverySystem, discoverySystemV2:
		switch s.name {
		case "google":
			return json.RawMessage(`{"action":"BUY","entry_min":2649,"entry_max":2651,"stop":2640,"target":2670,"max_hold_minutes":120,
				"confidence":0.6,"thesis":"Gemini sees a breakout above the swing high","invalidation":"back below 2640","evidence":["swing"]}`), u, nil
		case "openai":
			return json.RawMessage(`{"action":"SELL","entry_min":2649,"entry_max":2650,"stop":2660,"target":2630,"max_hold_minutes":60,
				"confidence":0.5,"thesis":"overextended","invalidation":"above 2660","evidence":["rsi"]}`), u, nil
		}
		return json.RawMessage(`{"action":"NONE","entry_min":0,"entry_max":0,"stop":0,"target":0,"max_hold_minutes":0,
			"confidence":0.3,"thesis":"no edge","invalidation":"","evidence":[],
			"forced_setup":{"action":"BUY","entry_min":2649,"entry_max":2651,"stop":2641,"target":2668,"max_hold_minutes":90,"thesis":"forced long at the swing"}}`), u, nil
	case confirmationSystem:
		return json.RawMessage(`{"verdict":"CONFIRM","entry_min":0,"entry_max":0,"stop":0,"target":0,"max_hold_minutes":0,"confidence":0.6,"reason":"ok"}`), u, nil
	case judgeSystem:
		var sc []string
		for _, m := range labelRe.FindAllStringSubmatch(req.Prompt, -1) {
			g := 5
			if m[2] == "BUY" {
				g = 8
			}
			b, _ := json.Marshal(map[string]any{"label": m[1], "groundedness": g, "logic": g, "risk_discipline": g, "consistency": g, "comment": "x"})
			sc = append(sc, string(b))
		}
		return json.RawMessage(`{"scores":[` + strings.Join(sc, ",") + `]}`), u, nil
	case managerSystem:
		return json.RawMessage(`{"action":"MODIFY_PROTECTION","new_stop":2650,"new_target":0,"reason":"lock in breakeven above the broken swing"}`), u, nil
	case evaluationSystem:
		return json.RawMessage(`{"groundedness":4,"instruction_following":5,"decision_correctness":4,"risk_compliance":4,
			"no_hallucination":5,"explanation":"grounded"}`), u, nil
	case reviewSystem:
		return json.RawMessage(`{"summary":"gemini's breakout beat the short","findings":[],"recommendations":[{"action":"keep",
			"team":"gemini","role":"discovery","detail":"","expected_effect":"","confidence":"low"}],"teams":[],
			"sample_size_warning":"one round"}`), u, nil
	case plannerSystem:
		// one mixed team, one kept team, one with a model that doesn't exist
		return json.RawMessage(`{"summary":"mix gemini discovery with claude confirmation","evidence_quality":"low",
			"teams":[{"name":"mixed-1","discovery":{"provider":"google","model":"gemini-3.5-flash","effort":"low"},
				"confirmation":{"provider":"anthropic","model":"claude-sonnet-5-5","effort":"medium"},
				"judge":{"provider":"anthropic","model":"claude-haiku-5-5","effort":"low"},
				"manager":{"provider":"google","model":"gemini-3.5-flash","effort":"low"},"rationale":"best per role"},
			{"name":"openai","discovery":{"provider":"openai","model":"gpt-6.2-sol","effort":"low"},
				"confirmation":{"provider":"openai","model":"gpt-6.2-sol","effort":"medium"},
				"judge":{"provider":"openai","model":"gpt-6-luna","effort":"low"},
				"manager":{"provider":"openai","model":"gpt-6.2-sol","effort":"low"},"rationale":"unchanged"},
			{"name":"bad","discovery":{"provider":"google","model":"gemini-9","effort":"low"},
				"confirmation":{"provider":"google","model":"gemini-3.5-flash","effort":"low"},
				"judge":{"provider":"google","model":"gemini-3.5-flash","effort":"low"},
				"manager":{"provider":"google","model":"gemini-3.5-flash","effort":"low"},"rationale":"x"}],
			"committees":[{"provider":"anthropic","model":"claude-sonnet-5-5","effort":"medium"}],
			"dropped":[{"team":"anthropic","reason":"no trades"}],"tests_next_season":["confirmer swap"],
			"sample_size_warning":"one round"}`), u, nil
	case guardianSystem:
		return json.RawMessage(`{"action":"EXTEND_TIME","new_stop":0,"reason":"hourly trend still supports it"}`), u, nil
	case candidateSystem:
		return json.RawMessage(`{"decision":"CONFIRM","retry_after_minutes":0,"entry_min":0,"entry_max":0,"stop":0,"target":0,
			"confidence":0.6,"reason":"pullback held"}`), u, nil
	case committeeSystem:
		win := "NONE"
		for _, m := range labelRe.FindAllStringSubmatch(req.Prompt, -1) {
			if m[2] == "BUY" {
				win = m[1]
			}
		}
		if m := regexp.MustCompile(`Proposal ([A-D]): BUY, entry 2640-2642`).FindStringSubmatch(req.Prompt); m != nil {
			win = m[1] // the ChatGPT submission
		}
		return json.RawMessage(`{"winner":"` + win + `","ranking":[],"reason":"grounded breakout"}`), u, nil
	}
	return nil, u, nil
}

func TestRoundEndToEnd(t *testing.T) {
	ctx := context.Background()
	x, eb := newExec(t)
	st := x.Store
	code, _ := st.CreateInvite(ctx, "", "owner", "", time.Hour, 1)
	user, err := st.RedeemInvite(ctx, code, "", "Owner")
	if err != nil {
		t.Fatal(err)
	}
	b := &seasonBroker{execBroker: *eb}
	g, o, a := &scripted{name: "google"}, &scripted{name: "openai"}, &scripted{name: "anthropic"}
	pub := &pubs{}
	e := &Engine{Store: st, Brokers: oneBroker{b}, Pub: pub, AI: ai.NewGateway(g, o, a), Exec: x}
	managed := &fakeManaged{}
	e.Managed = managed
	var liveMu sync.Mutex
	var liveTypes []string
	var liveDecided map[string]any
	e.Live = func(typ string, d map[string]any) {
		liveMu.Lock()
		defer liveMu.Unlock()
		liveTypes = append(liveTypes, typ)
		if typ == "round.decided" {
			liveDecided = d
		}
	}
	lineup := DefaultLineup()
	season := Season{Number: 1, StartedAt: time.Now().Add(-time.Hour), Seed: "openai"}
	r, err := e.RunRound(ctx, user.ID, b, testPolicy(), State{Mode: ModeLive}, lineup, season,
		Hit{Epic: "GOLD", Reason: "testing the hourly swing high", Trigger: "screener"})
	if err != nil {
		t.Fatal(err)
	}
	if r.Status != "decided" || r.WinnerTeam != "gemini" {
		t.Fatalf("round %+v", r)
	}
	if r.LiveStatus != "open" || r.LiveSize != 0.17 || b.opens != 1 {
		t.Fatalf("live %s %q size %v opens %d", r.LiveStatus, r.LiveNote, r.LiveSize, b.opens)
	}
	if len(r.Labels) != 3 {
		t.Fatalf("labels %v", r.Labels)
	}
	// The floor heard the round's stages in order, with no money in them.
	if strings.Join(liveTypes, ",") != "round.started,round.proposals,round.decided" {
		t.Fatalf("live stages %v", liveTypes)
	}
	if liveDecided["decision"] != "EXECUTE" || liveDecided["winner_team"] != "gemini" || liveDecided["committee"] == "" {
		t.Fatalf("decided %v", liveDecided)
	}
	// Vertex's managed evaluation graded the winner once, and it is stored.
	if managed.calls != 1 || !strings.Contains(managed.last["response"], "Reasoning:") || managed.last["prompt"] != r.Snapshot {
		t.Fatalf("managed evaluation: %d calls, %v", managed.calls, managed.last)
	}
	avg, _, _ := st.EvaluationAverages(ctx, user.ID, time.Now().Add(-time.Hour))
	if avg["gemini"]["decision_quality"] != 4 {
		t.Fatalf("managed score not stored: %v", avg)
	}
	// Judges see whether each proposal can enter now.
	sawReadiness := false
	for _, pr := range g.prompts {
		if strings.Contains(pr, "Proposals:") && strings.Contains(pr, "Entry readiness: ") {
			sawReadiness = true
		}
	}
	if !sawReadiness {
		t.Fatal("judges were not told the entry readiness")
	}
	// Judges and the committee never see a team or provider name, and no
	// judge grades its own team.
	for _, p := range [][]string{g.prompts, o.prompts, a.prompts} {
		for _, pr := range p {
			if strings.Contains(pr, "Proposals:") && regexp.MustCompile(`(?i)gemini|openai|anthropic`).MatchString(pr[strings.Index(pr, "Proposals:"):]) {
				t.Fatalf("identity leaked to a judge: %s", pr[strings.Index(pr, "Proposals:"):])
			}
		}
	}
	googleLabel := ""
	for lb, team := range r.Labels {
		if team == "gemini" {
			googleLabel = lb
		}
	}
	for _, pr := range g.prompts {
		if strings.HasPrefix(pr, r.Snapshot) && strings.Contains(pr, "Proposal "+googleLabel+": ") && !strings.Contains(pr, "Judges' average") {
			t.Fatal("the gemini judge graded its own proposal")
		}
	}
	props, _ := st.Proposals(ctx, store.ProposalFilter{RoundID: r.ID, Kind: store.KindTeam})
	open := 0
	for _, p := range props {
		if p.PaperStatus == "open" {
			open++
		}
		if p.Team == "gemini" && (!p.Winner || p.JudgeScore == nil || *p.JudgeScore != 8) {
			t.Fatalf("gemini proposal %+v", p)
		}
	}
	if open != 2 {
		t.Fatalf("want 2 paper trades (winner included), got %d", open)
	}

	// One minute later a candle reaches 2671: the long hits its target, the short its stop.
	start := time.Now().Truncate(time.Minute).Add(time.Minute)
	b.minute = []capital.Candle{{Time: start, Open: 2650, High: 2671, Low: 2649, Close: 2668}}
	e.Now = func() time.Time { return start.Add(5 * time.Minute) }
	b.positions = append(b.positions, capital.Position{DealID: "D1", Epic: "GOLD", Direction: "BUY", Size: 0.17, Level: 2650.2})
	if err := e.Track(ctx); err != nil {
		t.Fatal(err)
	}
	lb, err := e.Board(ctx, user.ID, season)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]TeamStats{}
	for _, ts := range lb.Teams {
		got[ts.Team] = ts
	}
	if got["gemini"].Closed != 1 || got["gemini"].TotalR < 1.9 || got["openai"].TotalR > -0.9 || got["anthropic"].TradeIdeas != 0 {
		t.Fatalf("board %+v", lb.Teams)
	}
	c := lb.Committee
	if c.Rounds != 1 || !c.BeatsRandom || !c.BeatsChampion || c.ChampionR > -0.9 {
		t.Fatalf("committee %+v", c)
	}
	// Anthropic stayed out while the long won +2R and the short lost 1R: its
	// abstention is worth -0.5R (it missed an average +0.5R).
	if a := got["anthropic"]; a.Abstentions != 1 || a.AbstentionValueR != -0.5 {
		t.Fatalf("abstention credit %+v", a)
	}
	if len(lb.Committee.Panel) != 3 {
		t.Fatalf("every provider's committee is scored: %+v", lb.Committee.Panel)
	}
	decided := 0
	for _, pc := range lb.Committee.Panel {
		decided += pc.Decided
		if pc.PickR != 2 {
			t.Fatalf("committee %s picks %+v", pc.Provider, pc)
		}
	}
	if decided != 1 {
		t.Fatalf("exactly one committee decides a round, got %d", decided)
	}
	var random, confirm, disc bool
	for _, bl := range lb.Baselines {
		random = random || (bl.Name == BaselineRandom && bl.Trades == 1)
	}
	for _, rs := range lb.Roles {
		confirm = confirm || (rs.Role == "confirmation" && rs.Confirms > 0)
		disc = disc || (rs.Role == "discovery" && rs.Calls > 0 && rs.TradeRatePct > 0)
	}
	if !random || !confirm || !disc {
		t.Fatalf("baselines %+v roles %+v", lb.Baselines, lb.Roles)
	}
	// The team that said NONE left its forced setup as a paper trade, which
	// no judge or committee saw.
	forced, _ := st.Proposals(ctx, store.ProposalFilter{RoundID: r.ID, Kind: store.KindForced})
	if len(forced) != 1 || forced[0].Team != "anthropic" || forced[0].Action != "BUY" || forced[0].PaperStatus == "none" || forced[0].Winner {
		t.Fatalf("forced setups: %+v", forced)
	}
	for _, ps := range [][]string{g.prompts, o.prompts, a.prompts} {
		for _, pr := range ps {
			if strings.Contains(pr, "Proposals:") && strings.Contains(pr, "forced long") {
				t.Fatal("a judge or the committee saw a forced setup")
			}
		}
	}
	unmanaged, _ := st.Proposals(ctx, store.ProposalFilter{RoundID: r.ID, Kind: store.KindUnmanaged})
	if len(unmanaged) != 2 {
		t.Fatalf("each opened team trade needs an unmanaged twin, got %d", len(unmanaged))
	}
	if lb.Champion != "" {
		t.Fatalf("no team has 30 trades: there must be no champion, got %s", lb.Champion)
	}
	// The round's flow: every step with its answer, the deciding committee marked.
	fl, err := e.RoundDetail(ctx, user.ID, r.ID)
	if err != nil {
		t.Fatal(err)
	}
	var gemDisc, decides bool
	for _, st := range fl.Steps {
		gemDisc = gemDisc || (st.Team == "gemini" && st.Role == "discovery" && st.Result == "BUY" && strings.HasPrefix(st.Summary, "Buy GOLD"))
		decides = decides || (st.Role == "committee" && st.Decides)
	}
	if !gemDisc || !decides || len(fl.Teams) < 3 || fl.Decider == "" {
		t.Fatalf("round flow: teams %v decider %q steps %+v", fl.Teams, fl.Decider, fl.Steps)
	}
	if _, err := e.RoundDetail(ctx, "someone-else", r.ID); err == nil {
		t.Fatal("another user's round must not be readable")
	}
	// The scorecard shows each team's agents with their models.
	sc, err := e.Scorecard(ctx, true)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range sc.Teams {
		if c.Team != "gemini" {
			continue
		}
		if len(c.Agents) != 4 || c.Agents[0].Role != "discovery" || c.Agents[0].Model != "gemini-3.5-flash" || c.Agents[0].Calls == 0 {
			t.Fatalf("gemini's agents: %+v", c.Agents)
		}
	}
	if len(pub.ups) == 0 {
		t.Fatal("no round announcement")
	}
	if lb.Evaluated["gemini"] != 1 || lb.Evaluations["gemini"]["groundedness"] != 4 {
		t.Fatalf("evaluations %v %v", lb.Evaluations, lb.Evaluated)
	}
	_ = st.PutSetting(ctx, user.ID, "autopilot_season", season)
	rv, err := e.Review(ctx, user.ID, 7)
	if err != nil || rv.Model != "claude-opus-5-5" || !strings.Contains(string(rv.Output), "breakout") {
		t.Fatalf("review: %v %+v", err, rv)
	}
	if latest, err := st.LatestReview(ctx, user.ID); err != nil || latest.ID != rv.ID {
		t.Fatalf("latest review: %v", err)
	}
}

type fakeApprover struct {
	action string
	data   []byte
}

func (f *fakeApprover) RequestAction(ctx context.Context, uid, action, title string, summary, warnings []string,
	data any) (*trading.Pending, error) {
	f.action = action
	f.data, _ = json.Marshal(data)
	return &trading.Pending{ApprovalID: "apr_1", ApprovalURL: "https://tb.example/approve/apr_1"}, nil
}

func TestOverrideNeedsPasskeyOnlyWhenALimitIsExceeded(t *testing.T) {
	ctx := context.Background()
	x, eb := newExec(t)
	st := x.Store
	code, _ := st.CreateInvite(ctx, "", "owner", "", time.Hour, 1)
	user, _ := st.RedeemInvite(ctx, code, "", "Owner")
	b := &seasonBroker{execBroker: *eb}
	b.acct.Available = 900 // margin in use would exceed 50% of equity
	ap := &fakeApprover{}
	e := &Engine{Store: st, Brokers: oneBroker{b}, AI: ai.NewGateway(&scripted{name: "google"}, &scripted{name: "openai"},
		&scripted{name: "anthropic"}), Exec: x, Approve: ap}
	_ = st.PutSetting(ctx, user.ID, "autopilot_state", State{Mode: ModeLive})
	_ = st.PutSetting(ctx, user.ID, "autopilot_policy", testPolicy())
	season := Season{Number: 1, StartedAt: time.Now().Add(-time.Hour), Seed: "openai"}
	r, err := e.RunRound(ctx, user.ID, b, testPolicy(), State{Mode: ModeLive}, DefaultLineup(), season,
		Hit{Epic: "GOLD", Reason: "test", Trigger: "screener"})
	if err != nil {
		t.Fatal(err)
	}
	if r.LiveStatus != "awaiting_approval" || ap.action != OverrideAction || b.opens != 0 {
		t.Fatalf("want an approval request and no order, got %s %q opens=%d", r.LiveStatus, r.LiveNote, b.opens)
	}
	msg, err := e.ApproveOverride(ctx, user.ID, ap.data)
	if err != nil || b.opens != 1 {
		t.Fatalf("approved override: %v %q opens=%d", err, msg, b.opens)
	}
	if _, err := e.ApproveOverride(ctx, user.ID, ap.data); err == nil || b.opens != 1 {
		t.Fatal("an approval must not open a second trade")
	}
	// Hedging off: refused before any order.
	b.prefs.HedgingMode = false
	b.acct.Available = 1600
	r, _ = e.RunRound(ctx, user.ID, b, testPolicy(), State{Mode: ModeLive}, DefaultLineup(), season,
		Hit{Epic: "GOLD", Reason: "test", Trigger: "screener"})
	if r.LiveStatus != "refused" || !strings.Contains(r.LiveNote, "hedging") || b.opens != 1 {
		t.Fatalf("hedging off must refuse: %s %q", r.LiveStatus, r.LiveNote)
	}
}

func (b *seasonBroker) UpdateLevels(ctx context.Context, dealID string, stop, profit *float64) (*capital.Confirmation, error) {
	b.updates = append(b.updates, *stop)
	return &capital.Confirmation{DealStatus: "ACCEPTED"}, nil
}

func TestManagerMovesWinnerLiveAndPaperTogether(t *testing.T) {
	ctx := context.Background()
	x, eb := newExec(t)
	st := x.Store
	code, _ := st.CreateInvite(ctx, "", "owner", "", time.Hour, 1)
	user, _ := st.RedeemInvite(ctx, code, "", "Owner")
	b := &seasonBroker{execBroker: *eb}
	e := &Engine{Store: st, Brokers: oneBroker{b}, AI: ai.NewGateway(&scripted{name: "google"}, &scripted{name: "openai"},
		&scripted{name: "anthropic"}), Exec: x}
	season := Season{Number: 1, StartedAt: time.Now().Add(-time.Hour), Seed: "openai"}
	r, err := e.RunRound(ctx, user.ID, b, testPolicy(), State{Mode: ModeLive}, DefaultLineup(), season,
		Hit{Epic: "GOLD", Reason: "test", Trigger: "screener"})
	if err != nil || r.LiveStatus != "open" {
		t.Fatalf("round: %v %s", err, r.LiveStatus)
	}
	// Price moves 60% of the way to the gemini long's target (2650 -> 2670).
	b.markets["GOLD"].Bid, b.markets["GOLD"].Offer = 2662, 2662.3
	n, _, errs := e.Manage(ctx, user.ID, b, DefaultLineup())
	if len(errs) > 0 {
		t.Fatal(errs)
	}
	if n == 0 || len(b.updates) != 1 || b.updates[0] != 2650 {
		t.Fatalf("reviewed %d, broker updates %v", n, b.updates)
	}
	ps, _ := st.Proposals(ctx, store.ProposalFilter{RoundID: r.ID, Kind: store.KindTeam})
	for _, p := range ps {
		if p.Team == "gemini" && (p.Stop != 2650 || p.InitStop != 2640 || p.Milestone != 1) {
			t.Fatalf("gemini paper %+v", p)
		}
		if p.Team == "openai" && p.Stop != 2660 {
			t.Fatalf("the short's stop can't move up to 2650 (against it): %+v", p)
		}
	}
	// Nothing is due again right away.
	if n, _, _ := e.Manage(ctx, user.ID, b, DefaultLineup()); n != 0 {
		t.Fatalf("reviewed again: %d", n)
	}
}

func TestFridayReviewLetsTheManagerKeepAPositionOverTheWeekend(t *testing.T) {
	ctx := context.Background()
	x, eb := newExec(t)
	st := x.Store
	code, _ := st.CreateInvite(ctx, "", "owner", "", time.Hour, 1)
	user, _ := st.RedeemInvite(ctx, code, "", "Owner")
	b := &seasonBroker{execBroker: *eb}
	g := &scripted{name: "google"}
	e := &Engine{Store: st, Brokers: oneBroker{b}, AI: ai.NewGateway(g, &scripted{name: "openai"}, &scripted{name: "anthropic"}), Exec: x}
	season := Season{Number: 1, StartedAt: time.Now().Add(-time.Hour), Seed: "openai"}
	if _, err := e.RunRound(ctx, user.ID, b, testPolicy(), State{Mode: ModeLive}, DefaultLineup(), season,
		Hit{Epic: "GOLD", Reason: "test", Trigger: "screener"}); err != nil {
		t.Fatal(err)
	}
	fri := time.Date(2026, 12, 25, 18, 10, 0, 0, time.UTC)
	e.Now = func() time.Time { return fri }
	n, _, errs := e.Manage(ctx, user.ID, b, DefaultLineup())
	if len(errs) > 0 || n != 2 {
		t.Fatalf("both open positions get a weekend review: n=%d %v", n, errs)
	}
	weekendPrompt := false
	for _, pr := range g.prompts {
		weekendPrompt = weekendPrompt || strings.Contains(pr, "WEEKEND REVIEW")
	}
	if !weekendPrompt {
		t.Fatal("the manager was not told it is the weekend review")
	}
	ps, _ := st.Proposals(ctx, store.ProposalFilter{PaperStatus: "open", Kind: store.KindTeam})
	for _, p := range ps {
		if p.HoldUntil == nil || !p.HoldUntil.After(fri.Add(WeekendGap)) {
			t.Fatalf("kept positions' time limit must move past the weekend: %+v", p.HoldUntil)
		}
	}
	if n, _, _ := e.Manage(ctx, user.ID, b, DefaultLineup()); n != 0 {
		t.Fatal("one weekend review per position")
	}
}

func TestChatGPTSetupCompetesThenWaitsForEntry(t *testing.T) {
	ctx := context.Background()
	x, eb := newExec(t)
	st := x.Store
	code, _ := st.CreateInvite(ctx, "", "owner", "", time.Hour, 1)
	user, _ := st.RedeemInvite(ctx, code, "", "Owner")
	b := &seasonBroker{execBroker: *eb}
	e := &Engine{Store: st, Brokers: oneBroker{b}, AI: ai.NewGateway(&scripted{name: "google"}, &scripted{name: "openai"},
		&scripted{name: "anthropic"}), Exec: x}
	base := time.Date(2026, 12, 22, 15, 0, 0, 0, time.UTC) // broker hours, whatever the wall clock says
	e.Now = func() time.Time { return base }
	_ = st.PutSetting(ctx, user.ID, "autopilot_state", State{Mode: ModeLive})
	_ = st.PutSetting(ctx, user.ID, "autopilot_policy", testPolicy())
	c, err := e.ProposeTrade(ctx, user.ID, ProposalInput{Epic: "GOLD", Direction: "BUY", EntryMin: 2640, EntryMax: 2642,
		Stop: 2630, Target: 2670, Rationale: "pullback to the broken swing high"})
	if err != nil {
		t.Fatal(err)
	}
	q := e.takeQueue(ctx, user.ID)
	if len(q) != 1 || q[0].CandidateID != c.ID {
		t.Fatalf("queue %+v", q)
	}
	season := Season{Number: 1, StartedAt: time.Now().Add(-time.Hour), Seed: "openai"}
	r, err := e.RunRound(ctx, user.ID, b, testPolicy(), State{Mode: ModeLive}, DefaultLineup(), season, q[0])
	if err != nil {
		t.Fatal(err)
	}
	if r.WinnerTeam != ChatGPTTeam || r.LiveStatus != "candidate" || len(r.Labels) != 4 || b.opens != 0 {
		t.Fatalf("round: winner %s live %s %q labels %v opens %d", r.WinnerTeam, r.LiveStatus, r.LiveNote, r.Labels, b.opens)
	}
	c, _ = st.Candidate(ctx, c.ID)
	if c.Status != CandWaitingPrice || c.RoundID != r.ID {
		t.Fatalf("candidate %s %s", c.Status, c.LastReason)
	}
	// The price is in the range at the re-check but has left it when the
	// order goes out: a market condition, so the idea waits again.
	b.markets["GOLD"].Bid, b.markets["GOLD"].Offer = 2641, 2641.3
	b.quotes["GOLD"].Bid, b.quotes["GOLD"].Offer = 2646, 2646.3
	e.Now = func() time.Time { return base.Add(2 * time.Minute) }
	if rep := e.ProcessCandidates(ctx); b.opens != 0 || rep.Executed != 0 {
		t.Fatalf("an out-of-range order was sent: %+v opens %d", rep, b.opens)
	}
	c, _ = st.Candidate(ctx, c.ID)
	if c.Status != CandWaitingPrice {
		t.Fatalf("after the price moved away: %s %s", c.Status, c.LastReason)
	}
	// Price pulls back into 2640-2642: re-confirmed, risk-checked, executed once
	// (a new attempt, so the first try's idempotency key doesn't block it).
	b.quotes["GOLD"].Bid, b.quotes["GOLD"].Offer = 2641, 2641.3
	e.Now = func() time.Time { return base.Add(4 * time.Minute) }
	rep := e.ProcessCandidates(ctx)
	if len(rep.Errors) > 0 || rep.Executed != 1 || b.opens != 1 {
		t.Fatalf("candidates %+v opens %d", rep, b.opens)
	}
	c, _ = st.Candidate(ctx, c.ID)
	if c.Status != CandOpen || len(c.History) < 4 {
		t.Fatalf("candidate %s history %+v", c.Status, c.History)
	}
	if rep := e.ProcessCandidates(ctx); rep.Checked != 0 {
		t.Fatal("an open candidate is not processed again")
	}
	// Its paper twin opens when the price touches the range.
	if err := e.Track(ctx); err != nil {
		t.Fatal(err)
	}
	ps, _ := st.Proposals(ctx, store.ProposalFilter{RoundID: r.ID, Kind: store.KindTeam})
	for _, p := range ps {
		if p.Team == ChatGPTTeam && p.PaperStatus != "open" {
			t.Fatalf("chatgpt paper %s", p.PaperStatus)
		}
	}
}

func TestTaskDeliveryOnlyReviewsDueCandidates(t *testing.T) {
	ctx := context.Background()
	x, eb := newExec(t)
	b := &seasonBroker{execBroker: *eb}
	e := &Engine{Store: x.Store, Brokers: oneBroker{b}, AI: ai.NewGateway(), Exec: x}
	base := time.Date(2026, 12, 22, 15, 0, 0, 0, time.UTC)
	e.Now = func() time.Time { return base }
	next := base.Add(20 * time.Minute)
	code, _ := x.Store.CreateInvite(ctx, "", "owner", "", time.Hour, 1)
	user, _ := x.Store.RedeemInvite(ctx, code, "", "Owner")
	c := &store.Candidate{UserID: user.ID, Source: "round", Epic: "GOLD", Direction: "BUY", EntryMin: 2649, EntryMax: 2651,
		Stop: 2640, Target: 2670, MaxReviews: 8, ExpiresAt: base.Add(4 * time.Hour), NextAt: &next}
	c.Log(base, CandUnderReview, "WAIT")
	if err := x.Store.CreateCandidate(ctx, c); err != nil {
		t.Fatal(err)
	}
	if rep, err := e.ReviewCandidate(ctx, c.ID); err != nil || rep.Checked != 0 {
		t.Fatalf("an early delivery must do nothing: %+v %v", rep, err)
	}
	var scheduled []string
	e.Later = func(ctx context.Context, at time.Time, path string) error {
		scheduled = append(scheduled, path)
		return nil
	}
	e.scheduleReview(ctx, c.ID, next)
	if len(scheduled) != 1 || scheduled[0] != "/internal/candidates/review?id="+c.ID {
		t.Fatalf("scheduled %v", scheduled)
	}
}

func TestGoogleBudgetOutDoesNotSinkChatGPTSetup(t *testing.T) {
	ctx := context.Background()
	x, eb := newExec(t)
	st := x.Store
	code, _ := st.CreateInvite(ctx, "", "owner", "", time.Hour, 1)
	user, _ := st.RedeemInvite(ctx, code, "", "Owner")
	b := &seasonBroker{execBroker: *eb}
	g := ai.NewGateway(&scripted{name: "google"}, &scripted{name: "openai"}, &scripted{name: "anthropic"})
	g.SetDailyBudget("google", 1.5)
	g.Spend = func(ctx context.Context, p string, since time.Time) (float64, error) {
		if p == "google" {
			return 1.91, nil // over its daily cap
		}
		return 0, nil
	}
	e := &Engine{Store: st, Brokers: oneBroker{b}, AI: g, Exec: x}
	base := time.Date(2026, 12, 22, 13, 0, 0, 0, time.UTC)
	e.Now = func() time.Time { return base }
	_ = st.PutSetting(ctx, user.ID, "autopilot_policy", testPolicy())
	c, err := e.ProposeTrade(ctx, user.ID, ProposalInput{Epic: "GOLD", Direction: "BUY", EntryMin: 2649, EntryMax: 2651,
		Stop: 2640, Target: 2670, Rationale: "breakout"})
	if err != nil {
		t.Fatal(err)
	}
	q := e.takeQueue(ctx, user.ID)
	season := Season{Number: 1, StartedAt: base.Add(-time.Hour), Seed: "openai"}
	l := DefaultLineup()
	l.ChatGPTConfirmers = []ai.Route{{Provider: "google", Model: "gemini-3.5-flash", Effort: ai.EffortHigh},
		{Provider: "anthropic", Model: "claude-sonnet-5-5", Effort: ai.EffortMedium}}
	r, err := e.RunRound(ctx, user.ID, b, testPolicy(), State{Mode: ModePaper}, l, season, q[0])
	if err != nil {
		t.Fatal(err)
	}
	ps, _ := st.Proposals(ctx, store.ProposalFilter{RoundID: r.ID, Kind: store.KindTeam})
	for _, p := range ps {
		if p.Team == ChatGPTTeam && (!p.Valid || p.Action != "BUY") {
			t.Fatalf("ChatGPT's setup must be confirmed by the other provider: %+v", p)
		}
		if p.Team == "gemini" && p.Valid {
			t.Fatal("Gemini's team is over budget and sits out")
		}
	}
	if r.WinnerTeam == "" {
		t.Fatalf("the committee still decides without Google: %s", r.Committee)
	}
	c, _ = st.Candidate(ctx, c.ID)
	if c.Status != CandNotChosen && c.Status != CandInRound {
		t.Logf("candidate %s", c.Status)
	}
}

func TestReadinessMarksConditionalEntries(t *testing.T) {
	buy := &store.Proposal{Action: "BUY", EntryMin: 2640, EntryMax: 2642}
	if got := readiness(buy, 2641, 2641.3); !strings.Contains(got, "EXECUTE now") {
		t.Fatalf("in range: %s", got)
	}
	if got := readiness(buy, 2650, 2650.3); !strings.Contains(got, "WAIT FOR ENTRY") || !strings.Contains(got, "8.3") {
		t.Fatalf("above range: %s", got)
	}
	sell := &store.Proposal{Action: "SELL", EntryMin: 2660, EntryMax: 2662}
	if got := readiness(sell, 2655, 2655.3); !strings.Contains(got, "bid 2655") || !strings.Contains(got, "WAIT FOR ENTRY") {
		t.Fatalf("sell below range: %s", got)
	}
}

type fakeManaged struct {
	mu    sync.Mutex
	calls int
	last  map[string]string
}

func (f *fakeManaged) Pointwise(_ context.Context, _ string, in map[string]string) (float64, string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	f.last = in
	return 4, "grounded", nil
}

func TestReadinessStatesEachProposalsWatchWindow(t *testing.T) {
	team := &store.Proposal{Action: "BUY", EntryMin: 2640, EntryMax: 2642}
	if got := readiness(team, 2650, 2650.3); !strings.Contains(got, "watched for up to 4 hours") {
		t.Fatalf("team: %s", got)
	}
	cg := &store.Proposal{Action: "BUY", EntryMin: 80, EntryMax: 81, Detail: []byte(`{"watch_minutes":480}`)}
	if got := readiness(cg, 84, 84.03); !strings.Contains(got, "watched for up to 8 hours") {
		t.Fatalf("chatgpt: %s", got)
	}
}

func TestSimpleRuleCompetesBlindButOnlyOnPaper(t *testing.T) {
	ctx := context.Background()
	x, eb := newExec(t)
	st := x.Store
	code, _ := st.CreateInvite(ctx, "", "owner", "", time.Hour, 1)
	user, _ := st.RedeemInvite(ctx, code, "", "Owner")
	b := &seasonBroker{execBroker: *eb}
	g, o, a := &scripted{name: "google"}, &scripted{name: "openai"}, &scripted{name: "anthropic"}
	e := &Engine{Store: st, Brokers: oneBroker{b}, AI: ai.NewGateway(g, o, a), Exec: x}
	season := Season{Number: 1, StartedAt: time.Now().Add(-time.Hour), Seed: "openai"}
	picked := false
	for i := 0; i < 12 && !picked; i++ {
		opensBefore := b.opens
		r, err := e.RunRound(ctx, user.ID, b, testPolicy(), State{Mode: ModeLive}, DefaultLineup(), season,
			Hit{Epic: "GOLD", Reason: "range expansion through the hourly swing high", Trigger: "screener", Direction: "BUY"})
		if err != nil {
			t.Fatal(err)
		}
		found := false
		for _, team := range r.Labels {
			found = found || team == BaselineRule
		}
		if !found {
			t.Fatalf("the rule has no blind label: %v", r.Labels)
		}
		if r.WinnerTeam == BaselineRule {
			picked = true
			if b.opens != opensBefore || !strings.Contains(r.LiveNote, "shadow") {
				t.Fatalf("a shadow pick went live: opens %d->%d, %q", opensBefore, b.opens, r.LiveNote)
			}
		}
		ps, _ := st.Proposals(ctx, store.ProposalFilter{RoundID: r.ID})
		kinds := map[string]int{}
		for _, p := range ps {
			kinds[p.Kind]++
		}
		if kinds[store.KindRule] != 1 || kinds[store.KindRuleConfirmed] != 1 || kinds[store.KindRuleManaged] != 1 {
			t.Fatalf("rule study versions: %v", kinds)
		}
	}
	if !picked {
		t.Fatal("the committee never picked the rule in 12 rounds (the test committee picks the last BUY label)")
	}
	// Judges and committees never see that it's a rule.
	for _, ps := range [][]string{g.prompts, o.prompts, a.prompts} {
		for _, pr := range ps {
			if i := strings.Index(pr, "Proposals:"); i >= 0 && regexp.MustCompile(`(?i)baseline|screener rule`).MatchString(pr[i:]) {
				t.Fatal("the rule's identity leaked to a judge or the committee")
			}
		}
	}
	_ = st.PutSetting(ctx, user.ID, "autopilot_season", season)
	lb, err := e.Leaderboard(ctx, user.ID)
	if err != nil {
		t.Fatal(err)
	}
	if lb.RuleStudy == nil || lb.RuleStudy.CommitteePicks < 1 || lb.RuleStudy.CommitteeShown < 1 {
		t.Fatalf("rule study %+v", lb.RuleStudy)
	}
}

func TestPaperWaitNeedsAFreshConfirmation(t *testing.T) {
	ctx := context.Background()
	x, eb := newExec(t)
	st := x.Store
	code, _ := st.CreateInvite(ctx, "", "owner", "", time.Hour, 1)
	user, _ := st.RedeemInvite(ctx, code, "", "Owner")
	b := &seasonBroker{execBroker: *eb}
	g := &scripted{name: "google"}
	e := &Engine{Store: st, Brokers: oneBroker{b}, AI: ai.NewGateway(g, &scripted{name: "openai"}, &scripted{name: "anthropic"}), Exec: x}
	base := time.Date(2026, 12, 22, 15, 0, 0, 0, time.UTC)
	e.Now = func() time.Time { return base }
	r := &store.Round{UserID: user.ID, Season: 1, Epic: "GOLD", Status: "decided", Labels: map[string]string{}}
	if err := st.SaveRound(ctx, r); err != nil {
		t.Fatal(err)
	}
	until := base.Add(4 * time.Hour)
	p := &store.Proposal{RoundID: r.ID, UserID: user.ID, Season: 1, Team: "gemini", Epic: "GOLD", Action: "BUY", EntryMin: 2640,
		EntryMax: 2652, Stop: 2630, Target: 2680, MaxHoldMin: 120, Valid: true, PaperStatus: "waiting", HoldUntil: &until,
		Kind: store.KindTeam, Detail: []byte(fmt.Sprintf(`{"wait_minutes":15,"not_before":%d}`, base.Add(15*time.Minute).Unix()))}
	if err := st.SaveProposal(ctx, p); err != nil {
		t.Fatal(err)
	}
	twin := *p
	twin.ID, twin.Kind = "", store.KindUnmanaged
	twin.Detail = []byte(fmt.Sprintf(`{"not_before":%d,"twin_of":%q}`, base.Add(15*time.Minute).Unix(), p.ID))
	if err := st.SaveProposal(ctx, &twin); err != nil {
		t.Fatal(err)
	}
	b.quotes["GOLD"].Bid, b.quotes["GOLD"].Offer = 2649.7, 2650 // in range
	// Before the wait has passed: nothing happens, no AI call.
	if err := e.Track(ctx); err != nil {
		t.Fatal(err)
	}
	if got, _ := st.Proposals(ctx, store.ProposalFilter{RoundID: r.ID, PaperStatus: "open"}); len(got) != 0 || len(g.prompts) != 0 {
		t.Fatalf("opened before the wait passed: %d open, %d prompts", len(got), len(g.prompts))
	}
	// After it: a fresh re-check (here CONFIRM) opens the trade and its twin together.
	e.Now = func() time.Time { return base.Add(16 * time.Minute) }
	if err := e.Track(ctx); err != nil {
		t.Fatal(err)
	}
	asked := false
	for _, pr := range g.prompts {
		asked = asked || strings.Contains(pr, "Candidate (JSON)")
	}
	got, _ := st.Proposals(ctx, store.ProposalFilter{RoundID: r.ID, PaperStatus: "open"})
	if !asked || len(got) != 2 {
		t.Fatalf("re-check asked %v, %d open", asked, len(got))
	}
}

func TestTeamSetupsStopAtTheEntryWindowChatGPTsDont(t *testing.T) {
	ctx := context.Background()
	x, eb := newExec(t)
	st := x.Store
	code, _ := st.CreateInvite(ctx, "", "owner", "", time.Hour, 1)
	user, _ := st.RedeemInvite(ctx, code, "", "Owner")
	b := &seasonBroker{execBroker: *eb}
	e := &Engine{Store: st, Brokers: oneBroker{b}, AI: ai.NewGateway(&scripted{name: "google"}, &scripted{name: "openai"},
		&scripted{name: "anthropic"}), Exec: x}
	after := time.Date(2026, 12, 22, 17, 30, 0, 0, time.UTC) // 11:30 Mexico City: past the 22:00-11:00 window, broker open
	e.Now = func() time.Time { return after }
	_ = st.PutSetting(ctx, user.ID, "autopilot_state", State{Mode: ModeLive})
	_ = st.PutSetting(ctx, user.ID, "autopilot_policy", testPolicy())
	mk := func(team, trigger string) *store.Candidate {
		r := &store.Round{UserID: user.ID, Season: 1, Epic: "GOLD", Trigger: trigger, Status: "decided", WinnerTeam: team,
			Labels: map[string]string{}}
		if err := st.SaveRound(ctx, r); err != nil {
			t.Fatal(err)
		}
		next := after.Add(-time.Minute)
		c := &store.Candidate{UserID: user.ID, Source: "round", Epic: "GOLD", Direction: "BUY", EntryMin: 2640, EntryMax: 2660,
			Stop: 2630, Target: 2690, MaxReviews: 8, ExpiresAt: after.Add(2 * time.Hour), RoundID: r.ID, Team: team, NextAt: &next}
		c.Log(after.Add(-time.Hour), CandWaitingPrice, "waiting")
		if err := st.CreateCandidate(ctx, c); err != nil {
			t.Fatal(err)
		}
		return c
	}
	team := mk("gemini", "screener")
	asked := mk("openai", "chatgpt")                              // a round the owner asked for from the chat
	b.markets["GOLD"].Bid, b.markets["GOLD"].Offer = 2649.7, 2650 // in range
	e.ProcessCandidates(ctx)
	team, _ = st.Candidate(ctx, team.ID)
	if team.Status != CandCancelled || !strings.Contains(team.LastReason, "entry window closed") {
		t.Fatalf("the autopilot's own setup after 11:00: %s %q", team.Status, team.LastReason)
	}
	asked, _ = st.Candidate(ctx, asked.ID)
	if asked.Status == CandCancelled {
		t.Fatalf("a setup from a round the owner asked for was cancelled: %q", asked.LastReason)
	}
}
