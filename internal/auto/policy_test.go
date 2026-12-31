package auto

import (
	"testing"
	"time"
)

// Once-a-day rules reset at the market's daily close (22:00 UTC), not at
// midnight.
func TestMarketDayStart(t *testing.T) {
	for _, c := range []struct{ at, want string }{
		{"2026-12-30T21:59:00Z", "2026-12-29T22:00:00Z"},
		{"2026-12-30T22:00:00Z", "2026-12-30T22:00:00Z"},
		{"2026-12-31T00:46:00Z", "2026-12-30T22:00:00Z"},
		{"2026-12-30T19:16:00Z", "2026-12-29T22:00:00Z"},
	} {
		at, _ := time.Parse(time.RFC3339, c.at)
		if got := MarketDayStart(at).Format(time.RFC3339); got != c.want {
			t.Fatalf("%s: %s, want %s", c.at, got, c.want)
		}
	}
}
