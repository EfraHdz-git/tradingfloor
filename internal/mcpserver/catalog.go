package mcpserver

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/EfraHdz-git/tradingbud/internal/events"
)

// Catalog returns a fingerprint of every tool: name -> hash of its full
// definition (description, input and output schema, annotations).
func (s *Server) Catalog(ctx context.Context) (map[string]string, error) {
	ct, st := mcp.NewInMemoryTransports()
	ss, err := s.build().Connect(ctx, st, nil)
	if err != nil {
		return nil, err
	}
	defer ss.Close()
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "catalog", Version: "0"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		return nil, err
	}
	defer cs.Close()
	out := map[string]string{}
	for tl, err := range cs.Tools(ctx, nil) {
		if err != nil {
			return nil, err
		}
		b, _ := json.Marshal(tl)
		sum := sha256.Sum256(b)
		out[tl.Name] = hex.EncodeToString(sum[:8])
	}
	return out, nil
}

// Publisher sends updates to a user's assistant.
type Publisher interface {
	Publish(ctx context.Context, userID string, u events.Update) int
}

// AnnounceChanges tells each member whose assistant last saw a different set
// of tools what was added, changed or removed, so they refresh the connector.
// Members seen for the first time are recorded without a message.
func (s *Server) AnnounceChanges(ctx context.Context, pub Publisher, publicURL string) (int, error) {
	cur, err := s.Catalog(ctx)
	if err != nil {
		return 0, err
	}
	users, err := s.store.MemberIDs(ctx)
	if err != nil {
		return 0, err
	}
	sent := 0
	for _, uid := range users {
		prev := map[string]string{}
		found, err := s.store.Setting(ctx, uid, "seen_catalog", &prev)
		if err != nil {
			continue
		}
		if found {
			added, changed, removed := diff(prev, cur)
			if len(added)+len(changed)+len(removed) > 0 {
				var parts []string
				if len(added) > 0 {
					parts = append(parts, "New: "+strings.Join(added, ", ")+".")
				}
				if len(changed) > 0 {
					parts = append(parts, "Changed: "+strings.Join(changed, ", ")+".")
				}
				if len(removed) > 0 {
					parts = append(parts, "Removed: "+strings.Join(removed, ", ")+".")
				}
				text := "TradingFloor was updated. " + strings.Join(parts, " ") +
					" Refresh the TradingFloor connector (ChatGPT: Settings > Apps > TradingFloor > Refresh; Claude: reconnect it) " +
					"so the assistant sees the new tools."
				if pub != nil {
					pub.Publish(ctx, uid, events.Update{Kind: "server_updated", Title: "TradingFloor was updated", Text: text,
						Link: publicURL})
				}
				sent++
			}
		}
		if err := s.store.PutSetting(ctx, uid, "seen_catalog", cur); err != nil {
			return sent, fmt.Errorf("save catalog: %w", err)
		}
	}
	return sent, nil
}

func diff(prev, cur map[string]string) (added, changed, removed []string) {
	for n, h := range cur {
		if p, ok := prev[n]; !ok {
			added = append(added, n)
		} else if p != h {
			changed = append(changed, n)
		}
	}
	for n := range prev {
		if _, ok := cur[n]; !ok {
			removed = append(removed, n)
		}
	}
	sort.Strings(added)
	sort.Strings(changed)
	sort.Strings(removed)
	return
}
