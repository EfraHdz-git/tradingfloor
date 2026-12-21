package analytics

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/EfraHdz-git/tradingbud/internal/store"
	"github.com/EfraHdz-git/tradingbud/internal/store/storetest"
)

func TestExportCreatesTablesAndSendsChangedRows(t *testing.T) {
	ctx := context.Background()
	st := storetest.Open(t)
	defer st.Close()
	code, _ := st.CreateInvite(ctx, "", "owner", "", time.Hour, 1)
	u, _ := st.RedeemInvite(ctx, code, "", "Owner")
	_ = st.SaveDecision(ctx, &store.AgentDecision{UserID: u.ID, Agent: "gemini:discovery", Team: "gemini", Role: "discovery",
		Provider: "google", Model: "gemini-3.5-flash", Status: "ok", Output: map[string]any{"action": "NONE"}})
	r := &store.Round{UserID: u.ID, Season: 1, Epic: "GOLD", Trigger: "screener", Status: "decided", Labels: map[string]string{"A": "gemini"}}
	_ = st.SaveRound(ctx, r)
	p := &store.Proposal{RoundID: r.ID, UserID: u.ID, Season: 1, Team: "gemini", Epic: "GOLD", Action: "BUY", Valid: true, PaperStatus: "open"}
	_ = st.SaveProposal(ctx, p)

	var mu sync.Mutex
	created := map[string][]map[string]any{}
	inserted := map[string]int{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		path := r.URL.Path
		switch {
		case r.Method == http.MethodGet:
			w.WriteHeader(http.StatusNotFound)
		case r.Method == http.MethodPost && strings.HasSuffix(path, "/tables"):
			var b struct {
				TableReference struct{ TableID string } `json:"tableReference"`
				Schema         struct{ Fields []map[string]any }
			}
			_ = json.NewDecoder(r.Body).Decode(&b)
			created[b.TableReference.TableID] = b.Schema.Fields
			io.WriteString(w, "{}")
		case strings.HasSuffix(path, "/insertAll"):
			var b struct{ Rows []map[string]any }
			_ = json.NewDecoder(r.Body).Decode(&b)
			table := strings.Split(path, "/tables/")[1]
			inserted[strings.TrimSuffix(table, "/insertAll")] += len(b.Rows)
			io.WriteString(w, "{}")
		}
	}))
	defer srv.Close()
	x := New(st, "proj", "tradingbud")
	x.BaseURL = srv.URL
	x.TokenFn = func(context.Context) (string, error) { return "t", nil }
	x.OwnerID = func(context.Context) (string, error) { return u.ID, nil }
	rep := x.Run(ctx)
	if len(rep.Errors) > 0 {
		t.Fatal(rep.Errors)
	}
	if inserted["agent_decisions"] != 1 || inserted["rounds"] != 1 || inserted["proposals"] != 1 {
		t.Fatalf("inserted %v", inserted)
	}
	types := map[string]string{}
	for _, f := range created["proposals"] {
		types[f["name"].(string)] = f["type"].(string)
	}
	if types["created_at"] != "TIMESTAMP" || types["detail"] != "JSON" || types["entry"] != "FLOAT64" || types["reviews"] != "INT64" {
		t.Fatalf("schema %v", types)
	}
	// A closed proposal is exported again as a new version.
	time.Sleep(1100 * time.Millisecond)
	rr := 1.5
	p.PaperStatus, p.R = "closed", &rr
	_ = st.SaveProposal(ctx, p)
	rep = x.Run(ctx)
	if len(rep.Errors) > 0 || inserted["proposals"] < 2 {
		t.Fatalf("second pass %v %v", rep, inserted)
	}
}
