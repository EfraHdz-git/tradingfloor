package auto

import (
	"context"
	"encoding/json"
	"math"
	"sort"
	"time"

	"github.com/EfraHdz-git/tradingbud/internal/store"
)

// The owner's interventions on the screener rule's live trades (decided
// 2026-12-30): the rule's paper trade for the same round is left untouched,
// so the live result minus the paper result is what the owner's hand
// (moving a stop, extending or removing the time limit, closing early)
// added or cost.

// Intervention is one live rule trade the owner changed.
type Intervention struct {
	RoundID string    `json:"round_id"`
	Epic    string    `json:"epic"`
	At      time.Time `json:"at"`
	LiveR   float64   `json:"live_r"`
	PaperR  float64   `json:"paper_r"`
	Value   float64   `json:"value_r"`
}

// Interventions is the owner's record against the untouched rule trades.
type Interventions struct {
	Rounds int            `json:"rounds"`
	Value  float64        `json:"value_r"`
	Helped int            `json:"helped"`
	Hurt   int            `json:"hurt"`
	Recent []Intervention `json:"recent"`
}

// interventionTolerance: a live result this close to the paper one (spread
// and slippage differ a little), closed within this long of it, is the
// rule's own exit, not the owner's.
const (
	interventionTolerance = 0.3
	interventionGap       = 5 * time.Minute
)

// OwnerInterventions compares the season's closed live rule trades with the
// rule's paper trades for the same rounds.
func (e *Engine) OwnerInterventions(ctx context.Context, uid string) (*Interventions, error) {
	var s Season
	_, _ = e.Store.Setting(ctx, uid, "autopilot_season", &s)
	ps, err := e.Store.Proposals(ctx, store.ProposalFilter{UserID: uid, Season: s.Number, Kind: store.KindRule})
	if err != nil {
		return nil, err
	}
	out := &Interventions{Recent: []Intervention{}}
	for _, p := range ps {
		if p.PaperStatus != "closed" || p.R == nil || !p.Winner {
			continue
		}
		r, err := e.Store.Round(ctx, p.RoundID)
		if err != nil || r.WinnerTeam != BaselineRule || r.LiveStatus != "closed" || r.LiveR == nil {
			continue
		}
		var d struct {
			NoLimit bool  `json:"live_no_time_limit"`
			Until   int64 `json:"live_hold_until"`
		}
		_ = json.Unmarshal(p.Detail, &d)
		changed := d.NoLimit || d.Until > 0 || math.Abs(*r.LiveR-*p.R) > interventionTolerance
		if !changed && r.LiveClosedAt != nil && p.ClosedAt != nil {
			gap := r.LiveClosedAt.Sub(*p.ClosedAt)
			changed = gap > interventionGap || gap < -interventionGap
		}
		if !changed {
			continue
		}
		v := round(*r.LiveR-*p.R, 3)
		out.Rounds++
		out.Value += v
		if v > 0 {
			out.Helped++
		} else if v < 0 {
			out.Hurt++
		}
		at := r.CreatedAt
		if r.LiveClosedAt != nil {
			at = *r.LiveClosedAt
		}
		out.Recent = append(out.Recent, Intervention{RoundID: r.ID, Epic: r.Epic, At: at, LiveR: *r.LiveR, PaperR: *p.R, Value: v})
	}
	sort.Slice(out.Recent, func(i, j int) bool { return out.Recent[i].At.After(out.Recent[j].At) })
	if len(out.Recent) > 8 {
		out.Recent = out.Recent[:8]
	}
	out.Value = round(out.Value, 3)
	return out, nil
}
