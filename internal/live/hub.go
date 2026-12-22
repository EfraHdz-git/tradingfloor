// Package live pushes what happens to the web UI as it happens: autopilot
// activity for the floor (public, without money) and the owner's account
// (private), over server-sent events.
package live

import (
	"encoding/json"
	"fmt"
	"net/http"
	"sync"
	"time"
)

// Event is one update for the UI. Public events are shown to anyone (no
// money, sizes or reasoning); the others only to the signed-in owner.
type Event struct {
	Type   string    `json:"type"`
	At     time.Time `json:"at"`
	Public bool      `json:"-"`
	Data   any       `json:"data"`
}

type sub struct {
	owner bool
	ch    chan Event
}

// Hub fans events out to subscribers. A slow subscriber drops events
// rather than holding up the others.
type Hub struct {
	mu   sync.Mutex
	subs map[*sub]struct{}
	// last keeps the latest event of each "state" type (account, floor) so a
	// new page starts from the current state instead of waiting for a change.
	last map[string]Event
	now  func() time.Time
}

func NewHub() *Hub {
	return &Hub{subs: map[*sub]struct{}{}, last: map[string]Event{}, now: time.Now}
}

// stateful event types are replayed to new subscribers.
var stateful = map[string]bool{"account": true, "floor.state": true}

// Publish sends an event to every subscriber allowed to see it.
func (h *Hub) Publish(e Event) {
	if e.At.IsZero() {
		e.At = h.now().UTC()
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if stateful[e.Type] {
		h.last[e.Type] = e
	}
	for s := range h.subs {
		if !e.Public && !s.owner {
			continue
		}
		select {
		case s.ch <- e:
		default:
		}
	}
}

// Subscribe returns a channel of events (current state first) and a cancel.
func (h *Hub) Subscribe(owner bool) (<-chan Event, func()) {
	s := &sub{owner: owner, ch: make(chan Event, 64)}
	h.mu.Lock()
	for _, e := range h.last {
		if e.Public || owner {
			s.ch <- e
		}
	}
	h.subs[s] = struct{}{}
	h.mu.Unlock()
	return s.ch, func() {
		h.mu.Lock()
		delete(h.subs, s)
		h.mu.Unlock()
	}
}

// Subscribers is the number of open pages (for logs and tests).
func (h *Hub) Subscribers() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.subs)
}

// ServeSSE streams events to one page until it disconnects. Owners get
// everything; everyone else only public events.
func (h *Hub) ServeSSE(w http.ResponseWriter, r *http.Request, owner bool) {
	fl, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Accel-Buffering", "no")
	ch, cancel := h.Subscribe(owner)
	defer cancel()
	// Cloud Run ends a request at its timeout; the browser's EventSource
	// reconnects by itself. A comment every 20 s keeps proxies from closing it.
	ping := time.NewTicker(20 * time.Second)
	defer ping.Stop()
	fmt.Fprint(w, "retry: 3000\n\n")
	fl.Flush()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-ping.C:
			fmt.Fprint(w, ": ping\n\n")
			fl.Flush()
		case e := <-ch:
			b, err := json.Marshal(e)
			if err != nil {
				continue
			}
			fmt.Fprintf(w, "event: %s\ndata: %s\n\n", e.Type, b)
			fl.Flush()
		}
	}
}
