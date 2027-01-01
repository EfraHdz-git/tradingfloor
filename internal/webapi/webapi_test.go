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
func (f *fakeEngine) HumanBoard(context.Context, string, time.Time) (*auto.HumanBoard, error) {
	return &auto.HumanBoard{}, nil
}
func (f *fakeEngine) SeasonSummary(context.Context, string) (*auto.SeasonSummary, error) {
	return &auto.SeasonSummary{Season: 1, Rounds: 3}, nil
}
func (f *fakeEngine) SeasonEnd(context.Context, string) (*auto.SeasonPlan, error) {
	return nil, store.ErrNotFound
}
func (f *fakeEngine) RequestNewSeason(context.Context, string, string) (string, error) {
	return "", nil
}
func (f *fakeEngine) Rounds(context.Context, string, int) ([]auto.RoundSummary, error) {
	return nil, nil
}
func (f *fakeEngine) RoundDetail(context.Context, string, string) (*auto.RoundDetail, error) {
	return nil, store.ErrNotFound
}
func (f *fakeEngine) EndSeasonNow(context.Context, string) (int, error)       { return 177, nil }
func (f *fakeEngine) RequestRuleOnly(context.Context, string) (string, error) { return "", nil }
func (f *fakeEngine) ShadowManager(context.Context, string) (*auto.ShadowScore, error) {
	return &auto.ShadowScore{}, nil
}
func (f *fakeEngine) RequestRiskLimits(context.Context, string, auto.RiskLimits) (string, error) {
	return "", nil
}
func (f *fakeEngine) SetLiveTimeLimit(context.Context, string, string, string) (*time.Time, error) {
	return nil, nil
}
func (f *fakeEngine) OwnerInterventions(context.Context, string) (*auto.Interventions, error) {
	return &auto.Interventions{}, nil
}
func (f *fakeEngine) ToriBoardFor(context.Context, string) (*auto.ToriBoard, error) {
	return &auto.ToriBoard{}, nil
}
func (f *fakeEngine) ToriChartFor(context.Context, string, string, string, time.Time, bool) (*auto.ToriChart, error) {
	return &auto.ToriChart{}, nil
}
func (f *fakeEngine) RequestSizes(context.Context, string, map[string]float64) (string, error) {
	return "", nil
}
func (f *fakeEngine) WatchPrices(string, string) (<-chan auto.Tick, func(), error) {
	return nil, nil, errors.New("no stream")
}
func (f *fakeEngine) Pause(context.Context, string, string) error                   { return nil }
func (f *fakeEngine) PaperOnly(context.Context, string, string) error               { return nil }
func (f *fakeEngine) RequestResume(context.Context, string, string) (string, error) { return "", nil }
func (f *fakeEngine) RequestSchedule(context.Context, string, auto.Schedule) (string, error) {
	return "", nil
}
func (f *fakeEngine) RoundsRunning(context.Context) (int, error) {
	return 2, nil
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
		return capital.Account{Currency: "MXN", Balance: 1780, Deposit: 1600, ProfitLoss: 180, Available: 1000},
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

func TestActivityIsPublicAndACountOnly(t *testing.T) {
	a, _ := newAPI(nil)
	mux := http.NewServeMux()
	a.Routes(mux)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/app/activity", nil))
	if w.Code != http.StatusOK || strings.TrimSpace(w.Body.String()) != `{"rounds_running":2}` {
		t.Fatalf("activity %d %s", w.Code, w.Body.String())
	}
}
