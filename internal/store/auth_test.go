package store

import (
	"context"
	"errors"
	"testing"
	"time"
)

func newUser(t *testing.T, s *Store) *User {
	t.Helper()
	ctx := context.Background()
	code, _ := s.CreateInvite(ctx, "", "owner", "", time.Hour, 1)
	u, err := s.RedeemInvite(ctx, code, "usr_test", "Owner")
	if err != nil {
		t.Fatal(err)
	}
	return u
}

func TestInviteRoleDoesNotConsume(t *testing.T) {
	ctx := context.Background()
	s := open(t)
	if err := s.EnsureInvite(ctx, "BOOTSTRAP-CODE-123", "owner", time.Hour); err != nil {
		t.Fatal(err)
	}
	s.EnsureInvite(ctx, "BOOTSTRAP-CODE-123", "owner", time.Hour) // idempotent
	for i := 0; i < 2; i++ {
		if role, err := s.InviteRole(ctx, "bootstrap-code-123"); err != nil || role != "owner" {
			t.Fatalf("check %d: %v %q", i, err, role)
		}
	}
	if _, err := s.RedeemInvite(ctx, "BOOTSTRAP-CODE-123", "", "Owner"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.InviteRole(ctx, "BOOTSTRAP-CODE-123"); !errors.Is(err, ErrInviteInvalid) {
		t.Fatalf("used invite still valid: %v", err)
	}
}

func TestOAuthCodeSingleUseAndTokens(t *testing.T) {
	ctx := context.Background()
	s := open(t)
	u := newUser(t, s)
	c, _ := s.RegisterClient(ctx, "Claude", []string{"https://claude.ai/api/mcp/auth_callback"})
	code, err := s.SaveCode(ctx, c.ID, u.ID, c.RedirectURIs[0], "challenge", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if uid, redir, ch, err := s.TakeCode(ctx, code, c.ID); err != nil || uid != u.ID || redir != c.RedirectURIs[0] || ch != "challenge" {
		t.Fatalf("take: %v %s %s %s", err, uid, redir, ch)
	}
	if _, _, _, err := s.TakeCode(ctx, code, c.ID); err == nil {
		t.Fatal("code reused")
	}
	access, refresh, err := s.IssueTokens(ctx, c.ID, u.ID, "", time.Hour, 24*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if uid, _, err := s.AccessUser(ctx, access); err != nil || uid != u.ID {
		t.Fatalf("access: %v", err)
	}
	if _, _, err := s.AccessUser(ctx, refresh); err == nil {
		t.Fatal("refresh token accepted as access token")
	}
}

func TestRefreshRotationRevokesFamilyOnReuse(t *testing.T) {
	ctx := context.Background()
	s := open(t)
	u := newUser(t, s)
	c, _ := s.RegisterClient(ctx, "ChatGPT", []string{"https://chatgpt.com/connector_platform_oauth_redirect"})
	access, refresh, _ := s.IssueTokens(ctx, c.ID, u.ID, "", time.Hour, 24*time.Hour)
	uid, cid, fam, err := s.UseRefresh(ctx, refresh)
	if err != nil || uid != u.ID || cid != c.ID {
		t.Fatalf("first use: %v", err)
	}
	access2, _, _ := s.IssueTokens(ctx, cid, uid, fam, time.Hour, 24*time.Hour)
	if _, _, _, err := s.UseRefresh(ctx, refresh); !errors.Is(err, ErrRefreshReused) {
		t.Fatalf("reuse not detected: %v", err)
	}
	for _, tok := range []string{access, access2} {
		if _, _, err := s.AccessUser(ctx, tok); err == nil {
			t.Fatal("family token still valid after reuse")
		}
	}
}

func TestSessions(t *testing.T) {
	ctx := context.Background()
	s := open(t)
	u := newUser(t, s)
	tok, _ := s.NewSession(ctx, u.ID, time.Hour)
	if got, err := s.SessionUser(ctx, tok); err != nil || got.ID != u.ID {
		t.Fatalf("session: %v", err)
	}
	s.EndSession(ctx, tok)
	if _, err := s.SessionUser(ctx, tok); err == nil {
		t.Fatal("ended session still valid")
	}
	s.db.Exec("UPDATE users SET status = 'disabled' WHERE id = ?", u.ID)
	tok2, _ := s.NewSession(ctx, u.ID, time.Hour)
	if _, err := s.SessionUser(ctx, tok2); err == nil {
		t.Fatal("disabled user's session accepted")
	}
}
