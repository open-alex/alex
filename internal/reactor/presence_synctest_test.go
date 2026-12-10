package reactor_test

import (
	"testing"
	"testing/synctest"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/reactor"
)

func TestPresenceTrackerIdleWindowSynctest(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		p := reactor.NewPresenceTracker(2 * time.Minute)

		// Before any heartbeat, normal gates escalate.
		esc, reason := p.ShouldEscalate("owner", "m-1", domain.GatePriorityNormal, time.Now())
		if !esc || reason != "no_recent_presence" {
			t.Fatalf("expected no_recent_presence escalation, got (%v, %q)", esc, reason)
		}

		// Owner actively viewing m-1 suppresses normal gates on m-1 and other matters.
		p.RecordHeartbeat("owner", "m-1", time.Now())
		esc, reason = p.ShouldEscalate("owner", "m-1", domain.GatePriorityNormal, time.Now())
		if esc || reason != "suppressed_owner_viewing_matter" {
			t.Fatalf("expected suppressed_owner_viewing_matter, got (%v, %q)", esc, reason)
		}
		esc, reason = p.ShouldEscalate("owner", "m-2", domain.GatePriorityNormal, time.Now())
		if esc || reason != "suppressed_owner_active_on_web" {
			t.Fatalf("expected suppressed_owner_active_on_web, got (%v, %q)", esc, reason)
		}

		// Urgent gates ALWAYS bypass presence suppression.
		esc, reason = p.ShouldEscalate("owner", "m-1", domain.GatePriorityUrgent, time.Now())
		if !esc || reason != "urgent_priority" {
			t.Fatalf("expected urgent_priority escalation, got (%v, %q)", esc, reason)
		}

		// Advance virtual clock past idle threshold (instant in synctest).
		time.Sleep(3 * time.Minute)
		esc, reason = p.ShouldEscalate("owner", "m-1", domain.GatePriorityNormal, time.Now())
		if !esc || reason != "owner_idle" {
			t.Fatalf("expected owner_idle after 3m virtual sleep, got (%v, %q)", esc, reason)
		}
	})
}
