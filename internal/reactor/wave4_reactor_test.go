package reactor_test

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/obs"
	"github.com/open-alex/alex/internal/reactor"
)

func TestTimerDeadLettersAfterMaxAttemptsWithSynctest(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		repo := newFakeOutboxRepo()
		var deadHookCalls atomic.Int32
		w := reactor.NewWorker(repo, obs.NewMetrics()).
			WithPollInterval(500 * time.Millisecond).
			WithRetryBackoff(1 * time.Second).
			WithOnTimerDeadLetter(func(_ context.Context, _ domain.Timer, _ string) {
				deadHookCalls.Add(1)
			})

		var calls atomic.Int32
		w.RegisterTimerHandler("thread.wakeup", func(_ context.Context, _ domain.Timer) error {
			calls.Add(1)
			return errors.New("persistent handler failure")
		})

		tmID := domain.NewID()
		_ = repo.ScheduleTimer(ctx, domain.DefaultAuthScope(), domain.Timer{
			ID:          tmID,
			Kind:        "thread.wakeup",
			FireAt:      time.Now().UTC().Add(500 * time.Millisecond),
			MaxAttempts: 3,
		})

		done := make(chan struct{})
		go func() {
			defer close(done)
			_ = w.Run(ctx)
		}()

		// Advance enough virtual time to cover all 3 attempts + backoff, plus extra idle time
		// to prove the timer NEVER loops again once dead-lettered.
		time.Sleep(2 * time.Minute)
		synctest.Wait()

		cancel()
		<-done

		if got := calls.Load(); got != 3 {
			t.Fatalf("expected exactly 3 attempts before dead-lettering, got %d", got)
		}
		if got := deadHookCalls.Load(); got != 1 {
			t.Fatalf("expected OnTimerDeadLetter called once, got %d", got)
		}
		repo.mu.Lock()
		tm := repo.timers[tmID]
		repo.mu.Unlock()
		if tm.State != domain.TimerStateDeadLetter {
			t.Fatalf("expected timer state dead_letter, got %s (last_error=%q)", tm.State, tm.LastError)
		}
	})
}

func TestTimerTransientNodeUnavailableDoesNotDeadLetterWithSynctest(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		repo := newFakeOutboxRepo()
		var deadHookCalls atomic.Int32
		w := reactor.NewWorker(repo, obs.NewMetrics()).
			WithPollInterval(1 * time.Second).
			WithRetryBackoff(1 * time.Second).
			WithTransientTimerDelay(60 * time.Second).
			WithOnTimerDeadLetter(func(_ context.Context, _ domain.Timer, _ string) {
				deadHookCalls.Add(1)
			})

		var calls atomic.Int32
		var nodeOnline atomic.Bool
		w.RegisterTimerHandler("thread.wakeup", func(_ context.Context, _ domain.Timer) error {
			calls.Add(1)
			if !nodeOnline.Load() {
				return fmt.Errorf("scheduler: %w", domain.ErrNodeNotOnline)
			}
			return nil
		})

		tmID := domain.NewID()
		_ = repo.ScheduleTimer(ctx, domain.DefaultAuthScope(), domain.Timer{
			ID:          tmID,
			Kind:        "thread.wakeup",
			FireAt:      time.Now().UTC().Add(time.Second),
			MaxAttempts: 5,
		})

		done := make(chan struct{})
		go func() {
			defer close(done)
			_ = w.Run(ctx)
		}()

		// Keep all nodes offline for 10 full minutes (>10 transient deferrals, well past max_attempts=5).
		time.Sleep(10 * time.Minute)
		synctest.Wait()

		if calls.Load() < 8 {
			t.Fatalf("expected multiple transient retries across 10m offline window, got %d", calls.Load())
		}
		if deadHookCalls.Load() != 0 {
			t.Fatalf("transient node unavailability must NEVER dead-letter timer, hook calls=%d", deadHookCalls.Load())
		}
		repo.mu.Lock()
		mid := repo.timers[tmID]
		repo.mu.Unlock()
		if mid.State == domain.TimerStateDeadLetter || mid.Attempts != 0 {
			t.Fatalf("expected timer still scheduled with attempts=0 while nodes offline, got state=%s attempts=%d", mid.State, mid.Attempts)
		}

		// Bring a node back online and advance 2 minutes -> timer MUST fire cleanly!
		nodeOnline.Store(true)
		time.Sleep(2 * time.Minute)
		synctest.Wait()

		cancel()
		<-done

		repo.mu.Lock()
		final := repo.timers[tmID]
		repo.mu.Unlock()
		if final.State != domain.TimerStateFired {
			t.Fatalf("expected timer fired once node recovered, got state=%s", final.State)
		}
	})
}

func TestNotificationPolicyEvictsStaleAndCapsKeys(t *testing.T) {
	t.Parallel()
	pol := reactor.NewNotificationPolicy(nil, reactor.NotificationPolicyConfig{
		Window:        time.Hour,
		MaxPerWindow:  10000,
		DedupCooldown: 60 * time.Second,
	})
	base := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)

	// Insert 4500 unique keys across 5000 seconds -> exercises both expired eviction and hard cap.
	for i := range 4500 {
		dec := pol.Evaluate(reactor.NotificationRequest{
			UserID:   "owner",
			MatterID: "m-1",
			DedupKey: fmt.Sprintf("key-%d", i),
			Priority: domain.GatePriorityUrgent,
		}, base.Add(time.Duration(i)*time.Second))
		if !dec.Deliver {
			t.Fatalf("expected delivery for unique key %d, got %+v", i, dec)
		}
	}
	// Most recent key must still be coalesced within its cooldown window (proves active keys weren't blindly wiped).
	recent := pol.Evaluate(reactor.NotificationRequest{
		UserID:   "owner",
		MatterID: "m-1",
		DedupKey: "key-4499",
		Priority: domain.GatePriorityUrgent,
	}, base.Add(4500*time.Second))
	if recent.Deliver || !recent.Coalesced {
		t.Fatalf("expected recent key to remain coalesced after eviction, got %+v", recent)
	}
}
