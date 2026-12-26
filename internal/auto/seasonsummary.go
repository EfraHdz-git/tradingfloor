package auto

import (
	"context"
	"time"
)

// SeasonSummary is where the season stands and what its AI calls cost, split
// by what each call was for: rounds that placed a live trade (and managing
// that trade), rounds that stayed on paper, and calls outside any round
// (scanning the market, reviews).
type SeasonSummary struct {
	Season        int       `json:"season"`
	StartedAt     time.Time `json:"started_at"`
	Rounds        int       `json:"rounds"`
	RoundsRunning int       `json:"rounds_running"`
	LiveRounds    int       `json:"live_rounds"`
	LiveUSD       float64   `json:"live_usd"`
	PaperUSD      float64   `json:"paper_usd"`
	OtherUSD      float64   `json:"other_usd"`
	TotalUSD      float64   `json:"total_usd"`
}

func (e *Engine) SeasonSummary(ctx context.Context, uid string) (*SeasonSummary, error) {
	var s Season
	_, _ = e.Store.Setting(ctx, uid, "autopilot_season", &s)
	since := s.StartedAt
	if since.IsZero() {
		since = e.now().AddDate(0, 0, -30)
	}
	rs, err := e.Store.Rounds(ctx, uid, since, "", 100000)
	if err != nil {
		return nil, err
	}
	out := &SeasonSummary{Season: s.Number, StartedAt: s.StartedAt}
	kind := map[string]bool{} // round id -> traded live
	for _, r := range rs {
		if s.Number > 0 && r.Season != s.Number {
			continue
		}
		out.Rounds++
		if r.Status == "running" {
			out.RoundsRunning++
		}
		live := r.LiveDealID != ""
		if live {
			out.LiveRounds++
		}
		kind[r.ID] = live
	}
	decs, err := e.Store.Decisions(ctx, uid, since, 1000000)
	if err != nil {
		return nil, err
	}
	for _, d := range decs {
		live, inRound := kind[d.CandidateID]
		switch {
		case !inRound:
			out.OtherUSD += d.CostUSD
		case live:
			out.LiveUSD += d.CostUSD
		default:
			out.PaperUSD += d.CostUSD
		}
	}
	out.TotalUSD = round(out.LiveUSD+out.PaperUSD+out.OtherUSD, 4)
	out.LiveUSD, out.PaperUSD, out.OtherUSD = round(out.LiveUSD, 4), round(out.PaperUSD, 4), round(out.OtherUSD, 4)
	return out, nil
}
