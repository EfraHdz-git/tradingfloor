package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// AccessRequest is someone asking to join without an invite.
type AccessRequest struct {
	UserID    string    `json:"user_id"`
	Name      string    `json:"name"`
	Email     string    `json:"email"`
	Note      string    `json:"note,omitempty"`
	Status    string    `json:"status"`
	CreatedAt time.Time `json:"created_at"`
}

// MaxPendingRequests caps open requests, so the form can't fill the database.
const MaxPendingRequests = 50

var ErrTooManyRequests = errors.New("too many open access requests; try again later")

// RequestAccess creates a member account in pending state, with its request.
func (s *Store) RequestAccess(ctx context.Context, userID, name, email, note string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var n int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM access_requests WHERE status = 'pending'`).Scan(&n); err != nil {
		return err
	}
	if n >= MaxPendingRequests {
		return ErrTooManyRequests
	}
	now := s.now().Unix()
	if _, err := tx.ExecContext(ctx, `INSERT INTO users (id, display_name, role, status, created_at) VALUES (?, ?, 'member', 'active', ?)`,
		userID, name, now); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO access_requests (user_id, name, email, note, created_at) VALUES (?, ?, ?, ?, ?)`,
		userID, name, email, note, now); err != nil {
		return err
	}
	return tx.Commit()
}

// AccessStatus is "member" for full users, else the request status.
func (s *Store) AccessStatus(ctx context.Context, userID string) (string, error) {
	var st string
	err := s.db.QueryRowContext(ctx, `SELECT status FROM access_requests WHERE user_id = ?`, userID).Scan(&st)
	if errors.Is(err, sql.ErrNoRows) || st == "approved" {
		return "member", nil
	}
	return st, err
}

func (s *Store) AccessRequests(ctx context.Context, status string) ([]AccessRequest, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT user_id, name, email, note, status, created_at FROM access_requests
		WHERE (? = '' OR status = ?) ORDER BY created_at DESC LIMIT 100`, status, status)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []AccessRequest
	for rows.Next() {
		var r AccessRequest
		var created int64
		if err := rows.Scan(&r.UserID, &r.Name, &r.Email, &r.Note, &r.Status, &created); err != nil {
			return nil, err
		}
		r.CreatedAt = time.Unix(created, 0).UTC()
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *Store) AccessRequestFor(ctx context.Context, userID string) (*AccessRequest, error) {
	var r AccessRequest
	var created int64
	err := s.db.QueryRowContext(ctx, `SELECT user_id, name, email, note, status, created_at FROM access_requests WHERE user_id = ?`,
		userID).Scan(&r.UserID, &r.Name, &r.Email, &r.Note, &r.Status, &created)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	r.CreatedAt = time.Unix(created, 0).UTC()
	return &r, err
}

// DecideAccess approves or rejects a pending request. Rejecting disables the
// account and revokes its sessions and tokens.
func (s *Store) DecideAccess(ctx context.Context, userID string, approve bool) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	now := s.now().Unix()
	status := "rejected"
	if approve {
		status = "approved"
	}
	res, err := tx.ExecContext(ctx, `UPDATE access_requests SET status = ?, decided_at = ? WHERE user_id = ? AND status = 'pending'`,
		status, now, userID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return errors.New("no pending request for that user")
	}
	if !approve {
		for _, q := range []struct {
			sql  string
			args []any
		}{
			{`UPDATE users SET status = 'disabled' WHERE id = ?`, []any{userID}},
			{`UPDATE oauth_tokens SET revoked_at = ? WHERE user_id = ? AND revoked_at IS NULL`, []any{s.now().Unix(), userID}},
			{`DELETE FROM web_sessions WHERE user_id = ?`, []any{userID}},
		} {
			if _, err := tx.ExecContext(ctx, q.sql, q.args...); err != nil {
				return err
			}
		}
	}
	return tx.Commit()
}

// Owners lists active owners (who get access-request updates).
func (s *Store) Owners(ctx context.Context) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id FROM users WHERE role = 'owner' AND status = 'active'`)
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

// MemberIDs lists active users whose access is not pending or rejected.
func (s *Store) MemberIDs(ctx context.Context) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT u.id FROM users u LEFT JOIN access_requests r ON r.user_id = u.id
		WHERE u.status = 'active' AND (r.status IS NULL OR r.status = 'approved')`)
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
