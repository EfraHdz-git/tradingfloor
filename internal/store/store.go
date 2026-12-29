// Package store is TradingFloor's database: schema migrations, users and
// invites, the hash-chained audit log, trading and autopilot records. It runs
// on PostgreSQL (Cloud SQL) in production and on SQLite in tests and locally.
package store

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base32"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"cloud.google.com/go/cloudsqlconn"
	"cloud.google.com/go/cloudsqlconn/postgres/pgxv5"
	_ "github.com/jackc/pgx/v5/stdlib" // PostgreSQL driver "pgx"
	_ "modernc.org/sqlite"             // pure Go driver; no CGO
)

type Store struct {
	db  *db
	now func() time.Time
	// OnEvent, when set, is told about every domain event as soon as it is
	// committed (in-process, for the live UI); Pub/Sub publishing is separate.
	OnEvent func(OutboxEvent)
}

// Dialect is the database in use (SQLite or Postgres).
func (s *Store) Dialect() string { return s.db.dialect }

var cloudSQLRegistered bool

// openPostgres opens PostgreSQL: "cloudsql:<connection name>?user=…&password=…&dbname=…"
// connects through the Cloud SQL Go connector (TLS, no IP allow-list);
// a postgres:// URL connects directly.
func openPostgres(ctx context.Context, dsn string) (*sql.DB, error) {
	if !strings.HasPrefix(dsn, "cloudsql:") {
		return sql.Open("pgx", dsn)
	}
	if !cloudSQLRegistered {
		if _, err := pgxv5.RegisterDriver("cloudsql-postgres", cloudsqlconn.WithLazyRefresh()); err != nil {
			return nil, err
		}
		cloudSQLRegistered = true
	}
	rest := strings.TrimPrefix(dsn, "cloudsql:")
	name, query, _ := strings.Cut(rest, "?")
	parts := []string{"host=" + name, "sslmode=disable"}
	for _, kv := range strings.Split(query, "&") {
		if k, v, ok := strings.Cut(kv, "="); ok && k != "" {
			parts = append(parts, k+"="+v)
		}
	}
	return sql.Open("cloudsql-postgres", strings.Join(parts, " "))
}

// Open opens (or creates) the database at path and applies pending migrations.
// Use ":memory:" in tests.
func Open(ctx context.Context, path string) (*Store, error) {
	if strings.HasPrefix(path, "cloudsql:") || strings.HasPrefix(path, "postgres://") || strings.HasPrefix(path, "postgresql://") {
		raw, err := openPostgres(ctx, path)
		if err != nil {
			return nil, err
		}
		raw.SetMaxOpenConns(10)
		raw.SetConnMaxIdleTime(5 * time.Minute)
		if err := raw.PingContext(ctx); err != nil {
			raw.Close()
			return nil, err
		}
		s := &Store{db: &db{DB: raw, dialect: Postgres}, now: time.Now}
		if err := s.migrate(ctx); err != nil {
			raw.Close()
			return nil, err
		}
		return s, nil
	}
	dsn := path
	if path != ":memory:" {
		dsn = "file:" + path + "?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)"
	}
	raw, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	raw.SetMaxOpenConns(1) // a single writer keeps SQLite simple and safe
	if _, err := raw.ExecContext(ctx, "PRAGMA foreign_keys = ON"); err != nil {
		return nil, err
	}
	s := &Store{db: &db{DB: raw, dialect: SQLite}, now: time.Now}
	if err := s.migrate(ctx); err != nil {
		raw.Close()
		return nil, err
	}
	return s, nil
}

func (s *Store) Close() error { return s.db.Close() }

func (s *Store) DB() *sql.DB { return s.db.DB }

func (s *Store) migrate(ctx context.Context) error {
	if _, err := s.db.ExecContext(ctx,
		"CREATE TABLE IF NOT EXISTS schema_migrations (version INTEGER PRIMARY KEY, applied_at INTEGER NOT NULL)"); err != nil {
		return err
	}
	var current int
	if err := s.db.QueryRowContext(ctx, "SELECT COALESCE(MAX(version), 0) FROM schema_migrations").Scan(&current); err != nil {
		return err
	}
	for v := current + 1; v <= len(migrations); v++ {
		tx, err := s.db.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		stmts := []string{migrations[v-1]}
		if s.db.dialect == Postgres {
			stmts = strings.Split(pgDDL(migrations[v-1]), ";")
		}
		for _, st := range stmts {
			if strings.TrimSpace(st) == "" {
				continue
			}
			if _, err := tx.ExecContext(ctx, st); err != nil {
				tx.Rollback()
				return fmt.Errorf("migration %d: %w", v, err)
			}
		}
		if _, err := tx.ExecContext(ctx, "INSERT INTO schema_migrations VALUES (?, ?)", v, s.now().Unix()); err != nil {
			tx.Rollback()
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
	}
	return nil
}

// NewID returns a random, URL-safe id with a readable prefix.
func NewID(prefix string) string {
	b := make([]byte, 10)
	_, _ = rand.Read(b)
	return prefix + "_" + strings.ToLower(base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(b))
}

func hashCode(code string) string {
	sum := sha256.Sum256([]byte(strings.ToUpper(strings.TrimSpace(code))))
	return hex.EncodeToString(sum[:])
}

type User struct {
	ID          string
	DisplayName string
	Role        string
	Status      string
}

var ErrNotFound = errors.New("not found")

func (s *Store) User(ctx context.Context, id string) (*User, error) {
	u := &User{}
	err := s.db.QueryRowContext(ctx, "SELECT id, display_name, role, status FROM users WHERE id = ?", id).
		Scan(&u.ID, &u.DisplayName, &u.Role, &u.Status)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return u, err
}

// CountUsers lets the server decide whether a bootstrap invite is needed.
func (s *Store) CountUsers(ctx context.Context) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM users").Scan(&n)
	return n, err
}

// CreateInvite stores a new invite and returns the plain code (shown once).
func (s *Store) CreateInvite(ctx context.Context, createdBy, role, note string, ttl time.Duration, maxUses int) (string, error) {
	b := make([]byte, 10)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	code := base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(b) // 16 chars
	var by any
	if createdBy != "" {
		by = createdBy
	}
	now := s.now()
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO invites (code_hash, created_by, role, note, max_uses, expires_at, created_at) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		hashCode(code), by, role, note, maxUses, now.Add(ttl).Unix(), now.Unix())
	return code, err
}

var ErrInviteInvalid = errors.New("invite code is invalid, expired or used up")

// RedeemInvite creates a user from a valid invite, atomically. userID is the
// id chosen when passkey registration began (it is the passkey's user handle);
// empty means generate one.
func (s *Store) RedeemInvite(ctx context.Context, code, userID, displayName string) (*User, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	h := hashCode(code)
	var role string
	res, err := tx.ExecContext(ctx,
		`UPDATE invites SET uses = uses + 1 WHERE code_hash = ? AND revoked_at IS NULL AND expires_at > ? AND uses < max_uses`,
		h, s.now().Unix())
	if err != nil {
		return nil, err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return nil, ErrInviteInvalid
	}
	if err := tx.QueryRowContext(ctx, "SELECT role FROM invites WHERE code_hash = ?", h).Scan(&role); err != nil {
		return nil, err
	}
	if userID == "" {
		userID = NewID("usr")
	}
	u := &User{ID: userID, DisplayName: displayName, Role: role, Status: "active"}
	if _, err := tx.ExecContext(ctx, "INSERT INTO users (id, display_name, role, status, created_at) VALUES (?, ?, ?, 'active', ?)",
		u.ID, u.DisplayName, u.Role, s.now().Unix()); err != nil {
		return nil, err
	}
	if _, err := tx.ExecContext(ctx, "INSERT INTO invite_redemptions VALUES (?, ?, ?)", h, u.ID, s.now().Unix()); err != nil {
		return nil, err
	}
	return u, tx.Commit()
}

// Audit appends an entry to the hash chain: hash = sha256(prev_hash | entry).
func (s *Store) Audit(ctx context.Context, userID, actor, action string, detail any) error {
	d, err := json.Marshal(detail)
	if err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	prev := ""
	err = tx.QueryRowContext(ctx, "SELECT hash FROM audit_log ORDER BY seq DESC LIMIT 1").Scan(&prev)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	now := s.now().Unix()
	sum := sha256.Sum256([]byte(fmt.Sprintf("%s|%s|%s|%s|%s|%d", prev, userID, actor, action, d, now)))
	var uid any
	if userID != "" {
		uid = userID
	}
	if _, err := tx.ExecContext(ctx,
		"INSERT INTO audit_log (user_id, actor, action, detail, prev_hash, hash, created_at) VALUES (?, ?, ?, ?, ?, ?, ?)",
		uid, actor, action, string(d), prev, hex.EncodeToString(sum[:]), now); err != nil {
		return err
	}
	return tx.Commit()
}

// VerifyAudit recomputes the chain and reports the first broken entry, if any.
func (s *Store) VerifyAudit(ctx context.Context) (int64, error) {
	rows, err := s.db.QueryContext(ctx,
		"SELECT seq, COALESCE(user_id, ''), actor, action, detail, prev_hash, hash, created_at FROM audit_log ORDER BY seq")
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	prev := ""
	for rows.Next() {
		var seq, at int64
		var uid, actor, action, detail, p, h string
		if err := rows.Scan(&seq, &uid, &actor, &action, &detail, &p, &h, &at); err != nil {
			return 0, err
		}
		sum := sha256.Sum256([]byte(fmt.Sprintf("%s|%s|%s|%s|%s|%d", prev, uid, actor, action, detail, at)))
		if p != prev || h != hex.EncodeToString(sum[:]) {
			return seq, fmt.Errorf("audit chain broken at entry %d", seq)
		}
		prev = h
	}
	return 0, rows.Err()
}

// SetClock replaces the store's clock (tests that run on a fixed time).
func (s *Store) SetClock(now func() time.Time) { s.now = now }
