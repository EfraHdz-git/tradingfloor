package mcpserver

import (
	"context"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/EfraHdz-git/tradingbud/internal/events"
	"github.com/EfraHdz-git/tradingbud/internal/store"
	"github.com/EfraHdz-git/tradingbud/internal/trading"
)

type rec struct{ got map[string][]events.Update }

func (r *rec) Publish(_ context.Context, uid string, u events.Update) int {
	r.got[uid] = append(r.got[uid], u)
	return 1
}

func TestAnnounceToolChanges(t *testing.T) {
	ctx := context.Background()
	st, _ := store.Open(ctx, ":memory:")
	defer st.Close()
	code, _ := st.CreateInvite(ctx, "", "owner", "", time.Hour, 1)
	u, _ := st.RedeemInvite(ctx, code, "", "Owner")
	_ = st.RequestAccess(ctx, "usr_pending", "Pat", "p@example.com", "")
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	s := New(st, oneBroker{&fakeBroker{}}, trading.New(st, oneBroker{&fakeBroker{}}, nil, "https://tb.example", log), log)
	r := &rec{got: map[string][]events.Update{}}

	cat, err := s.Catalog(ctx)
	if err != nil || len(cat) < 20 || cat["set_trailing_stop"] == "" {
		t.Fatalf("catalog %d %v", len(cat), err)
	}
	// First time: recorded quietly.
	if n, err := s.AnnounceChanges(ctx, r, "https://tb.example"); err != nil || n != 0 || len(r.got) != 0 {
		t.Fatalf("first run sent %d %v", n, err)
	}
	// Same tools: nothing.
	if n, _ := s.AnnounceChanges(ctx, r, ""); n != 0 {
		t.Fatal("announced without changes")
	}
	// Simulate an older version: one tool missing, one different, one gone since.
	old := map[string]string{}
	for k, v := range cat {
		old[k] = v
	}
	delete(old, "set_breakeven")
	old["get_updates"] = "different"
	old["old_tool"] = "x"
	_ = st.PutSetting(ctx, u.ID, "seen_catalog", old)
	n, err := s.AnnounceChanges(ctx, r, "https://tb.example")
	if err != nil || n != 1 || len(r.got[u.ID]) != 1 {
		t.Fatalf("sent %d %v %v", n, err, r.got)
	}
	text := r.got[u.ID][0].Text
	for _, want := range []string{"New: set_breakeven.", "Changed: get_updates.", "Removed: old_tool.", "Refresh"} {
		if !strings.Contains(text, want) {
			t.Errorf("missing %q in %q", want, text)
		}
	}
	if len(r.got["usr_pending"]) != 0 {
		t.Error("pending account was told")
	}
}
