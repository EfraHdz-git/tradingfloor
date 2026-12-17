package capital

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

// fakeCapital mimics the Capital.com endpoints the client uses.
func fakeCapital(t *testing.T, logins *int) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/v1/session", func(w http.ResponseWriter, r *http.Request) {
		*logins++
		if r.Header.Get("X-CAP-API-KEY") != "key" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("CST", "cst-token")
		w.Header().Set("X-SECURITY-TOKEN", "sec-token")
		w.Write([]byte(`{}`))
	})
	authed := func(h http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("CST") != "cst-token" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			h(w, r)
		}
	}
	mux.HandleFunc("GET /api/v1/markets/NATURALGAS", authed(func(w http.ResponseWriter, _ *http.Request) {
		w.Write([]byte(`{"instrument":{"epic":"NATURALGAS","name":"Natural Gas","currency":"USD"},
		  "snapshot":{"marketStatus":"TRADEABLE","percentageChange":-8.39,"updateTime":"2026-12-17T12:00:00","updateTimeUTC":"2026-12-17T10:00:00","bid":3.1505,"offer":3.1555,"high":3.5,"low":3.1}}`))
	}))
	mux.HandleFunc("GET /api/v1/prices/NATURALGAS", authed(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("resolution") != "HOUR" {
			t.Errorf("resolution = %q", r.URL.Query().Get("resolution"))
		}
		w.Write([]byte(`{"prices":[{"snapshotTimeUTC":"2026-12-17T09:00:00","openPrice":{"bid":3.10,"ask":3.12},
		  "highPrice":{"bid":3.20,"ask":3.22},"lowPrice":{"bid":3.00,"ask":3.02},"closePrice":{"bid":3.15,"ask":3.17},"lastTradedVolume":42}]}`))
	}))
	mux.HandleFunc("GET /api/v1/positions", authed(func(w http.ResponseWriter, _ *http.Request) {
		w.Write([]byte(`{"positions":[{"position":{"dealId":"d1","direction":"SELL","size":150,"level":3.1505,"upl":-30.12,"currency":"USD","createdDateUTC":"2026-12-17T08:00:00"},
		  "market":{"epic":"NATURALGAS","instrumentName":"Natural Gas","bid":3.1555,"offer":3.1605}}]}`))
	}))
	return httptest.NewServer(mux)
}

func TestClientQuoteCandlesPositions(t *testing.T) {
	logins := 0
	srv := fakeCapital(t, &logins)
	defer srv.Close()
	c := New(srv.URL, Credentials{APIKey: "key", Identifier: "me@example.com", Password: "pw"})
	ctx := context.Background()

	q, err := c.Quote(ctx, "NATURALGAS")
	if err != nil || q.Bid != 3.1505 || q.MarketStatus != "TRADEABLE" || q.UpdateTimeUTC != "2026-12-17T10:00:00" {
		t.Fatalf("quote: %v %+v", err, q)
	}
	cs, err := c.Candles(ctx, "NATURALGAS", "HOUR", 10)
	if err != nil || len(cs) != 1 || cs[0].Close != 3.16 || cs[0].Time.Hour() != 9 {
		t.Fatalf("candles: %v %+v", err, cs)
	}
	ps, err := c.Positions(ctx)
	if err != nil || len(ps) != 1 || ps[0].Direction != "SELL" || ps[0].StopLevel != nil {
		t.Fatalf("positions: %v %+v", err, ps)
	}
	if logins != 1 {
		t.Fatalf("logins = %d, want 1 (session reused)", logins)
	}
}

func TestClientReloginOnExpiredSession(t *testing.T) {
	logins := 0
	srv := fakeCapital(t, &logins)
	defer srv.Close()
	c := New(srv.URL, Credentials{APIKey: "key"})
	ctx := context.Background()
	if _, err := c.Quote(ctx, "NATURALGAS"); err != nil {
		t.Fatal(err)
	}
	c.cst = "expired" // simulate Capital.com expiring the session
	if _, err := c.Quote(ctx, "NATURALGAS"); err != nil {
		t.Fatalf("after expiry: %v", err)
	}
	if logins != 2 {
		t.Fatalf("logins = %d, want 2", logins)
	}
}

func TestClientBadCredentials(t *testing.T) {
	logins := 0
	srv := fakeCapital(t, &logins)
	defer srv.Close()
	c := New(srv.URL, Credentials{APIKey: "wrong"})
	if _, err := c.Quote(context.Background(), "NATURALGAS"); err == nil {
		t.Fatal("expected an auth error")
	}
}
