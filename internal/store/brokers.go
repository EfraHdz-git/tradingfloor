package store

import (
	"context"
	"database/sql"
	"errors"
)

// BrokerAccount is a user's broker connection. Credentials are stored sealed
// (encrypted by the caller); this package never sees them in clear.
type BrokerAccount struct {
	ID          string
	UserID      string
	Broker      string
	Environment string // demo or live
	Label       string
	Sealed      string
}

// Purpose is the additional data a sealed credential is bound to.
func (a *BrokerAccount) Purpose() string { return "broker:" + a.UserID + ":" + a.ID }

// NewBrokerAccountID reserves an id so the caller can seal with the final purpose.
func NewBrokerAccountID() string { return NewID("acc") }

// SaveBrokerAccount stores (or replaces) a user's default broker account.
func (s *Store) SaveBrokerAccount(ctx context.Context, a *BrokerAccount) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	now := s.now().Unix()
	if _, err := tx.ExecContext(ctx, "UPDATE broker_accounts SET is_default = 0 WHERE user_id = ?", a.UserID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO broker_accounts (id, user_id, broker, environment, label, secret_ref, is_default, credentials_enc, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, 'db', 1, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET environment = excluded.environment, label = excluded.label, is_default = 1,
		credentials_enc = excluded.credentials_enc, updated_at = excluded.updated_at`,
		a.ID, a.UserID, a.Broker, a.Environment, a.Label, a.Sealed, now, now); err != nil {
		return err
	}
	return tx.Commit()
}

// DefaultBrokerAccount returns the user's default account, or ErrNotFound.
func (s *Store) DefaultBrokerAccount(ctx context.Context, userID string) (*BrokerAccount, error) {
	a := &BrokerAccount{UserID: userID}
	var label, sealed sql.NullString
	err := s.db.QueryRowContext(ctx, `SELECT id, broker, environment, label, credentials_enc FROM broker_accounts
		WHERE user_id = ? AND is_default = 1 AND credentials_enc IS NOT NULL`, userID).
		Scan(&a.ID, &a.Broker, &a.Environment, &label, &sealed)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	a.Label, a.Sealed = label.String, sealed.String
	return a, err
}
