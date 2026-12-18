package store

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestApprovalExpiresAndClaimsOnce(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	code, _ := s.CreateInvite(ctx, "", "owner", "", time.Hour, 1)
	u, _ := s.RedeemInvite(ctx, code, "", "Owner")
	a, err := s.CreateApproval(ctx, u.ID, "place_trade", map[string]any{"size": 1}, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.ClaimApproval(ctx, a.ID, "someone-else"); !errors.Is(err, ErrApprovalClosed) {
		t.Fatalf("other user claimed: %v", err)
	}
	if _, err := s.ClaimApproval(ctx, a.ID, u.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ClaimApproval(ctx, a.ID, u.ID); !errors.Is(err, ErrApprovalClosed) {
		t.Fatalf("claimed twice: %v", err)
	}
	old, _ := s.CreateApproval(ctx, u.ID, "place_trade", map[string]any{}, time.Minute)
	s.db.Exec(`UPDATE approvals SET expires_at = ? WHERE id = ?`, time.Now().Add(-time.Second).Unix(), old.ID)
	if got, _ := s.Approval(ctx, old.ID); got.Status != "expired" {
		t.Fatalf("status %s", got.Status)
	}
	if _, err := s.ClaimApproval(ctx, old.ID, u.ID); !errors.Is(err, ErrApprovalClosed) {
		t.Fatal("expired approval claimed")
	}
}
