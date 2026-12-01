package core

import (
	"strings"
	"testing"
	"time"
)

func TestClaimConflictDetailNamesTheHolder(t *testing.T) {
	now := time.Date(2026, 11, 30, 11, 40, 0, 0, time.UTC)
	contact := now.Add(-2 * time.Minute)
	held := Attempt{ID: "AT-1", Executor: "runner-other", Unit: "analysis", Status: "running", LastContact: &contact, Lease: now.Add(20 * time.Minute)}

	other := claimConflictDetail("promise-tab", held, "runner-me", now)
	for _, want := range []string{"promise-tab", "another executor runner-other", "AT-1", "unit analysis", "lease until", "last contact", "do not start the same work in parallel"} {
		if !strings.Contains(other, want) {
			t.Fatalf("detail %q lacks %q", other, want)
		}
	}
	if strings.ContainsAny(other, "\r\n\x00") || len(other) > 500 {
		t.Fatalf("detail must fit the single-line remote error channel: %q", other)
	}

	self := claimConflictDetail("promise-tab", held, "runner-other", now)
	if !strings.Contains(self, "this runner") || !strings.Contains(self, "runner recover") {
		t.Fatalf("own attempt should point at recovery: %q", self)
	}

	expired := claimConflictDetail("promise-tab", held, "runner-me", now.Add(time.Hour))
	if !strings.Contains(expired, "lease expired") {
		t.Fatalf("expired lease should be called out: %q", expired)
	}
}
