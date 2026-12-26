package auto

import (
	"strings"
	"testing"

	"github.com/EfraHdz-git/tradingbud/internal/ai"
)

// A confirmer that only answered WAIT has verdicts: they are counted and
// explained, not reported as failed calls.
func TestConfirmerWaitsAreCounted(t *testing.T) {
	x := RoleStats{Role: "confirmation", Team: "openai", Model: "gpt-6.3-astra", Effort: "medium", Calls: 8, Waits: 8}
	ag := agentsOf(Team{Name: "openai", Confirmation: ai.Route{Provider: "openai", Model: "gpt-6.3-astra", Effort: "medium"}}, []RoleStats{x})
	c := ag[1]
	if !strings.Contains(c.Detail, "8 waited") || !strings.Contains(c.Note, "WAIT") {
		t.Fatalf("detail %q note %q", c.Detail, c.Note)
	}
}
