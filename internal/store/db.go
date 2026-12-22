package store

import (
	"context"
	"database/sql"
	"regexp"
	"strconv"
	"strings"
)

// The store runs on SQLite (tests, local) and PostgreSQL (Cloud SQL in
// production). Queries are written once with ? placeholders and integer
// booleans; for PostgreSQL the wrapper renumbers placeholders ($1, $2…) and
// passes booleans as integers, and migrations are translated by pgDDL.

const (
	SQLite   = "sqlite"
	Postgres = "postgres"
)

type db struct {
	*sql.DB
	dialect string
}

type tx struct {
	*sql.Tx
	dialect string
	events  []OutboxEvent // emitted in this transaction, announced after commit
}

// rebind turns ? into $n outside quoted strings (PostgreSQL only).
func rebind(dialect, q string) string {
	if dialect != Postgres || !strings.Contains(q, "?") {
		return q
	}
	var b strings.Builder
	n, quoted := 0, false
	for _, r := range q {
		switch {
		case r == '\'':
			quoted = !quoted
			b.WriteRune(r)
		case r == '?' && !quoted:
			n++
			b.WriteString("$" + strconv.Itoa(n))
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// args passes booleans as 0/1, as the schema stores them in integer columns.
func args(dialect string, a []any) []any {
	if dialect != Postgres {
		return a
	}
	out := make([]any, len(a))
	for i, v := range a {
		if bv, ok := v.(bool); ok {
			if bv {
				out[i] = int64(1)
			} else {
				out[i] = int64(0)
			}
			continue
		}
		out[i] = v
	}
	return out
}

func (d *db) ExecContext(ctx context.Context, q string, a ...any) (sql.Result, error) {
	return d.DB.ExecContext(ctx, rebind(d.dialect, q), args(d.dialect, a)...)
}

func (d *db) QueryContext(ctx context.Context, q string, a ...any) (*sql.Rows, error) {
	return d.DB.QueryContext(ctx, rebind(d.dialect, q), args(d.dialect, a)...)
}

func (d *db) QueryRowContext(ctx context.Context, q string, a ...any) *sql.Row {
	return d.DB.QueryRowContext(ctx, rebind(d.dialect, q), args(d.dialect, a)...)
}

func (d *db) BeginTx(ctx context.Context, opts *sql.TxOptions) (*tx, error) {
	t, err := d.DB.BeginTx(ctx, opts)
	if err != nil {
		return nil, err
	}
	return &tx{Tx: t, dialect: d.dialect}, nil
}

func (t *tx) ExecContext(ctx context.Context, q string, a ...any) (sql.Result, error) {
	return t.Tx.ExecContext(ctx, rebind(t.dialect, q), args(t.dialect, a)...)
}

func (t *tx) QueryContext(ctx context.Context, q string, a ...any) (*sql.Rows, error) {
	return t.Tx.QueryContext(ctx, rebind(t.dialect, q), args(t.dialect, a)...)
}

func (t *tx) QueryRowContext(ctx context.Context, q string, a ...any) *sql.Row {
	return t.Tx.QueryRowContext(ctx, rebind(t.dialect, q), args(t.dialect, a)...)
}

var (
	reAutoinc = regexp.MustCompile(`(?i)INTEGER\s+PRIMARY\s+KEY\s+AUTOINCREMENT`)
	reInteger = regexp.MustCompile(`(?i)\bINTEGER\b`)
	reReal    = regexp.MustCompile(`(?i)\bREAL\b`)
	reBlob    = regexp.MustCompile(`(?i)\bBLOB\b`)
	reComment = regexp.MustCompile(`--[^\n]*`)
)

// pgDDL translates a migration written for SQLite to PostgreSQL types.
func pgDDL(m string) string {
	m = reComment.ReplaceAllString(m, "")
	m = reAutoinc.ReplaceAllString(m, "BIGSERIAL PRIMARY KEY")
	m = reInteger.ReplaceAllString(m, "BIGINT")
	m = reReal.ReplaceAllString(m, "DOUBLE PRECISION")
	m = reBlob.ReplaceAllString(m, "BYTEA")
	return m
}

func (d *db) Exec(q string, a ...any) (sql.Result, error) {
	return d.ExecContext(context.Background(), q, a...)
}

func (d *db) Query(q string, a ...any) (*sql.Rows, error) {
	return d.QueryContext(context.Background(), q, a...)
}

func (d *db) QueryRow(q string, a ...any) *sql.Row {
	return d.QueryRowContext(context.Background(), q, a...)
}

// ExecSQL runs a statement written with ? placeholders on either database
// (maintenance and tests).
func (s *Store) ExecSQL(ctx context.Context, q string, a ...any) (sql.Result, error) {
	return s.db.ExecContext(ctx, q, a...)
}
