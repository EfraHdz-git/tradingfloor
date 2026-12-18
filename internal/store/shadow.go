package store

import (
	"context"
	"database/sql"
	"time"
)

// ShadowTrade is one decision of the shadow AI trader or its random control.
type ShadowTrade struct {
	ID           string     `json:"id"`
	RunID        string     `json:"run_id"`
	Arm          string     `json:"arm"`
	Epic         string     `json:"epic"`
	Action       string     `json:"action"`
	Entry        float64    `json:"entry,omitempty"`
	Stop         float64    `json:"stop,omitempty"`
	Target       float64    `json:"target,omitempty"`
	Spread       float64    `json:"spread,omitempty"`
	OpenedAt     time.Time  `json:"opened_at"`
	HoldUntil    *time.Time `json:"hold_until,omitempty"`
	Status       string     `json:"status"`
	Exit         *float64   `json:"exit,omitempty"`
	ExitReason   string     `json:"exit_reason,omitempty"`
	R            *float64   `json:"r,omitempty"`
	ClosedAt     *time.Time `json:"closed_at,omitempty"`
	CheckedUntil *time.Time `json:"-"`
	Confidence   float64    `json:"confidence,omitempty"`
	Reasoning    string     `json:"reasoning,omitempty"`
	InTokens     int        `json:"in_tokens,omitempty"`
	OutTokens    int        `json:"out_tokens,omitempty"`
	TwinID       string     `json:"twin_id,omitempty"`
}

func unix(t *time.Time) any {
	if t == nil {
		return nil
	}
	return t.Unix()
}

func (s *Store) SaveShadow(ctx context.Context, t *ShadowTrade) error {
	if t.ID == "" {
		t.ID = NewID("shd")
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO shadow_trades (id, run_id, arm, epic, action, entry, stop, target, spread,
		opened_at, hold_until, status, exit, exit_reason, r, closed_at, checked_until, confidence, reasoning, in_tokens,
		out_tokens, twin_id) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET status = excluded.status, exit = excluded.exit, exit_reason = excluded.exit_reason,
		r = excluded.r, closed_at = excluded.closed_at, checked_until = excluded.checked_until, twin_id = excluded.twin_id`,
		t.ID, t.RunID, t.Arm, t.Epic, t.Action, t.Entry, t.Stop, t.Target, t.Spread, t.OpenedAt.Unix(), unix(t.HoldUntil),
		t.Status, t.Exit, t.ExitReason, t.R, unix(t.ClosedAt), unix(t.CheckedUntil), t.Confidence, t.Reasoning,
		t.InTokens, t.OutTokens, nullable(t.TwinID))
	return err
}

// ShadowTrades lists decisions, newest first; status "" means all.
func (s *Store) ShadowTrades(ctx context.Context, status string, limit int) ([]ShadowTrade, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, run_id, arm, epic, action, COALESCE(entry, 0), COALESCE(stop, 0),
		COALESCE(target, 0), COALESCE(spread, 0), opened_at, hold_until, status, exit, COALESCE(exit_reason, ''), r, closed_at,
		checked_until, COALESCE(confidence, 0), reasoning, in_tokens, out_tokens, COALESCE(twin_id, '')
		FROM shadow_trades WHERE (? = '' OR status = ?) ORDER BY opened_at DESC, id LIMIT ?`, status, status, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ShadowTrade
	for rows.Next() {
		var t ShadowTrade
		var opened int64
		var hold, closed, checked sql.NullInt64
		var exit, r sql.NullFloat64
		if err := rows.Scan(&t.ID, &t.RunID, &t.Arm, &t.Epic, &t.Action, &t.Entry, &t.Stop, &t.Target, &t.Spread, &opened,
			&hold, &t.Status, &exit, &t.ExitReason, &r, &closed, &checked, &t.Confidence, &t.Reasoning, &t.InTokens,
			&t.OutTokens, &t.TwinID); err != nil {
			return nil, err
		}
		t.OpenedAt = time.Unix(opened, 0).UTC()
		tp := func(v sql.NullInt64) *time.Time {
			if !v.Valid {
				return nil
			}
			x := time.Unix(v.Int64, 0).UTC()
			return &x
		}
		t.HoldUntil, t.ClosedAt, t.CheckedUntil = tp(hold), tp(closed), tp(checked)
		if exit.Valid {
			t.Exit = &exit.Float64
		}
		if r.Valid {
			t.R = &r.Float64
		}
		out = append(out, t)
	}
	return out, rows.Err()
}
