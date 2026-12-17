package store

import (
	"context"
	"errors"
	"testing"
	"time"
)

func open(t *testing.T) *Store {
	t.Helper()
	s, err := Open(context.Background(), ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func TestMigrationsAreIdempotent(t *testing.T) {
	s := open(t)
	if err := s.migrate(context.Background()); err != nil {
		t.Fatalf("second migrate: %v", err)
	}
	var v int
	s.db.QueryRow("SELECT MAX(version) FROM schema_migrations").Scan(&v)
	if v != len(migrations) {
		t.Fatalf("version %d, want %d", v, len(migrations))
	}
}

func TestInviteRedeemOnceAndExpire(t *testing.T) {
	ctx := context.Background()
	s := open(t)
	code, err := s.CreateInvite(ctx, "", "owner", "bootstrap", time.Hour, 1)
	if err != nil {
		t.Fatal(err)
	}
	u, err := s.RedeemInvite(ctx, " "+code+" ", "", "Efraim") // tolerant of spaces
	if err != nil || u.Role != "owner" {
		t.Fatalf("redeem: %v %+v", err, u)
	}
	if _, err := s.RedeemInvite(ctx, code, "", "Someone else"); !errors.Is(err, ErrInviteInvalid) {
		t.Fatalf("second use should fail, got %v", err)
	}
	expired, _ := s.CreateInvite(ctx, u.ID, "member", "", -time.Minute, 1)
	if _, err := s.RedeemInvite(ctx, expired, "", "Late"); !errors.Is(err, ErrInviteInvalid) {
		t.Fatalf("expired invite should fail, got %v", err)
	}
	if n, _ := s.CountUsers(ctx); n != 1 {
		t.Fatalf("users = %d, want 1", n)
	}
}

func TestAuditChainDetectsTampering(t *testing.T) {
	ctx := context.Background()
	s := open(t)
	for i := 0; i < 3; i++ {
		if err := s.Audit(ctx, "", "test", "event", map[string]int{"i": i}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.VerifyAudit(ctx); err != nil {
		t.Fatalf("clean chain: %v", err)
	}
	s.db.Exec("UPDATE audit_log SET detail = '{\"i\":99}' WHERE seq = 2")
	if seq, err := s.VerifyAudit(ctx); err == nil || seq != 2 {
		t.Fatalf("tampering not detected: seq=%d err=%v", seq, err)
	}
}
