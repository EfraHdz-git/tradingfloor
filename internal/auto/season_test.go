package auto

import (
	"context"
	"encoding/json"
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
)

// seasonBroker adds candles and history to the execution fake.
type seasonBroker struct {
	execBroker
	minute []capital.Candle
}

func (b *seasonBroker) Candles(ctx context.Context, epic, res string, n int) ([]capital.Candle, error) {
	if res == "MINUTE" {
		return b.minute, nil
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

var labelRe = regexp.MustCompile(`Proposal ([A-C]): (BUY|SELL)`)

func (s *scripted) Name() string { return s.name }
func (s *scripted) Generate(ctx context.Context, model, effort string, req ai.Request) (json.RawMessage, ai.Usage, error) {
	s.mu.Lock()
	s.prompts = append(s.prompts, req.Prompt)
	s.mu.Unlock()
	u := ai.Usage{In: 5000, Out: 800}
	switch req.System {
	case discoverySystem:
		switch s.name {
		case "google":
			return json.RawMessage(`{"action":"BUY","entry_min":2649,"entry_max":2651,"stop":2640,"target":2670,"max_hold_minutes":120,
				"confidence":0.6,"thesis":"Gemini sees a breakout above the swing high","invalidation":"back below 2640","evidence":["swing"]}`), u, nil
		case "openai":
			return json.RawMessage(`{"action":"SELL","entry_min":2649,"entry_max":2650,"stop":2660,"target":2630,"max_hold_minutes":60,
				"confidence":0.5,"thesis":"overextended","invalidation":"above 2660","evidence":["rsi"]}`), u, nil
		}
		return json.RawMessage(`{"action":"NONE","entry_min":0,"entry_max":0,"stop":0,"target":0,"max_hold_minutes":0,
			"confidence":0.3,"thesis":"no edge","invalidation":"","evidence":[]}`), u, nil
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
	case committeeSystem:
		win := "NONE"
		for _, m := range labelRe.FindAllStringSubmatch(req.Prompt, -1) {
			if m[2] == "BUY" {
				win = m[1]
			}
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
	lineup := DefaultLineup()
	season := Season{Number: 1, StartedAt: time.Now().Add(-time.Hour), Seed: "openai"}
	r, err := e.RunRound(ctx, user.ID, b, DefaultPolicy(), State{Mode: ModeLive}, lineup, season,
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
	props, _ := st.Proposals(ctx, store.ProposalFilter{RoundID: r.ID})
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
	if lb.Champion != "openai" {
		t.Fatalf("champion before 30 trades must be the seed, got %s", lb.Champion)
	}
	if len(pub.ups) == 0 {
		t.Fatal("no round announcement")
	}
}
