package webapi

import (
	"net/http"
	"net/url"
	"strings"
	"sync/atomic"
	"time"

	"github.com/EfraHdz-git/tradingbud/internal/live"
)

// A test round for the floor: the same events a real round sends, played on
// a timer, so the floor can be tried without waiting for the market. Owner
// only, seen only by the owner's pages (never by public viewers), and nothing
// is stored or sent to the broker.

var demoSeq atomic.Int64

// demoRunning stops a second test round from starting while one plays.
var demoRunning atomic.Bool

func (a *API) demo(w http.ResponseWriter, r *http.Request) {
	u, owner := a.owner(r)
	if u == nil {
		http.Error(w, "sign in", http.StatusUnauthorized)
		return
	}
	if !owner {
		http.Error(w, "owner only", http.StatusForbidden)
		return
	}
	if !sameOrigin(r) {
		http.Error(w, "cross-site request refused", http.StatusForbidden)
		return
	}
	decision := strings.ToUpper(r.URL.Query().Get("decision"))
	switch decision {
	case "EXECUTE", "WAIT", "NO_TRADE":
	case "":
		decision = []string{"EXECUTE", "WAIT", "NO_TRADE"}[demoSeq.Load()%3]
	default:
		http.Error(w, "decision must be EXECUTE, WAIT or NO_TRADE", http.StatusBadRequest)
		return
	}
	epic := strings.ToUpper(r.URL.Query().Get("epic"))
	if epic == "" {
		epic = "GOLD"
	}
	if !demoRunning.CompareAndSwap(false, true) {
		http.Error(w, "a test round is already playing", http.StatusConflict)
		return
	}
	id := "demo_" + time.Now().UTC().Format("150405") + "_" + string(rune('a'+demoSeq.Add(1)%26))
	go func() {
		defer demoRunning.Store(false)
		a.playDemo(id, epic, decision, a.Pace)
	}()
	writeJSON(w, map[string]any{"round_id": id, "epic": epic, "decision": decision}, false)
}

// playDemo sends a round's events with pauses scaled by pace (1 = real time).
func (a *API) playDemo(id, epic, decision string, pace float64) {
	if pace <= 0 {
		pace = 1
	}
	send := func(typ string, data map[string]any) {
		data["round_id"], data["demo"] = id, true
		a.Hub.Publish(live.Event{Type: typ, Data: data}) // owner pages only
	}
	wait := func(s float64) { time.Sleep(time.Duration(s * pace * float64(time.Second))) }
	teams := []string{"gemini", "openai", "anthropic", "chatgpt"}
	providers := map[string]string{"gemini": "google", "openai": "openai", "anthropic": "anthropic", "chatgpt": "openai"}
	send("round.started", map[string]any{"epic": epic, "trigger": "test", "teams": teams})
	wait(4)
	for _, t := range teams[:3] {
		send("agent.done", map[string]any{"team": t, "role": "discovery", "provider": providers[t], "status": "ok"})
		wait(1.2)
	}
	wait(2)
	for _, t := range teams {
		send("agent.done", map[string]any{"team": t, "role": "confirmation", "provider": providers[t], "status": "ok"})
		wait(1)
	}
	send("round.proposals", map[string]any{"epic": epic, "proposals": []map[string]any{
		{"team": "gemini", "action": "BUY", "entry": "now", "valid": true},
		{"team": "openai", "action": "NONE", "entry": "", "valid": true},
		{"team": "anthropic", "action": "SELL", "entry": "wait", "valid": true},
		{"team": "chatgpt", "action": "BUY", "entry": "now", "valid": true},
	}})
	wait(6)
	for _, t := range teams[:3] {
		send("agent.done", map[string]any{"team": t, "role": "judge", "provider": providers[t], "status": "ok"})
		wait(1.2)
	}
	wait(2)
	for _, p := range []string{"google", "anthropic", "openai"} {
		send("agent.done", map[string]any{"team": "", "role": "committee", "provider": p, "status": "ok"})
		wait(1)
	}
	winner := map[string]string{"EXECUTE": "gemini", "WAIT": "anthropic", "NO_TRADE": "openai"}[decision]
	send("round.decided", map[string]any{"epic": epic, "decision": decision, "committee": "google", "winner_team": winner})
	wait(3)
	for _, p := range []string{"openai", "anthropic"} {
		send("agent.done", map[string]any{"team": "", "role": "evaluator", "provider": p, "status": "ok"})
	}
}

// sameOrigin refuses requests a browser sent from another site.
func sameOrigin(r *http.Request) bool {
	if s := r.Header.Get("Sec-Fetch-Site"); s != "" {
		return s == "same-origin"
	}
	o := r.Header.Get("Origin")
	if o == "" {
		return false
	}
	u, err := url.Parse(o)
	return err == nil && u.Host == r.Host
}
