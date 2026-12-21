package store

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"os"
	"strings"
	"testing"
)

// openTest is SQLite in memory, or a fresh PostgreSQL schema when
// TEST_POSTGRES_DSN is set (same as storetest.Open, which this package
// can't import).
func openTest(t testing.TB) *Store {
	t.Helper()
	ctx := context.Background()
	dsn := os.Getenv("TEST_POSTGRES_DSN")
	if dsn == "" {
		s, err := Open(ctx, ":memory:")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { s.Close() })
		return s
	}
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	schema := "t_" + hex.EncodeToString(b)
	admin, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := admin.ExecContext(ctx, "CREATE SCHEMA "+schema); err != nil {
		t.Fatal(err)
	}
	sep := "?"
	if strings.Contains(dsn, "?") {
		sep = "&"
	}
	s, err := Open(ctx, dsn+sep+"search_path="+schema)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		s.Close()
		_, _ = admin.ExecContext(context.Background(), "DROP SCHEMA "+schema+" CASCADE")
		admin.Close()
	})
	return s
}

func TestRebind(t *testing.T) {
	q := `SELECT * FROM t WHERE a = ? AND b = 'x?y' AND c IN (?, ?)`
	if got := rebind(Postgres, q); got != `SELECT * FROM t WHERE a = $1 AND b = 'x?y' AND c IN ($2, $3)` {
		t.Fatal(got)
	}
	if got := rebind(SQLite, q); got != q {
		t.Fatal(got)
	}
	ddl := pgDDL("CREATE TABLE a (seq INTEGER PRIMARY KEY AUTOINCREMENT, n INTEGER NOT NULL, x REAL -- note\n)")
	if !strings.Contains(ddl, "BIGSERIAL PRIMARY KEY") || !strings.Contains(ddl, "n BIGINT") || !strings.Contains(ddl, "DOUBLE PRECISION") ||
		strings.Contains(ddl, "note") {
		t.Fatal(ddl)
	}
}
