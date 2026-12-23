package store

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
)

// CopyFrom copies every table of an SQLite store into this (empty)
// PostgreSQL store, parents before children, and checks the row counts. It
// runs once, when production moves from SQLite to Cloud SQL.
func (s *Store) CopyFrom(ctx context.Context, src *Store) (map[string]int, error) {
	if s.db.dialect != Postgres || src.db.dialect != SQLite {
		return nil, errors.New("copy goes from SQLite to PostgreSQL")
	}
	var users int
	if err := s.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM users").Scan(&users); err != nil {
		return nil, err
	}
	if users > 0 {
		return nil, errors.New("the PostgreSQL database already has users: not copying over it")
	}
	all, err := sqliteTables(ctx, src)
	if err != nil {
		return nil, err
	}
	// Only TradingFloor's own tables (Litestream adds bookkeeping tables).
	var tables []string
	for _, t := range all {
		var n int
		if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM information_schema.tables WHERE table_schema = current_schema()
			AND table_name = ?`, t).Scan(&n); err != nil {
			return nil, err
		}
		if n == 1 {
			tables = append(tables, t)
		}
	}
	order, err := fkOrder(ctx, src, tables)
	if err != nil {
		return nil, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	counts := map[string]int{}
	for _, t := range order {
		cols, blobs, err := sqliteColumns(ctx, src, t)
		if err != nil {
			return nil, err
		}
		rows, err := src.db.QueryContext(ctx, `SELECT `+strings.Join(cols, ", ")+` FROM `+t)
		if err != nil {
			return nil, err
		}
		ins := `INSERT INTO ` + t + ` (` + strings.Join(cols, ", ") + `) VALUES (?` + strings.Repeat(", ?", len(cols)-1) + `)`
		n := 0
		for rows.Next() {
			vals := make([]any, len(cols))
			ptrs := make([]any, len(cols))
			for i := range vals {
				ptrs[i] = &vals[i]
			}
			if err := rows.Scan(ptrs...); err != nil {
				rows.Close()
				return nil, err
			}
			for i, v := range vals {
				if b, ok := v.([]byte); ok && !blobs[cols[i]] {
					vals[i] = string(b)
				}
			}
			if _, err := tx.ExecContext(ctx, ins, vals...); err != nil {
				rows.Close()
				return nil, fmt.Errorf("copy %s: %w", t, err)
			}
			n++
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, err
		}
		counts[t] = n
		// Serial columns continue after the copied values.
		for _, c := range cols {
			if t == "audit_log" && c == "seq" && n > 0 {
				if _, err := tx.ExecContext(ctx, `SELECT setval(pg_get_serial_sequence('audit_log', 'seq'), (SELECT MAX(seq) FROM audit_log))`); err != nil {
					return nil, err
				}
			}
		}
	}
	for t, want := range counts {
		var got int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM `+t).Scan(&got); err != nil {
			return nil, err
		}
		if got != want {
			return nil, fmt.Errorf("copy %s: %d rows in PostgreSQL, %d in SQLite", t, got, want)
		}
	}
	return counts, tx.Commit()
}

func sqliteTables(ctx context.Context, s *Store) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT name FROM sqlite_master WHERE type = 'table'
		AND name NOT LIKE 'sqlite_%' AND name != 'schema_migrations' ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, rows.Err()
}

func sqliteColumns(ctx context.Context, s *Store, table string) ([]string, map[string]bool, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT name, type FROM pragma_table_info('`+table+`') ORDER BY cid`)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	var cols []string
	blobs := map[string]bool{}
	for rows.Next() {
		var n, typ string
		if err := rows.Scan(&n, &typ); err != nil {
			return nil, nil, err
		}
		cols = append(cols, n)
		if strings.EqualFold(typ, "BLOB") {
			blobs[n] = true
		}
	}
	return cols, blobs, rows.Err()
}

// fkOrder sorts tables so each comes after the tables it references.
func fkOrder(ctx context.Context, s *Store, tables []string) ([]string, error) {
	deps := map[string][]string{}
	for _, t := range tables {
		rows, err := s.db.QueryContext(ctx, `SELECT "table" FROM pragma_foreign_key_list('`+t+`')`)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var ref string
			if err := rows.Scan(&ref); err != nil {
				rows.Close()
				return nil, err
			}
			if ref != t {
				deps[t] = append(deps[t], ref)
			}
		}
		rows.Close()
	}
	var out []string
	done := map[string]bool{}
	var visit func(t string, path map[string]bool) error
	visit = func(t string, path map[string]bool) error {
		if done[t] {
			return nil
		}
		if path[t] {
			return fmt.Errorf("foreign key cycle at %s", t)
		}
		path[t] = true
		refs := deps[t]
		sort.Strings(refs)
		for _, r := range refs {
			if err := visit(r, path); err != nil {
				return err
			}
		}
		delete(path, t)
		done[t] = true
		out = append(out, t)
		return nil
	}
	for _, t := range tables {
		if err := visit(t, map[string]bool{}); err != nil {
			return nil, err
		}
	}
	return out, nil
}
