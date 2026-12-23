package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"time"
)

// Human trade channels: the owner's own trades, apart from the autopilot.
const (
	ChannelUnclassified = "HUMAN_UNCLASSIFIED" // reconciled from the broker; intent not stated yet
	ChannelManual       = "HUMAN_MANUAL"       // independently initiated by the owner
	ChannelAIAssisted   = "HUMAN_AI_ASSISTED"  // executed by the owner from an AI proposal
)

// HumanEvent is one step of a human trade: opened, a stop or target change,
// closed, with who started it (owner, stop, target, system, broker).
type HumanEvent struct {
	At     time.Time `json:"at"`
	Action string    `json:"action"`
	By     string    `json:"by"`
	Detail string    `json:"detail,omitempty"`
}

// HumanNote is the owner's annotation.
type HumanNote struct {
	At   time.Time `json:"at"`
	Text string    `json:"text"`
}

// HumanTrade is one of the owner's own trades.
type HumanTrade struct {
	ID, UserID, DealID, Epic, Direction        string
	Size, RequestedSize, RecommendedSize       float64
	Entry, Stop, Target, Exit                  float64
	PnL                                        *float64
	Costs                                      float64
	Currency                                   string
	R                                          *float64
	Status, Channel, Origin                    string
	ProposalID, RoundID, Management, Rationale string
	Snapshot                                   string
	Compliance                                 map[string]any
	Events                                     []HumanEvent
	Notes                                      []HumanNote
	OpenedAt                                   time.Time
	ClosedAt                                   *time.Time
	CreatedAt, UpdatedAt                       time.Time
}

const humanCols = `id, user_id, deal_id, epic, direction, size, requested_size, recommended_size, entry, stop, target, exit,
	pnl, costs, currency, r, status, channel, origin, proposal_id, round_id, management, compliance, rationale, snapshot,
	events, notes, opened_at, closed_at, created_at, updated_at`

// SaveHumanTrade inserts or updates a human trade (one per deal).
func (s *Store) SaveHumanTrade(ctx context.Context, h *HumanTrade) error {
	now := s.now().UTC()
	if h.ID == "" {
		h.ID, h.CreatedAt = NewID("ht"), now
	}
	if h.Channel == "" {
		h.Channel = ChannelUnclassified
	}
	if h.Management == "" {
		h.Management = "manual"
	}
	h.UpdatedAt = now
	comp, _ := json.Marshal(orEmpty(h.Compliance))
	ev, _ := json.Marshal(h.Events)
	nt, _ := json.Marshal(h.Notes)
	if h.Events == nil {
		ev = []byte("[]")
	}
	if h.Notes == nil {
		nt = []byte("[]")
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO human_trades (`+humanCols+`) VALUES
		(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET size = excluded.size, requested_size = excluded.requested_size,
		recommended_size = excluded.recommended_size, entry = excluded.entry, stop = excluded.stop, target = excluded.target,
		exit = excluded.exit, pnl = excluded.pnl, costs = excluded.costs, currency = excluded.currency, r = excluded.r,
		status = excluded.status, channel = excluded.channel, origin = excluded.origin, proposal_id = excluded.proposal_id,
		round_id = excluded.round_id, management = excluded.management, compliance = excluded.compliance,
		rationale = excluded.rationale, snapshot = excluded.snapshot, events = excluded.events, notes = excluded.notes,
		closed_at = excluded.closed_at, updated_at = excluded.updated_at`,
		h.ID, h.UserID, h.DealID, h.Epic, h.Direction, h.Size, h.RequestedSize, h.RecommendedSize, h.Entry, h.Stop, h.Target,
		h.Exit, nullF(h.PnL), h.Costs, h.Currency, nullF(h.R), h.Status, h.Channel, h.Origin, h.ProposalID, h.RoundID,
		h.Management, string(comp), h.Rationale, h.Snapshot, string(ev), string(nt), h.OpenedAt.Unix(), unix(h.ClosedAt),
		h.CreatedAt.Unix(), h.UpdatedAt.Unix())
	return err
}

// nullF stores a missing number as NULL.
func nullF(p *float64) any {
	if p == nil {
		return nil
	}
	return *p
}

func orEmpty(m map[string]any) map[string]any {
	if m == nil {
		return map[string]any{}
	}
	return m
}

// HumanTrades are the owner's trades opened since t, newest first.
func (s *Store) HumanTrades(ctx context.Context, userID string, since time.Time) ([]*HumanTrade, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+humanCols+` FROM human_trades WHERE user_id = ? AND opened_at >= ?
		ORDER BY opened_at DESC`, userID, since.Unix())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*HumanTrade
	for rows.Next() {
		h, err := scanHuman(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, h)
	}
	return out, rows.Err()
}

// HumanTradeByDeal finds a human trade by the broker's deal id.
func (s *Store) HumanTradeByDeal(ctx context.Context, userID, dealID string) (*HumanTrade, error) {
	row := s.db.QueryRowContext(ctx, `SELECT `+humanCols+` FROM human_trades WHERE user_id = ? AND deal_id = ?`, userID, dealID)
	h, err := scanHuman(row)
	if err == sql.ErrNoRows {
		return nil, ErrNotFound
	}
	return h, err
}

type scanner interface{ Scan(dest ...any) error }

func scanHuman(r scanner) (*HumanTrade, error) {
	var h HumanTrade
	var pnl, rr sql.NullFloat64
	var closed sql.NullInt64
	var comp, ev, nt string
	var opened, created, updated int64
	if err := r.Scan(&h.ID, &h.UserID, &h.DealID, &h.Epic, &h.Direction, &h.Size, &h.RequestedSize, &h.RecommendedSize,
		&h.Entry, &h.Stop, &h.Target, &h.Exit, &pnl, &h.Costs, &h.Currency, &rr, &h.Status, &h.Channel, &h.Origin,
		&h.ProposalID, &h.RoundID, &h.Management, &comp, &h.Rationale, &h.Snapshot, &ev, &nt, &opened, &closed, &created,
		&updated); err != nil {
		return nil, err
	}
	if pnl.Valid {
		h.PnL = &pnl.Float64
	}
	if rr.Valid {
		h.R = &rr.Float64
	}
	if closed.Valid {
		t := time.Unix(closed.Int64, 0).UTC()
		h.ClosedAt = &t
	}
	_ = json.Unmarshal([]byte(comp), &h.Compliance)
	_ = json.Unmarshal([]byte(ev), &h.Events)
	_ = json.Unmarshal([]byte(nt), &h.Notes)
	h.OpenedAt, h.CreatedAt, h.UpdatedAt = time.Unix(opened, 0).UTC(), time.Unix(created, 0).UTC(), time.Unix(updated, 0).UTC()
	return &h, nil
}
