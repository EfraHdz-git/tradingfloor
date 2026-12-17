package store

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"time"

	"github.com/go-webauthn/webauthn/webauthn"
)

// Secret returns a random token (shown once) and its stored hash.
func Secret() (token, hash string) {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	token = base64.RawURLEncoding.EncodeToString(b)
	return token, HashSecret(token)
}

func HashSecret(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// --- passkey users ---

// WAUser adapts a user and their passkeys to the webauthn library. The user
// handle is the user id.
type WAUser struct {
	User
	creds []webauthn.Credential
}

func (u *WAUser) WebAuthnID() []byte                         { return []byte(u.ID) }
func (u *WAUser) WebAuthnName() string                       { return u.DisplayName }
func (u *WAUser) WebAuthnDisplayName() string                { return u.DisplayName }
func (u *WAUser) WebAuthnCredentials() []webauthn.Credential { return u.creds }

// NewWAUser is a user that doesn't exist yet (during registration).
func NewWAUser(id, name string) *WAUser {
	return &WAUser{User: User{ID: id, DisplayName: name, Role: "member", Status: "active"}}
}

func (s *Store) WAUser(ctx context.Context, userID string) (*WAUser, error) {
	u, err := s.User(ctx, userID)
	if err != nil {
		return nil, err
	}
	if u.Status != "active" {
		return nil, ErrNotFound
	}
	rows, err := s.db.QueryContext(ctx, "SELECT credential_json FROM passkeys WHERE user_id = ?", userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	wu := &WAUser{User: *u}
	for rows.Next() {
		var data string
		if err := rows.Scan(&data); err != nil {
			return nil, err
		}
		var c webauthn.Credential
		if json.Unmarshal([]byte(data), &c) == nil {
			wu.creds = append(wu.creds, c)
		}
	}
	return wu, rows.Err()
}

// SaveCredential stores a new passkey or updates an existing one's counter.
func (s *Store) SaveCredential(ctx context.Context, userID string, c *webauthn.Credential) error {
	data, err := json.Marshal(c)
	if err != nil {
		return err
	}
	transports, _ := json.Marshal(c.Transport)
	id := base64.RawURLEncoding.EncodeToString(c.ID)
	now := s.now().Unix()
	_, err = s.db.ExecContext(ctx, `INSERT INTO passkeys (credential_id, user_id, public_key, sign_count, transports, credential_json, created_at, last_used_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(credential_id) DO UPDATE SET sign_count = excluded.sign_count, credential_json = excluded.credential_json,
		last_used_at = excluded.last_used_at WHERE passkeys.user_id = excluded.user_id`,
		id, userID, c.PublicKey, c.Authenticator.SignCount, string(transports), string(data), now, now)
	return err
}

// --- invites (registration) ---

// InviteRole checks an invite without using it up.
func (s *Store) InviteRole(ctx context.Context, code string) (string, error) {
	var role string
	err := s.db.QueryRowContext(ctx,
		`SELECT role FROM invites WHERE code_hash = ? AND revoked_at IS NULL AND expires_at > ? AND uses < max_uses`,
		hashCode(code), s.now().Unix()).Scan(&role)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrInviteInvalid
	}
	return role, err
}

// EnsureInvite creates an invite with a chosen code if no such invite exists
// (used for the bootstrap owner invite, whose code comes from Secret Manager).
func (s *Store) EnsureInvite(ctx context.Context, code, role string, ttl time.Duration) error {
	now := s.now()
	_, err := s.db.ExecContext(ctx, `INSERT INTO invites (code_hash, role, note, max_uses, expires_at, created_at)
		VALUES (?, ?, 'bootstrap', 1, ?, ?) ON CONFLICT(code_hash) DO NOTHING`, hashCode(code), role, now.Add(ttl).Unix(), now.Unix())
	return err
}

// --- browser sessions ---

func (s *Store) NewSession(ctx context.Context, userID string, ttl time.Duration) (string, error) {
	tok, hash := Secret()
	now := s.now()
	_, err := s.db.ExecContext(ctx, "INSERT INTO web_sessions VALUES (?, ?, ?, ?)", hash, userID, now.Add(ttl).Unix(), now.Unix())
	return tok, err
}

func (s *Store) SessionUser(ctx context.Context, token string) (*User, error) {
	var id string
	err := s.db.QueryRowContext(ctx, "SELECT user_id FROM web_sessions WHERE token_hash = ? AND expires_at > ?",
		HashSecret(token), s.now().Unix()).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	u, err := s.User(ctx, id)
	if err != nil || u.Status != "active" {
		return nil, ErrNotFound
	}
	return u, nil
}

func (s *Store) EndSession(ctx context.Context, token string) error {
	_, err := s.db.ExecContext(ctx, "DELETE FROM web_sessions WHERE token_hash = ?", HashSecret(token))
	return err
}

// --- OAuth 2.1 ---

type OAuthClient struct {
	ID           string   `json:"client_id"`
	Name         string   `json:"client_name"`
	RedirectURIs []string `json:"redirect_uris"`
}

func (s *Store) RegisterClient(ctx context.Context, name string, uris []string) (*OAuthClient, error) {
	c := &OAuthClient{ID: NewID("oc"), Name: name, RedirectURIs: uris}
	data, _ := json.Marshal(uris)
	_, err := s.db.ExecContext(ctx, "INSERT INTO oauth_clients VALUES (?, ?, ?, ?)", c.ID, name, string(data), s.now().Unix())
	return c, err
}

func (s *Store) Client(ctx context.Context, id string) (*OAuthClient, error) {
	c := &OAuthClient{ID: id}
	var uris string
	err := s.db.QueryRowContext(ctx, "SELECT name, redirect_uris FROM oauth_clients WHERE client_id = ?", id).Scan(&c.Name, &uris)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	_ = json.Unmarshal([]byte(uris), &c.RedirectURIs)
	return c, nil
}

type codeMeta struct {
	RedirectURI string `json:"redirect_uri"`
	Challenge   string `json:"challenge"`
}

// SaveCode stores an authorization code (hashed) with its PKCE challenge.
func (s *Store) SaveCode(ctx context.Context, clientID, userID, redirectURI, challenge string, ttl time.Duration) (string, error) {
	code, hash := Secret()
	meta, _ := json.Marshal(codeMeta{RedirectURI: redirectURI, Challenge: challenge})
	now := s.now()
	_, err := s.db.ExecContext(ctx, `INSERT INTO oauth_tokens (token_hash, kind, user_id, client_id, family_id, meta, expires_at, created_at)
		VALUES (?, 'code', ?, ?, '', ?, ?, ?)`, hash, userID, clientID, string(meta), now.Add(ttl).Unix(), now.Unix())
	return code, err
}

// TakeCode spends an authorization code; it works once, even if it fails.
func (s *Store) TakeCode(ctx context.Context, code, clientID string) (userID, redirectURI, challenge string, err error) {
	h := HashSecret(code)
	var meta string
	var exp int64
	err = s.db.QueryRowContext(ctx, `SELECT user_id, meta, expires_at FROM oauth_tokens WHERE token_hash = ? AND kind = 'code' AND client_id = ?`,
		h, clientID).Scan(&userID, &meta, &exp)
	_, _ = s.db.ExecContext(ctx, "DELETE FROM oauth_tokens WHERE token_hash = ? AND kind = 'code'", h)
	if err != nil || s.now().Unix() > exp {
		return "", "", "", ErrNotFound
	}
	var m codeMeta
	_ = json.Unmarshal([]byte(meta), &m)
	return userID, m.RedirectURI, m.Challenge, nil
}

// IssueTokens creates an access and a refresh token in a rotation family.
func (s *Store) IssueTokens(ctx context.Context, clientID, userID, family string, accessTTL, refreshTTL time.Duration) (access, refresh string, err error) {
	if family == "" {
		family = NewID("fam")
	}
	access, ah := Secret()
	refresh, rh := Secret()
	now := s.now()
	for _, t := range []struct {
		hash, kind string
		exp        time.Time
	}{{ah, "access", now.Add(accessTTL)}, {rh, "refresh", now.Add(refreshTTL)}} {
		if _, err := s.db.ExecContext(ctx, `INSERT INTO oauth_tokens (token_hash, kind, user_id, client_id, family_id, expires_at, created_at)
			VALUES (?, ?, ?, ?, ?, ?, ?)`, t.hash, t.kind, userID, clientID, family, t.exp.Unix(), now.Unix()); err != nil {
			return "", "", err
		}
	}
	return access, refresh, nil
}

// AccessUser resolves a live access token.
func (s *Store) AccessUser(ctx context.Context, token string) (userID string, expires time.Time, err error) {
	var exp int64
	err = s.db.QueryRowContext(ctx, `SELECT t.user_id, t.expires_at FROM oauth_tokens t JOIN users u ON u.id = t.user_id
		WHERE t.token_hash = ? AND t.kind = 'access' AND t.revoked_at IS NULL AND t.expires_at > ? AND u.status = 'active'`,
		HashSecret(token), s.now().Unix()).Scan(&userID, &exp)
	if errors.Is(err, sql.ErrNoRows) {
		return "", time.Time{}, ErrNotFound
	}
	return userID, time.Unix(exp, 0), err
}

var ErrRefreshReused = errors.New("refresh token reused")

// UseRefresh spends a refresh token. Presenting one that was already used
// means it was copied: the whole family is revoked.
func (s *Store) UseRefresh(ctx context.Context, token string) (userID, clientID, family string, err error) {
	h, now := HashSecret(token), s.now().Unix()
	var used, revoked sql.NullInt64
	var exp int64
	err = s.db.QueryRowContext(ctx, `SELECT user_id, client_id, family_id, expires_at, used_at, revoked_at FROM oauth_tokens
		WHERE token_hash = ? AND kind = 'refresh'`, h).Scan(&userID, &clientID, &family, &exp, &used, &revoked)
	if err != nil || exp <= now || revoked.Valid {
		return "", "", "", ErrNotFound
	}
	if used.Valid {
		_, _ = s.db.ExecContext(ctx, "UPDATE oauth_tokens SET revoked_at = ? WHERE family_id = ?", now, family)
		return userID, clientID, family, ErrRefreshReused
	}
	res, err := s.db.ExecContext(ctx, "UPDATE oauth_tokens SET used_at = ? WHERE token_hash = ? AND used_at IS NULL", now, h)
	if err != nil {
		return "", "", "", err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return "", "", "", ErrNotFound
	}
	return userID, clientID, family, nil
}
