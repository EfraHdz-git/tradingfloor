package store

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"os"
	"strings"
	"testing"
	"time"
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

func TestCopyFromSQLiteToPostgres(t *testing.T) {
	if os.Getenv("TEST_POSTGRES_DSN") == "" {
		t.Skip("TEST_POSTGRES_DSN not set")
	}
	ctx := context.Background()
	src, err := Open(ctx, ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer src.Close()
	code, _ := src.CreateInvite(ctx, "", "owner", "", time.Hour, 1)
	u, err := src.RedeemInvite(ctx, code, "", "Owner")
	if err != nil {
		t.Fatal(err)
	}
	tok, _ := src.NewSession(ctx, u.ID, time.Hour)
	// Litestream's bookkeeping tables are in the replicated file, not in our schema.
	if _, err := src.ExecSQL(ctx, `CREATE TABLE _litestream_seq (id INTEGER PRIMARY KEY, seq INTEGER)`); err != nil {
		t.Fatal(err)
	}
	_, _ = src.ExecSQL(ctx, `INSERT INTO _litestream_seq VALUES (1, 5)`)
	for i := 0; i < 3; i++ {
		_ = src.Audit(ctx, u.ID, "user", "test", map[string]int{"i": i})
	}
	_ = src.PutSetting(ctx, u.ID, "autopilot_state", map[string]string{"mode": "PAUSED"})
	r := &Round{UserID: u.ID, Season: 1, Epic: "GOLD", Trigger: "screener", Status: "decided", Labels: map[string]string{"A": "gemini"}}
	_ = src.SaveRound(ctx, r)
	_ = src.SaveProposal(ctx, &Proposal{RoundID: r.ID, UserID: u.ID, Season: 1, Team: "gemini", Epic: "GOLD", Action: "BUY",
		Valid: true, Winner: true, PaperStatus: "open"})

	dst := openTest(t)
	counts, err := dst.CopyFrom(ctx, src)
	if err != nil {
		t.Fatal(err)
	}
	if counts["users"] != 1 || counts["audit_log"] < 3 || counts["rounds"] != 1 || counts["proposals"] != 1 {
		t.Fatalf("counts %v", counts)
	}
	if got, err := dst.SessionUser(ctx, tok); err != nil || got.ID != u.ID {
		t.Fatalf("session after copy: %v", err)
	}
	if _, err := dst.VerifyAudit(ctx); err != nil {
		t.Fatalf("audit chain after copy: %v", err)
	}
	// New audit rows continue the sequence.
	if err := dst.Audit(ctx, u.ID, "user", "after", nil); err != nil {
		t.Fatal(err)
	}
	ps, _ := dst.Proposals(ctx, ProposalFilter{RoundID: r.ID})
	if len(ps) != 1 || !ps[0].Winner || !ps[0].Valid {
		t.Fatalf("proposal after copy %+v", ps)
	}
	if _, err := dst.CopyFrom(ctx, src); err == nil {
		t.Fatal("copying over existing data must be refused")
	}
}
