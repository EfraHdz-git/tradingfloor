package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

// Subscription is an MCP Events webhook subscription.
type Subscription struct {
	ID, UserID, Name, URL, Secret, OldSecret string
	Args                                     map[string]any
	ExpiresAt                                time.Time
}

func (s *Store) SaveSubscription(ctx context.Context, sub *Subscription) error {
	args, _ := json.Marshal(sub.Args)
	_, err := s.db.ExecContext(ctx, `INSERT INTO event_subs (id, user_id, name, arguments, url, secret, old_secret, expires_at, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET secret = excluded.secret, old_secret = excluded.old_secret, expires_at = excluded.expires_at`,
		sub.ID, sub.UserID, sub.Name, string(args), sub.URL, sub.Secret, sub.OldSecret, sub.ExpiresAt.Unix(), time.Now().UTC().Unix())
	return err
}

func (s *Store) Subscription(ctx context.Context, id string) (*Subscription, error) {
	var sub Subscription
	var args string
	var exp int64
	err := s.db.QueryRowContext(ctx, `SELECT id, user_id, name, arguments, url, secret, old_secret, expires_at FROM event_subs WHERE id = ?`, id).
		Scan(&sub.ID, &sub.UserID, &sub.Name, &args, &sub.URL, &sub.Secret, &sub.OldSecret, &exp)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	_ = json.Unmarshal([]byte(args), &sub.Args)
	sub.ExpiresAt = time.Unix(exp, 0).UTC()
	return &sub, nil
}

// Subscriptions returns a user's live subscriptions.
func (s *Store) Subscriptions(ctx context.Context, userID string) ([]*Subscription, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id FROM event_subs WHERE user_id = ? AND expires_at > ?`, userID, time.Now().UTC().Unix())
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
	var out []*Subscription
	for _, id := range ids {
		if sub, err := s.Subscription(ctx, id); err == nil {
			out = append(out, sub)
		}
	}
	return out, nil
}

func (s *Store) DeleteSubscription(ctx context.Context, id string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM event_subs WHERE id = ?`, id)
	return err
}

// BrokerUserIDs lists active users with a connected broker account.
func (s *Store) BrokerUserIDs(ctx context.Context) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT DISTINCT b.user_id FROM broker_accounts b JOIN users u ON u.id = b.user_id
		WHERE u.status = 'active'`)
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

// StoredUpdate is an update kept for get_updates.
type StoredUpdate struct {
	ID        string          `json:"id"`
	Kind      string          `json:"kind"`
	Data      map[string]any  `json:"data"`
	Delivered int             `json:"delivered_to"`
	CreatedAt time.Time       `json:"created_at"`
}

func (s *Store) SaveUpdate(ctx context.Context, userID, kind string, data any, delivered int) error {
	raw, err := json.Marshal(data)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `INSERT INTO updates (id, user_id, kind, data, delivered, created_at) VALUES (?, ?, ?, ?, ?, ?)`,
		NewID("upd"), userID, kind, string(raw), delivered, time.Now().UTC().Unix())
	return err
}

// Updates returns a user's updates since t, newest first.
func (s *Store) Updates(ctx context.Context, userID string, since time.Time, limit int) ([]StoredUpdate, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, kind, data, delivered, created_at FROM updates
		WHERE user_id = ? AND created_at >= ? ORDER BY created_at DESC, id DESC LIMIT ?`, userID, since.Unix(), limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []StoredUpdate
	for rows.Next() {
		var u StoredUpdate
		var data string
		var created int64
		if err := rows.Scan(&u.ID, &u.Kind, &data, &u.Delivered, &created); err != nil {
			return nil, err
		}
		_ = json.Unmarshal([]byte(data), &u.Data)
		u.CreatedAt = time.Unix(created, 0).UTC()
		out = append(out, u)
	}
	return out, rows.Err()
}
