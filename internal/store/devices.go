package store

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/base32"
	"errors"
	"strings"
	"time"
)

// ErrDeviceLinkInvalid means the code is unknown, expired or already used.
var ErrDeviceLinkInvalid = errors.New("device code invalid, expired or already used")

// NormalizeDeviceCode accepts "k7qf-2mxd", "K7QF 2MXD" and the like.
func NormalizeDeviceCode(code string) string {
	return strings.Map(func(r rune) rune {
		if r == '-' || r == ' ' {
			return -1
		}
		return r
	}, strings.ToUpper(strings.TrimSpace(code)))
}

// CreateDeviceLink returns a one-time code (shown as XXXX-XXXX) that lets the
// user add a passkey on another device.
func (s *Store) CreateDeviceLink(ctx context.Context, userID string, ttl time.Duration) (string, time.Time, error) {
	b := make([]byte, 5)
	_, _ = rand.Read(b)
	code := base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(b) // 8 chars
	now := s.now()
	exp := now.Add(ttl)
	_, err := s.db.ExecContext(ctx, `INSERT INTO device_links (code_hash, user_id, expires_at, created_at) VALUES (?, ?, ?, ?)`,
		hashCode(code), userID, exp.Unix(), now.Unix())
	return code[:4] + "-" + code[4:], exp, err
}

// DeviceLinkUser returns the user a valid code belongs to, without using it.
func (s *Store) DeviceLinkUser(ctx context.Context, code string) (string, error) {
	var uid string
	err := s.db.QueryRowContext(ctx, `SELECT d.user_id FROM device_links d JOIN users u ON u.id = d.user_id
		WHERE d.code_hash = ? AND d.used_at IS NULL AND d.expires_at > ? AND u.status = 'active'`,
		hashCode(NormalizeDeviceCode(code)), s.now().Unix()).Scan(&uid)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrDeviceLinkInvalid
	}
	return uid, err
}

// UseDeviceLink consumes a code for this user, exactly once.
func (s *Store) UseDeviceLink(ctx context.Context, code, userID string) error {
	res, err := s.db.ExecContext(ctx, `UPDATE device_links SET used_at = ? WHERE code_hash = ? AND user_id = ?
		AND used_at IS NULL AND expires_at > ?`, s.now().Unix(), hashCode(NormalizeDeviceCode(code)), userID, s.now().Unix())
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return ErrDeviceLinkInvalid
	}
	return nil
}

// Passkey is a registered passkey, as the devices page shows it.
type Passkey struct {
	ID         string     `json:"id"`
	Device     string     `json:"device"`
	CreatedAt  time.Time  `json:"created_at"`
	LastUsedAt *time.Time `json:"last_used_at,omitempty"`
}

func (s *Store) SetPasskeyDevice(ctx context.Context, userID, credentialID, hint string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE passkeys SET device_hint = ? WHERE credential_id = ? AND user_id = ?`,
		hint, credentialID, userID)
	return err
}

func (s *Store) Passkeys(ctx context.Context, userID string) ([]Passkey, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT credential_id, COALESCE(device_hint, ''), created_at, last_used_at
		FROM passkeys WHERE user_id = ? ORDER BY created_at`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Passkey
	for rows.Next() {
		var p Passkey
		var created int64
		var used sql.NullInt64
		if err := rows.Scan(&p.ID, &p.Device, &created, &used); err != nil {
			return nil, err
		}
		if len(p.ID) > 10 {
			p.ID = p.ID[:10] + "…"
		}
		if p.Device == "" {
			p.Device = "first device"
		}
		p.CreatedAt = time.Unix(created, 0).UTC()
		if used.Valid {
			t := time.Unix(used.Int64, 0).UTC()
			p.LastUsedAt = &t
		}
		out = append(out, p)
	}
	return out, rows.Err()
}
