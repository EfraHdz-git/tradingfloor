package capital

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func tradingServer(t *testing.T, confirmStatus string, bodies *[]string) *Client {
	t.Helper()
	confirmCalls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/v1/session":
			w.Header().Set("CST", "c")
			w.Header().Set("X-SECURITY-TOKEN", "s")
		case strings.HasPrefix(r.URL.Path, "/api/v1/positions"):
			b, _ := io.ReadAll(r.Body)
			*bodies = append(*bodies, r.Method+" "+r.URL.Path+" "+string(b))
			w.Write([]byte(`{"dealReference":"o_1"}`))
		case r.URL.Path == "/api/v1/confirms/o_1":
			confirmCalls++
			if confirmCalls == 1 { // not ready yet
				w.WriteHeader(http.StatusNotFound)
				w.Write([]byte(`{"errorCode":"error.not-found.dealReference"}`))
				return
			}
			w.Write([]byte(`{"dealStatus":"` + confirmStatus + `","status":"OPEN","dealId":"D9","level":3.15,"size":100,
				"direction":"BUY","reason":"","affectedDeals":[{"dealId":"D9","status":"OPENED"}]}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	return New(srv.URL, Credentials{APIKey: "k", Identifier: "i", Password: "p"})
}

func TestOpenWaitsForConfirmation(t *testing.T) {
	var bodies []string
	c := tradingServer(t, "ACCEPTED", &bodies)
	stop := 3.0
	cf, err := c.Open(context.Background(), OrderRequest{Epic: "NATURALGAS", Direction: "BUY", Size: 100, StopLevel: &stop})
	if err != nil || cf.DealID != "D9" || cf.Level != 3.15 {
		t.Fatalf("%v %+v", err, cf)
	}
	var sent map[string]any
	json.Unmarshal([]byte(strings.SplitN(bodies[0], " ", 3)[2]), &sent)
	if sent["stopLevel"] != 3.0 || sent["direction"] != "BUY" || sent["profitLevel"] != nil {
		t.Fatalf("body %v", sent)
	}
}

func TestRejectedDealIsAnError(t *testing.T) {
	var bodies []string
	c := tradingServer(t, "REJECTED", &bodies)
	if _, err := c.Close(context.Background(), "D9"); err == nil || !strings.Contains(err.Error(), "rejected") {
		t.Fatalf("got %v", err)
	}
	if !strings.HasPrefix(bodies[0], "DELETE /api/v1/positions/D9") {
		t.Fatal(bodies)
	}
}

func TestUpdateLevelsOmitsRemovedStop(t *testing.T) {
	var bodies []string
	c := tradingServer(t, "ACCEPTED", &bodies)
	tp := 2.9
	if _, err := c.UpdateLevels(context.Background(), "D9", nil, &tp); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(bodies[0], "PUT ") || strings.Contains(bodies[0], "stopLevel") || !strings.Contains(bodies[0], `"profitLevel":2.9`) {
		t.Fatal(bodies[0])
	}
}

func TestSetTrailingBody(t *testing.T) {
	var bodies []string
	c := tradingServer(t, "ACCEPTED", &bodies)
	tp := 2.9
	if _, err := c.SetTrailing(context.Background(), "D9", 0.06, &tp); err != nil {
		t.Fatal(err)
	}
	var sent map[string]any
	json.Unmarshal([]byte(strings.SplitN(bodies[0], " ", 3)[2]), &sent)
	if !strings.HasPrefix(bodies[0], "PUT /api/v1/positions/D9") || sent["trailingStop"] != true || sent["stopDistance"] != 0.06 ||
		sent["profitLevel"] != 2.9 || sent["guaranteedStop"] != false || sent["stopLevel"] != nil {
		t.Fatal(bodies[0])
	}
}
