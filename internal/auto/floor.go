package auto

import (
	"context"
	"strings"
	"time"

	"github.com/EfraHdz-git/tradingbud/internal/ai"
	"github.com/EfraHdz-git/tradingbud/internal/store"
)

// The floor: everything the UI's side-scrolling floor needs to draw the
// current state. It is public, so it carries no money, sizes or reasoning.

// FloorMember is one agent at its desk.
type FloorMember struct {
	Role     string `json:"role"`
	Provider string `json:"provider"`
	Model    string `json:"model"`
	Effort   string `json:"effort,omitempty"`
}

// FloorTeam is one team's office.
type FloorTeam struct {
	Name     string        `json:"name"`
	Provider string        `json:"provider"`
	Members  []FloorMember `json:"members"`
	// OutOfBudget: the provider spent its daily or monthly budget; the team
	// sits out until it resets.
	OutOfBudget bool       `json:"out_of_budget"`
	Positions   []FloorPos `json:"positions"`
}

// FloorPos is an open trade as the floor shows it (live or paper).
type FloorPos struct {
	Epic     string    `json:"epic"`
	Action   string    `json:"action"`
	Live     bool      `json:"live"`
	Progress float64   `json:"progress"` // furthest it has got toward its target, 0 to 1
	Since    time.Time `json:"since"`
}

// FloorRound is a recent round's outcome.
type FloorRound struct {
	ID       string    `json:"id"`
	Epic     string    `json:"epic"`
	Decision string    `json:"decision"`
	Winner   string    `json:"winner,omitempty"`
	At       time.Time `json:"at"`
	Running  bool      `json:"running,omitempty"`
}

// ScanHit is one market a scan flagged.
type ScanHit struct {
	Epic    string `json:"epic"`
	Reason  string `json:"reason"`
	Trigger string `json:"trigger"`
	Picked  bool   `json:"picked"` // it got a round
}

// LastScan is the latest pass's scan (stored each pass).
type LastScan struct {
	At   time.Time `json:"at"`
	Hits []ScanHit `json:"hits"`
	Note string    `json:"note,omitempty"` // why nothing was picked
}

// Floor is the whole picture.
type Floor struct {
	Mode          string        `json:"mode"`
	InEntryWindow bool          `json:"in_entry_window"`
	MarketsOpen   bool          `json:"markets_open"`
	Teams         []FloorTeam   `json:"teams"`
	Shared        []FloorMember `json:"shared"` // committee panel, scout, strategists, evaluators, reviewer
	Champion      string        `json:"champion,omitempty"`
	Waiting       []FloorPos    `json:"waiting"` // candidates waiting for their entry
	Recent        []FloorRound  `json:"recent"`
	At            time.Time     `json:"at"`
	// What the floor's characters have found (public: no money).
	RoundsToday int            `json:"rounds_today"`
	Scan        *LastScan      `json:"scan,omitempty"`
	Regimes     []MarketRegime `json:"regimes,omitempty"`
	RegimeAt    time.Time      `json:"regime_at,omitempty"`
	RegimeBy    string         `json:"regime_by,omitempty"`
	Timezone    string         `json:"timezone"`
}

func member(role string, r ai.Route) FloorMember {
	return FloorMember{Role: role, Provider: r.Provider, Model: r.Model, Effort: r.Effort}
}

// FloorState builds the floor.
func (e *Engine) FloorState(ctx context.Context) (*Floor, error) {
	uid, _, err := e.owner(ctx)
	if err != nil {
		return nil, err
	}
	st, err := e.Status(ctx, uid)
	if err != nil {
		return nil, err
	}
	now := e.now().UTC()
	f := &Floor{Mode: st.Mode, InEntryWindow: st.InEntryWindow, MarketsOpen: TradingHours(now), At: now,
		RoundsToday: st.RoundsToday, Timezone: st.Policy.Timezone}
	var scan LastScan
	if ok, _ := e.Store.Setting(ctx, uid, "autopilot_last_scan", &scan); ok {
		f.Scan = &scan
	}
	var reg Regimes
	if ok, _ := e.Store.Setting(ctx, uid, "autopilot_regime", &reg); ok {
		f.Regimes, f.RegimeAt, f.RegimeBy = reg.Markets, reg.At, reg.Model
	}
	l := st.Lineup
	dayStart := now.Truncate(24 * time.Hour)
	monthly := map[string]bool{}
	for _, s := range st.Spend {
		if s.BudgetUSD > 0 && s.SpentUSD >= s.BudgetUSD {
			monthly[s.Provider] = true
		}
	}
	out := func(provider string) bool {
		if monthly[provider] {
			return true
		}
		if d := l.DailyBudgets[provider]; d > 0 {
			if spent, err := e.Store.ProviderCost(ctx, provider, dayStart); err == nil && spent >= d {
				return true
			}
		}
		return false
	}
	byTeam := map[string]*FloorTeam{}
	for _, t := range l.Teams {
		ft := FloorTeam{Name: t.Name, Provider: t.Discovery.Provider, OutOfBudget: out(t.Discovery.Provider),
			Members: []FloorMember{member("discovery", t.Discovery), member("confirmation", t.Confirmation),
				member("judge", t.Judge), member("recheck", t.Confirmation), member("manager", t.Manager)}}
		f.Teams = append(f.Teams, ft)
	}
	f.Teams = append(f.Teams, FloorTeam{Name: ChatGPTTeam, Provider: "openai",
		Members: []FloorMember{{Role: "visitor", Provider: "openai", Model: "ChatGPT"}}})
	for i := range f.Teams {
		byTeam[f.Teams[i].Name] = &f.Teams[i]
	}
	for _, c := range l.Committees {
		f.Shared = append(f.Shared, member("committee", c))
	}
	f.Shared = append(f.Shared, member("scout", l.Scout))
	for _, r := range l.Regimes {
		f.Shared = append(f.Shared, member("strategist", r))
	}
	for _, p := range []string{"google", "openai", "anthropic"} {
		if r, ok := l.Evaluators[p]; ok {
			f.Shared = append(f.Shared, member("evaluator", r))
		}
	}
	f.Shared = append(f.Shared, FloorMember{Role: "inspector", Provider: "google", Model: "vertex-managed-evaluation"},
		member("reviewer", l.Reviewer))

	live := map[string]bool{}
	for _, v := range st.OpenLive {
		live[v.RoundID+"|"+v.Team] = true
	}
	open, _ := e.Store.Proposals(ctx, store.ProposalFilter{UserID: uid, PaperStatus: "open", Kind: store.KindTeam})
	for _, p := range open {
		if t := byTeam[p.Team]; t != nil {
			t.Positions = append(t.Positions, FloorPos{Epic: p.Epic, Action: p.Action, Live: p.Winner && live[p.RoundID+"|"+p.Team],
				Progress: progressOf(p), Since: p.CreatedAt})
		}
	}
	if cands, err := e.Store.Candidates(ctx, uid, []string{CandWaitingPrice, CandUnderReview}, 50); err == nil {
		for _, c := range cands {
			f.Waiting = append(f.Waiting, FloorPos{Epic: c.Epic, Action: c.Direction, Since: c.CreatedAt})
		}
	}
	rounds, _ := e.Store.Rounds(ctx, uid, now.Add(-48*time.Hour), "", 12)
	for _, r := range rounds {
		fr := FloorRound{ID: r.ID, Epic: r.Epic, Winner: r.WinnerTeam, At: r.CreatedAt, Running: r.Status == "running"}
		switch {
		case r.Status == "running":
			fr.Decision = "RUNNING"
		case r.WinnerTeam == "":
			fr.Decision = "NONE"
		case r.LiveStatus == "candidate":
			fr.Decision = "WAIT"
		case strings.HasSuffix(r.LiveNote, "decision not to trade was chosen"):
			fr.Decision = "NO_TRADE"
		default:
			fr.Decision = "EXECUTE"
		}
		f.Recent = append(f.Recent, fr)
	}
	if lb, err := e.Leaderboard(ctx, uid); err == nil && lb != nil {
		f.Champion = lb.Champion
	}
	return f, nil
}

// progressOf is the furthest a paper trade has got toward its target (0 to
// 1), as the Position Manager records it.
func progressOf(p *store.Proposal) float64 {
	if p.Entry == 0 || p.Target == p.Entry {
		return 0
	}
	return round(p.PeakProgress, 2)
}

// TodayRealized is the owner's realized profit or loss today (broker hours in
// the policy's time zone) and the number of trades it counts.
func (e *Engine) TodayRealized(ctx context.Context) (float64, int, error) {
	uid, b, err := e.owner(ctx)
	if err != nil {
		return 0, 0, err
	}
	pol, err := loadPolicy(ctx, e.Store, uid)
	if err != nil {
		return 0, 0, err
	}
	return todayPnL(ctx, b, pol, e.now())
}

// Ticker is one market on the trading pit's board (public prices).
type Ticker struct {
	Epic      string  `json:"epic"`
	Name      string  `json:"name"`
	Bid       float64 `json:"bid"`
	ChangePct float64 `json:"change_pct"`
	Status    string  `json:"status"`
}

// Tickers are the policy's markets with their latest prices (one broker
// read per market; callers cache it).
func (e *Engine) Tickers(ctx context.Context) ([]Ticker, error) {
	uid, b, err := e.owner(ctx)
	if err != nil {
		return nil, err
	}
	pol, err := loadPolicy(ctx, e.Store, uid)
	if err != nil {
		return nil, err
	}
	var out []Ticker
	for _, epic := range pol.Markets {
		q, err := b.Quote(ctx, epic)
		if err != nil {
			out = append(out, Ticker{Epic: epic})
			continue
		}
		out = append(out, Ticker{Epic: epic, Name: q.Name, Bid: q.Bid, ChangePct: q.ChangePct, Status: q.MarketStatus})
	}
	return out, nil
}
