package auto

import (
	"context"
	"time"

	"github.com/EfraHdz-git/tradingbud/internal/ai"
)

// SeasonSummary is where the season stands and what its AI calls cost, split
// by what each call was for: rounds that placed a live trade (and managing
// that trade), rounds that stayed on paper, and calls outside any round
// (scanning the market, reviews). Month is the same split for this calendar
// month, per provider.
type SeasonSummary struct {
	Season        int          `json:"season"`
	StartedAt     time.Time    `json:"started_at"`
	Rounds        int          `json:"rounds"`
	RoundsRunning int          `json:"rounds_running"`
	LiveRounds    int          `json:"live_rounds"`
	LiveUSD       float64      `json:"live_usd"`
	PaperUSD      float64      `json:"paper_usd"`
	OtherUSD      float64      `json:"other_usd"`
	TotalUSD      float64      `json:"total_usd"`
	Month         []SpendSplit `json:"month"`
	MaxRounds     int          `json:"max_rounds"`
	Phase         string       `json:"phase,omitempty"`
	EndedAt       time.Time    `json:"ended_at,omitempty"`
	Structure     int          `json:"structure"`
}

// SpendSplit is one provider's spend, by what it was for.
type SpendSplit struct {
	Provider string  `json:"provider"`
	LiveUSD  float64 `json:"live_usd"`
	PaperUSD float64 `json:"paper_usd"`
	OtherUSD float64 `json:"other_usd"`
}

func (e *Engine) SeasonSummary(ctx context.Context, uid string) (*SeasonSummary, error) {
	var s Season
	_, _ = e.Store.Setting(ctx, uid, "autopilot_season", &s)
	since := s.StartedAt
	if since.IsZero() {
		since = e.now().AddDate(0, 0, -30)
	}
	month := ai.MonthStart(e.now())
	from := since
	if month.Before(from) {
		from = month
	}
	rs, err := e.Store.Rounds(ctx, uid, from, "", 100000)
	if err != nil {
		return nil, err
	}
	out := &SeasonSummary{Season: s.Number, StartedAt: s.StartedAt, MaxRounds: s.Rounds(), Phase: s.Phase, EndedAt: s.EndedAt,
		Structure: loadLineup(ctx, e.Store, uid).Structure}
	live := map[string]bool{} // round id -> traded live
	inSeason := map[string]bool{}
	for _, r := range rs {
		live[r.ID] = r.LiveDealID != ""
		if r.CreatedAt.Before(since) || (s.Number > 0 && r.Season != s.Number) || r.Trigger == TriggerStrategy ||
			r.Trigger == TriggerChatGPTDirect {
			continue
		}
		inSeason[r.ID] = true
		out.Rounds++
		if r.Status == "running" && e.now().Sub(r.CreatedAt) < stuckAfter {
			out.RoundsRunning++
		}
		if r.LiveDealID != "" {
			out.LiveRounds++
		}
	}
	decs, err := e.Store.Decisions(ctx, uid, from, 1000000)
	if err != nil {
		return nil, err
	}
	byP := map[string]*SpendSplit{}
	for _, p := range []string{"google", "openai", "anthropic"} {
		byP[p] = &SpendSplit{Provider: p}
	}
	for _, d := range decs {
		isLive, inRound := live[d.CandidateID]
		if !d.CreatedAt.Before(since) && (!inRound || inSeason[d.CandidateID]) {
			switch {
			case !inRound:
				out.OtherUSD += d.CostUSD
			case isLive:
				out.LiveUSD += d.CostUSD
			default:
				out.PaperUSD += d.CostUSD
			}
		}
		if d.CreatedAt.Before(month) {
			continue
		}
		m := byP[d.Provider]
		if m == nil {
			m = &SpendSplit{Provider: d.Provider}
			byP[d.Provider] = m
		}
		switch {
		case !inRound:
			m.OtherUSD += d.CostUSD
		case isLive:
			m.LiveUSD += d.CostUSD
		default:
			m.PaperUSD += d.CostUSD
		}
	}
	for _, p := range []string{"google", "openai", "anthropic"} {
		m := byP[p]
		delete(byP, p)
		out.Month = append(out.Month, SpendSplit{Provider: p, LiveUSD: round(m.LiveUSD, 4), PaperUSD: round(m.PaperUSD, 4), OtherUSD: round(m.OtherUSD, 4)})
	}
	for _, m := range byP { // any other provider
		out.Month = append(out.Month, SpendSplit{Provider: m.Provider, LiveUSD: round(m.LiveUSD, 4), PaperUSD: round(m.PaperUSD, 4), OtherUSD: round(m.OtherUSD, 4)})
	}
	out.TotalUSD = round(out.LiveUSD+out.PaperUSD+out.OtherUSD, 4)
	out.LiveUSD, out.PaperUSD, out.OtherUSD = round(out.LiveUSD, 4), round(out.PaperUSD, 4), round(out.OtherUSD, 4)
	return out, nil
}
