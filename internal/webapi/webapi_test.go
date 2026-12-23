package webapi

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/EfraHdz-git/tradingbud/internal/auto"
	"github.com/EfraHdz-git/tradingbud/internal/capital"
	"github.com/EfraHdz-git/tradingbud/internal/live"
	"github.com/EfraHdz-git/tradingbud/internal/store"
)

type fakeEngine struct{ ownerCalls, publicCalls int }

func (f *fakeEngine) Scorecard(_ context.Context, owner bool) (*auto.Scorecard, error) {
	if owner {
		f.ownerCalls++
		return &auto.Scorecard{Teams: []auto.TeamMoney{{Team: "gemini", Total: -50, RealMoney: 120}}}, nil
	}
	f.publicCalls++
	return &auto.Scorecard{Teams: []auto.TeamMoney{{Team: "gemini", Total: -50}}}, nil
}
func (f *fakeEngine) FloorState(context.Context) (*auto.Floor, error) {
	return &auto.Floor{Mode: "LIVE"}, nil
}
func (f *fakeEngine) Tickers(context.Context) ([]auto.Ticker, error) {
	return []auto.Ticker{{Epic: "GOLD", Bid: 2650.5, ChangePct: 0.4}}, nil
}
func (f *fakeEngine) HumanBoard(context.Context, string, time.Time) (*auto.HumanBoard, error) {
	return &auto.HumanBoard{}, nil
}
func (f *fakeEngine) TodayRealized(context.Context) (float64, int, error) {
	return 42, 1, nil
}
func (f *fakeEngine) Status(context.Context, string) (*auto.StatusOut, error) {
	return &auto.StatusOut{Mode: "LIVE", OpenLive: []auto.LiveView{{DealID: "d1", Team: "gemini"}}}, nil
}

func newAPI(user *store.User) (*API, *fakeEngine) {
	fe := &fakeEngine{}
	stop, target := 2640.0, 2670.0
	cache := &live.AccountCache{Fetch: func(context.Context) (capital.Account, []capital.Position, error) {
		return capital.Account{Currency: "MXN", Balance: 1600, Available: 1000},
			[]capital.Position{{DealID: "d1", Epic: "GOLD", Direction: "BUY", Level: 2650, Bid: 2660, Offer: 2660.3,
				StopLevel: &stop, ProfitLevel: &target, UPL: 180}}, nil
	}}
	cache.Refresh(context.Background())
	a := &API{Engine: fe, Account: cache, Hub: live.NewHub(), Session: func(*http.Request) (*store.User, error) {
		if user == nil {
			return nil, errors.New("no session")
		}
		return user, nil
	}}
	return a, fe
}

func get(a *API, path string) *httptest.ResponseRecorder {
	mux := http.NewServeMux()
	a.Routes(mux)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
	return w
}

func TestDashboardIsOwnerOnly(t *testing.T) {
	anon, _ := newAPI(nil)
	if w := get(anon, "/api/app/dashboard"); w.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous dashboard: %d", w.Code)
	}
	guest, _ := newAPI(&store.User{ID: "u2", Role: "member"})
	if w := get(guest, "/api/app/dashboard"); w.Code != http.StatusForbidden {
		t.Fatalf("member dashboard: %d", w.Code)
	}
	owner, _ := newAPI(&store.User{ID: "u1", Role: "owner"})
	w := get(owner, "/api/app/dashboard")
	body := w.Body.String()
	if w.Code != http.StatusOK || !strings.Contains(body, `"team":"gemini"`) || !strings.Contains(body, `"balance":1600`) ||
		!strings.Contains(body, `"progress":0.5`) || !strings.Contains(body, `"realized":42`) {
		t.Fatalf("owner dashboard %d: %s", w.Code, body)
	}
}

func TestPublicScorecardHasNoRealMoney(t *testing.T) {
	anon, fe := newAPI(nil)
	w := get(anon, "/api/app/scorecard")
	if w.Code != http.StatusOK || strings.Contains(w.Body.String(), "real_money") || fe.ownerCalls != 0 {
		t.Fatalf("public scorecard: %s (owner calls %d)", w.Body.String(), fe.ownerCalls)
	}
	// Cached: a second request doesn't recompute.
	get(anon, "/api/app/scorecard")
	if fe.publicCalls != 1 {
		t.Fatalf("scorecard computed %d times", fe.publicCalls)
	}
	owner, _ := newAPI(&store.User{ID: "u1", Role: "owner"})
	if w := get(owner, "/api/app/scorecard"); !strings.Contains(w.Body.String(), `"real_money":120`) {
		t.Fatalf("owner scorecard: %s", w.Body.String())
	}
}

func TestProgress(t *testing.T) {
	s, tg := 2640.0, 2670.0
	cases := []struct {
		dir   string
		price float64
		want  float64
	}{{"BUY", 2660, 0.5}, {"BUY", 2645, -0.5}, {"BUY", 2700, 1}, {"SELL", 2660, -1}}
	for _, c := range cases {
		p := DashPosition{Direction: c.dir, Entry: 2650, Price: c.price, Stop: &s, Target: &tg}
		if c.dir == "SELL" {
			ss, tt := 2655.0, 2630.0
			p.Stop, p.Target = &ss, &tt
		}
		if got := progress(p); got != c.want {
			t.Fatalf("%s at %v: %v, want %v", c.dir, c.price, got, c.want)
		}
	}
}

func TestDemoRoundIsOwnerOnlyAndPrivate(t *testing.T) {
	post := func(a *API, site string) *httptest.ResponseRecorder {
		mux := http.NewServeMux()
		a.Routes(mux)
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPost, "/api/app/demo?decision=WAIT&epic=SILVER", nil)
		r.Header.Set("Sec-Fetch-Site", site)
		mux.ServeHTTP(w, r)
		return w
	}
	guest, _ := newAPI(&store.User{ID: "u2", Role: "member"})
	if w := post(guest, "same-origin"); w.Code != http.StatusForbidden {
		t.Fatalf("member started a test round: %d", w.Code)
	}
	owner, _ := newAPI(&store.User{ID: "u1", Role: "owner"})
	if w := post(owner, "cross-site"); w.Code != http.StatusForbidden {
		t.Fatalf("cross-site test round: %d", w.Code)
	}
	owner.Pace = 0.001
	pub, c1 := owner.Hub.Subscribe(false)
	defer c1()
	own, c2 := owner.Hub.Subscribe(true)
	defer c2()
	if w := post(owner, "same-origin"); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"decision":"WAIT"`) {
		t.Fatalf("owner test round: %d %s", w.Code, w.Body.String())
	}
	var types []string
	deadline := time.After(3 * time.Second)
	for done := false; !done; {
		select {
		case e := <-own:
			if e.Type == "account" {
				continue
			}
			types = append(types, e.Type)
			if e.Type == "round.decided" {
				if d := e.Data.(map[string]any); d["decision"] != "WAIT" || d["demo"] != true {
					t.Fatalf("decided %v", d)
				}
				done = true
			}
		case <-deadline:
			t.Fatalf("test round didn't finish: %v", types)
		}
	}
	if types[0] != "round.started" || len(types) < 10 {
		t.Fatalf("events %v", types)
	}
	select {
	case e := <-pub:
		t.Fatalf("a public viewer saw the test round: %s", e.Type)
	default:
	}
}
