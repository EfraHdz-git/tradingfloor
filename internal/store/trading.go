package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// Approval is an action that waits for the user's passkey. Its payload never
// changes after creation; the digest is checked again before it runs.
type Approval struct {
	ID        string          `json:"id"`
	UserID    string          `json:"-"`
	Action    string          `json:"action"`
	Payload   json.RawMessage `json:"payload"`
	Digest    string          `json:"digest"`
	Status    string          `json:"status"`
	Result    json.RawMessage `json:"result,omitempty"`
	ExpiresAt time.Time       `json:"expires_at"`
	DecidedAt *time.Time      `json:"decided_at,omitempty"`
	CreatedAt time.Time       `json:"created_at"`
}

// Digest is the SHA-256 of the action and its exact payload.
func Digest(action string, payload []byte) string {
	h := sha256.New()
	h.Write([]byte(action))
	h.Write([]byte{0})
	h.Write(payload)
	return hex.EncodeToString(h.Sum(nil))
}

func (s *Store) CreateApproval(ctx context.Context, userID, action string, payload any, ttl time.Duration) (*Approval, error) {
	raw, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	a := &Approval{ID: NewID("apr"), UserID: userID, Action: action, Payload: raw, Digest: Digest(action, raw),
		Status: "pending", ExpiresAt: now.Add(ttl), CreatedAt: now}
	_, err = s.db.ExecContext(ctx, `INSERT INTO approvals (id, user_id, action, payload, payload_digest, status, expires_at, created_at)
		VALUES (?, ?, ?, ?, ?, 'pending', ?, ?)`, a.ID, userID, action, string(raw), a.Digest, a.ExpiresAt.Unix(), now.Unix())
	if err != nil {
		return nil, err
	}
	return a, nil
}

// Approval returns an approval; a pending one past its expiry reads as expired.
func (s *Store) Approval(ctx context.Context, id string) (*Approval, error) {
	var a Approval
	var payload string
	var result sql.NullString
	var exp, created int64
	var decided sql.NullInt64
	err := s.db.QueryRowContext(ctx, `SELECT id, user_id, action, payload, payload_digest, status, result, expires_at, decided_at, created_at
		FROM approvals WHERE id = ?`, id).Scan(&a.ID, &a.UserID, &a.Action, &payload, &a.Digest, &a.Status, &result, &exp, &decided, &created)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	a.Payload = json.RawMessage(payload)
	if result.Valid {
		a.Result = json.RawMessage(result.String)
	}
	a.ExpiresAt, a.CreatedAt = time.Unix(exp, 0).UTC(), time.Unix(created, 0).UTC()
	if decided.Valid {
		t := time.Unix(decided.Int64, 0).UTC()
		a.DecidedAt = &t
	}
	if a.Status == "pending" && time.Now().After(a.ExpiresAt) {
		a.Status = "expired"
	}
	return &a, nil
}

var ErrApprovalClosed = errors.New("this request is no longer pending")

// ClaimApproval moves a pending, unexpired approval of this user to approved,
// exactly once, and checks that its payload is still the one approved.
func (s *Store) ClaimApproval(ctx context.Context, id, userID string) (*Approval, error) {
	now := time.Now().UTC().Unix()
	res, err := s.db.ExecContext(ctx, `UPDATE approvals SET status = 'approved', decided_at = ?
		WHERE id = ? AND user_id = ? AND status = 'pending' AND expires_at > ?`, now, id, userID, now)
	if err != nil {
		return nil, err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return nil, ErrApprovalClosed
	}
	a, err := s.Approval(ctx, id)
	if err != nil {
		return nil, err
	}
	if Digest(a.Action, a.Payload) != a.Digest {
		_ = s.FinishApproval(ctx, id, "failed", map[string]string{"error": "payload digest mismatch"})
		return nil, fmt.Errorf("approval %s: payload changed after it was shown", id)
	}
	return a, nil
}

// DenyApproval refuses a pending approval.
func (s *Store) DenyApproval(ctx context.Context, id string) error {
	res, err := s.db.ExecContext(ctx, `UPDATE approvals SET status = 'denied', decided_at = ? WHERE id = ? AND status = 'pending'`,
		time.Now().UTC().Unix(), id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return ErrApprovalClosed
	}
	return nil
}

// FinishApproval records the outcome of an approved action.
func (s *Store) FinishApproval(ctx context.Context, id, status string, result any) error {
	raw, _ := json.Marshal(result)
	_, err := s.db.ExecContext(ctx, `UPDATE approvals SET status = ?, result = ? WHERE id = ?`, status, string(raw), id)
	return err
}

// Setting reads a user's JSON setting into out; found is false when unset.
func (s *Store) Setting(ctx context.Context, userID, key string, out any) (bool, error) {
	var v string
	err := s.db.QueryRowContext(ctx, `SELECT value FROM settings WHERE user_id = ? AND key = ?`, userID, key).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, json.Unmarshal([]byte(v), out)
}

func (s *Store) PutSetting(ctx context.Context, userID, key string, v any) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `INSERT INTO settings (user_id, key, value, updated_at) VALUES (?, ?, ?, ?)
		ON CONFLICT (user_id, key) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at`,
		userID, key, string(raw), time.Now().UTC().Unix())
	return err
}

// Trade is a deal placed through TradingFloor.
type Trade struct {
	ID              string
	UserID          string
	BrokerAccountID string
	DealID          string
	Epic            string
	Direction       string
	Size            float64
	EntryPrice      float64
	StopLevel       *float64
	Currency        string
	Status          string
	Meta            any
}

func (s *Store) RecordTrade(ctx context.Context, t *Trade) error {
	if t.ID == "" {
		t.ID = NewID("trd")
	}
	meta, _ := json.Marshal(t.Meta)
	if t.Meta == nil {
		meta = []byte("{}")
	}
	now := time.Now().UTC().Unix()
	_, err := s.db.ExecContext(ctx, `INSERT INTO trades (id, user_id, broker_account_id, deal_id, epic, direction, size,
		entry_price, entry_at, stop_level, currency, status, source, meta, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 'mcp', ?, ?)
		ON CONFLICT (broker_account_id, deal_id) DO NOTHING`,
		t.ID, t.UserID, t.BrokerAccountID, t.DealID, t.Epic, t.Direction, t.Size, t.EntryPrice, now, t.StopLevel,
		t.Currency, t.Status, string(meta), now)
	return err
}

// MarkTradeClosed records that a TradingFloor-tracked deal was closed.
func (s *Store) MarkTradeClosed(ctx context.Context, userID, dealID string, exitPrice float64) error {
	_, err := s.db.ExecContext(ctx, `UPDATE trades SET status = 'closed', exit_price = ?, exit_at = ?
		WHERE user_id = ? AND deal_id = ? AND status = 'open'`, exitPrice, time.Now().UTC().Unix(), userID, dealID)
	return err
}

// TradesOpenedSince counts trades placed through TradingFloor since t.
func (s *Store) TradesOpenedSince(ctx context.Context, userID string, t time.Time) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM trades WHERE user_id = ? AND created_at >= ?`, userID, t.Unix()).Scan(&n)
	return n, err
}

// Alert is a one-shot price or profit condition on a position or market.
type Alert struct {
	ID        string     `json:"id"`
	UserID    string     `json:"-"`
	DealID    string     `json:"deal_id,omitempty"`
	Epic      string     `json:"epic,omitempty"`
	Kind      string     `json:"kind"` // profit_pct, loss_pct, price_above, price_below
	Threshold float64    `json:"threshold"`
	Status    string     `json:"status"`
	Note      string     `json:"note,omitempty"`
	FiredAt   *time.Time `json:"fired_at,omitempty"`
	CreatedAt time.Time  `json:"created_at"`
}

type alertMeta struct {
	Epic string `json:"epic,omitempty"`
	Note string `json:"note,omitempty"`
}

func (s *Store) CreateAlert(ctx context.Context, a *Alert) error {
	a.ID, a.Status, a.CreatedAt = NewID("alr"), "active", time.Now().UTC()
	meta, _ := json.Marshal(alertMeta{Epic: a.Epic, Note: a.Note})
	_, err := s.db.ExecContext(ctx, `INSERT INTO alerts (id, user_id, deal_id, kind, threshold, status, meta, created_at)
		VALUES (?, ?, ?, ?, ?, 'active', ?, ?)`, a.ID, a.UserID, nullable(a.DealID), a.Kind, a.Threshold, string(meta), a.CreatedAt.Unix())
	return err
}

func nullable(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// Alerts lists a user's alerts (all users when userID is empty), filtered by status if given.
func (s *Store) Alerts(ctx context.Context, userID, status string) ([]Alert, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, user_id, COALESCE(deal_id, ''), kind, threshold, status, fired_at, meta, created_at
		FROM alerts WHERE (? = '' OR user_id = ?) AND (? = '' OR status = ?) ORDER BY created_at DESC LIMIT 500`,
		userID, userID, status, status)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Alert
	for rows.Next() {
		var a Alert
		var fired sql.NullInt64
		var meta string
		var created int64
		if err := rows.Scan(&a.ID, &a.UserID, &a.DealID, &a.Kind, &a.Threshold, &a.Status, &fired, &meta, &created); err != nil {
			return nil, err
		}
		var m alertMeta
		_ = json.Unmarshal([]byte(meta), &m)
		a.Epic, a.Note, a.CreatedAt = m.Epic, m.Note, time.Unix(created, 0).UTC()
		if fired.Valid {
			t := time.Unix(fired.Int64, 0).UTC()
			a.FiredAt = &t
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// SetAlertStatus moves an active alert to fired or cancelled; false if it was not active.
func (s *Store) SetAlertStatus(ctx context.Context, userID, id, status string) (bool, error) {
	var fired any
	if status == "fired" {
		fired = time.Now().UTC().Unix()
	}
	res, err := s.db.ExecContext(ctx, `UPDATE alerts SET status = ?, fired_at = ? WHERE id = ? AND user_id = ? AND status = 'active'`,
		status, fired, id, userID)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n == 1, nil
}

// AlertUserIDs lists users who have active alerts.
func (s *Store) AlertUserIDs(ctx context.Context) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT DISTINCT user_id FROM alerts WHERE status = 'active'`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// PendingApprovals lists a user's unexpired pending approvals for an action.
func (s *Store) PendingApprovals(ctx context.Context, userID, action string) ([]*Approval, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id FROM approvals WHERE user_id = ? AND action = ? AND status = 'pending'
		AND expires_at > ? ORDER BY created_at DESC LIMIT 20`, userID, action, time.Now().UTC().Unix())
	if err != nil {
		return nil, err
	}
	var ids []string
	for rows.Next() {
		var id string
		if rows.Scan(&id) == nil {
			ids = append(ids, id)
		}
	}
	rows.Close()
	var out []*Approval
	for _, id := range ids {
		if a, err := s.Approval(ctx, id); err == nil && a.Status == "pending" {
			out = append(out, a)
		}
	}
	return out, nil
}

// PlacedTrade is a trade placed through TradingFloor (place_trade): what the
// owner asked for and what was approved.
type PlacedTrade struct {
	DealID, Epic, Direction string
	Size                    float64
	Meta                    map[string]any
	CreatedAt               time.Time
}

// PlacedTrades are the trades placed through TradingFloor since t, by deal id.
func (s *Store) PlacedTrades(ctx context.Context, userID string, since time.Time) (map[string]PlacedTrade, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT deal_id, epic, direction, size, meta, created_at FROM trades
		WHERE user_id = ? AND created_at >= ?`, userID, since.Unix())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]PlacedTrade{}
	for rows.Next() {
		var p PlacedTrade
		var meta string
		var c int64
		if err := rows.Scan(&p.DealID, &p.Epic, &p.Direction, &p.Size, &meta, &c); err != nil {
			return nil, err
		}
		_ = json.Unmarshal([]byte(meta), &p.Meta)
		p.CreatedAt = time.Unix(c, 0).UTC()
		out[p.DealID] = p
	}
	return out, rows.Err()
}
