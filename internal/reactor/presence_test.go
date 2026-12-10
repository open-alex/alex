package reactor_test

import (
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/reactor"
)

func TestPresenceAwareEscalationSuppression(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 8, 5, 0, 0, 0, time.UTC)
	pt := reactor.NewPresenceTracker(2 * time.Minute)

	// No presence recorded -> escalate.
	if esc, reason := pt.ShouldEscalate("owner", "m1", domain.GatePriorityNormal, now); !esc || reason != "no_recent_presence" {
		t.Fatalf("expected escalate with no_recent_presence, got esc=%v reason=%q", esc, reason)
	}

	// Owner actively viewing m1 -> suppress normal gate, but still escalate urgent SRE gate!
	pt.RecordHeartbeat("owner", "m1", now)
	if esc, reason := pt.ShouldEscalate("owner", "m1", domain.GatePriorityNormal, now.Add(30*time.Second)); esc || reason != "suppressed_owner_viewing_matter" {
		t.Fatalf("expected suppression while viewing m1, got esc=%v reason=%q", esc, reason)
	}
	if esc, reason := pt.ShouldEscalate("owner", "m1", domain.GatePriorityUrgent, now.Add(30*time.Second)); !esc || reason != "urgent_priority" {
		t.Fatalf("expected urgent gate to always escalate, got esc=%v reason=%q", esc, reason)
	}

	// After idle threshold -> escalate.
	if esc, reason := pt.ShouldEscalate("owner", "m1", domain.GatePriorityNormal, now.Add(3*time.Minute)); !esc || reason != "owner_idle" {
		t.Fatalf("expected owner_idle escalation, got esc=%v reason=%q", esc, reason)
	}
}
