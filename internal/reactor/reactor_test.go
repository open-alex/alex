package reactor_test

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/obs"
	"github.com/open-alex/alex/internal/reactor"
)

// fakeOutboxRepo is an in-memory OutboxTimerRepo designed for Go 1.27 testing/synctest bubbles
// (zero external disk/network I/O, deterministic virtual clock).
type fakeOutboxRepo struct {
	mu          sync.Mutex
	outbox      map[string]domain.OutboxTask
	timers      map[string]domain.Timer
	firstFailed map[string]time.Time
}

func newFakeOutboxRepo() *fakeOutboxRepo {
	return &fakeOutboxRepo{
		outbox:      make(map[string]domain.OutboxTask),
		timers:      make(map[string]domain.Timer),
		firstFailed: make(map[string]time.Time),
	}
}

func (f *fakeOutboxRepo) EnqueueOutbox(_ context.Context, _ domain.AuthScope, task domain.OutboxTask) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	task.State = domain.OutboxStateScheduled
	f.outbox[task.ID] = task
	return nil
}

func (f *fakeOutboxRepo) LeaseDueOutbox(_ context.Context, now time.Time, leaseTTL time.Duration, _ int) ([]domain.OutboxTask, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var due []domain.OutboxTask
	for id, t := range f.outbox {
		if (t.State == domain.OutboxStateScheduled && !t.RunAt.After(now)) ||
			(t.State == domain.OutboxStateLeased && t.LeasedUntil != nil && !t.LeasedUntil.After(now)) {
			until := now.Add(leaseTTL)
			t.State = domain.OutboxStateLeased
			t.LeasedUntil = &until
			t.Attempts++
			f.outbox[id] = t
			due = append(due, t)
		}
	}
	return due, nil
}

func (f *fakeOutboxRepo) MarkOutboxFired(_ context.Context, id string, _ time.Time) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	t := f.outbox[id]
	t.State = domain.OutboxStateFired
	f.outbox[id] = t
	return nil
}

func (f *fakeOutboxRepo) RetryOrDeadLetterOutbox(_ context.Context, id string, nextRunAt time.Time, errMsg string, _ time.Time) (domain.OutboxState, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	t := f.outbox[id]
	t.LastError = errMsg
	t.LeasedUntil = nil
	if t.Attempts >= t.MaxAttempts {
		t.State = domain.OutboxStateDeadLetter
	} else {
		t.State = domain.OutboxStateScheduled
		t.RunAt = nextRunAt
	}
	f.outbox[id] = t
	return t.State, nil
}

func (f *fakeOutboxRepo) CountDeadLetters(_ context.Context, _ domain.AuthScope) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var n int64
	for _, t := range f.outbox {
		if t.State == domain.OutboxStateDeadLetter {
			n++
		}
	}
	return n, nil
}

func (f *fakeOutboxRepo) ScheduleTimer(_ context.Context, _ domain.AuthScope, timer domain.Timer) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	timer.State = domain.TimerStateScheduled
	f.timers[timer.ID] = timer
	return nil
}

func (f *fakeOutboxRepo) TimerPending(_ context.Context, scope domain.AuthScope, id string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	tm, ok := f.timers[id]
	return ok && tm.TenantID == scope.TenantID && (tm.State == domain.TimerStateScheduled || tm.State == domain.TimerStateLeased), nil
}

func (f *fakeOutboxRepo) ListScheduledTimers(_ context.Context, _ domain.AuthScope, kind string, _ int) ([]domain.Timer, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []domain.Timer
	for _, tm := range f.timers {
		if (kind == "" || tm.Kind == kind) && (tm.State == domain.TimerStateScheduled || tm.State == domain.TimerStateLeased) {
			out = append(out, tm)
		}
	}
	return out, nil
}

func (f *fakeOutboxRepo) CancelTimerByID(_ context.Context, _ domain.AuthScope, id string, _ time.Time) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	tm, ok := f.timers[id]
	if !ok || (tm.State != domain.TimerStateScheduled && tm.State != domain.TimerStateLeased) {
		return false, nil
	}
	tm.State = domain.TimerStateCanceled
	f.timers[id] = tm
	return true, nil
}

func (f *fakeOutboxRepo) CancelTimersByKey(_ context.Context, _ domain.AuthScope, cancelOnKey string, _ time.Time) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var n int64
	for id, tm := range f.timers {
		if tm.CancelOnKey == cancelOnKey && (tm.State == domain.TimerStateScheduled || tm.State == domain.TimerStateLeased) {
			tm.State = domain.TimerStateCanceled
			f.timers[id] = tm
			n++
		}
	}
	return n, nil
}

func (f *fakeOutboxRepo) LeaseDueTimers(_ context.Context, now time.Time, leaseTTL time.Duration, _ int) ([]domain.Timer, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var due []domain.Timer
	for id, tm := range f.timers {
		if tm.State == domain.TimerStateLeased && tm.LeasedUntil != nil && !tm.LeasedUntil.After(now) {
			if tm.MaxAttempts > 0 && tm.Attempts >= tm.MaxAttempts {
				tm.State = domain.TimerStateDeadLetter
				tm.LeasedUntil = nil
				f.timers[id] = tm
				continue
			}
			tm.State = domain.TimerStateScheduled
			tm.LeasedUntil = nil
			f.timers[id] = tm
		}
		if tm.State == domain.TimerStateScheduled && !tm.FireAt.After(now) {
			until := now.Add(leaseTTL)
			tm.State = domain.TimerStateLeased
			tm.LeasedUntil = &until
			tm.Attempts++
			if tm.MaxAttempts <= 0 {
				tm.MaxAttempts = 5
			}
			f.timers[id] = tm
			due = append(due, tm)
		}
	}
	return due, nil
}

func (f *fakeOutboxRepo) MarkTimerFired(_ context.Context, id string, _ time.Time) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	tm := f.timers[id]
	tm.State = domain.TimerStateFired
	f.timers[id] = tm
	return nil
}

func (f *fakeOutboxRepo) RetryOrDeadLetterTimer(_ context.Context, id string, expectedLeasedUntil *time.Time, nextFireAt time.Time, errMsg string, _ time.Time) (domain.TimerState, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	tm := f.timers[id]
	if expectedLeasedUntil != nil && (tm.LeasedUntil == nil || !tm.LeasedUntil.Equal(*expectedLeasedUntil)) {
		return "", domain.ErrConflict
	}
	maxAtt := tm.MaxAttempts
	if maxAtt <= 0 {
		maxAtt = 5
	}
	if tm.Attempts >= maxAtt {
		tm.State = domain.TimerStateDeadLetter
	} else {
		tm.State = domain.TimerStateScheduled
		tm.FireAt = nextFireAt
	}
	tm.LeasedUntil = nil
	tm.LastError = errMsg
	f.timers[id] = tm
	return tm.State, nil
}

func (f *fakeOutboxRepo) DeferTimerWithoutAttempt(_ context.Context, id string, expectedLeasedUntil *time.Time, nextFireAt time.Time, maxDeferWindow time.Duration, errMsg string, updatedAt time.Time) (domain.TimerState, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	tm := f.timers[id]
	if expectedLeasedUntil != nil && (tm.LeasedUntil == nil || !tm.LeasedUntil.Equal(*expectedLeasedUntil)) {
		return "", domain.ErrConflict
	}
	if f.firstFailed == nil {
		f.firstFailed = make(map[string]time.Time)
	}
	first, ok := f.firstFailed[id]
	if !ok {
		f.firstFailed[id] = updatedAt
		first = updatedAt
	}
	if maxDeferWindow > 0 && updatedAt.Sub(first) >= maxDeferWindow {
		tm.State = domain.TimerStateDeadLetter
		tm.LeasedUntil = nil
		tm.LastError = errMsg
		f.timers[id] = tm
		return domain.TimerStateDeadLetter, nil
	}
	tm.State = domain.TimerStateScheduled
	tm.LeasedUntil = nil
	if tm.Attempts > 0 {
		tm.Attempts--
	}
	tm.FireAt = nextFireAt
	tm.LastError = errMsg
	f.timers[id] = tm
	return domain.TimerStateScheduled, nil
}

func TestReactorOutboxRetryAndCancelableTimerWithSynctest(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		repo := newFakeOutboxRepo()
		w := reactor.NewWorker(repo, obs.NewMetrics()).
			WithPollInterval(500 * time.Millisecond).
			WithRetryBackoff(2 * time.Second)

		var attempts atomic.Int32
		w.RegisterOutboxHandler("test.flaky", func(_ context.Context, _ domain.OutboxTask) error {
			if attempts.Add(1) < 2 {
				return errors.New("transient failure")
			}
			return nil
		})

		var firedTimers atomic.Int32
		w.RegisterTimerHandler("owner_silent_qa", func(_ context.Context, _ domain.Timer) error {
			firedTimers.Add(1)
			return nil
		})

		now := time.Now().UTC()
		scope := domain.DefaultAuthScope()
		_ = repo.EnqueueOutbox(ctx, scope, domain.OutboxTask{
			ID:          "ob-1",
			Topic:       "test.flaky",
			RunAt:       now,
			MaxAttempts: 3,
		})
		// Timer A: will be canceled before 5m elapses.
		_ = repo.ScheduleTimer(ctx, scope, domain.Timer{
			ID:          "tm-cancel",
			Kind:        "owner_silent_qa",
			Key:         "chat-1",
			CancelOnKey: "owner_replied:chat-1",
			FireAt:      now.Add(5 * time.Minute),
		})
		// Timer B: should fire after 5m virtual time!
		_ = repo.ScheduleTimer(ctx, scope, domain.Timer{
			ID:          "tm-fire",
			Kind:        "owner_silent_qa",
			Key:         "chat-2",
			CancelOnKey: "owner_replied:chat-2",
			FireAt:      now.Add(5 * time.Minute),
		})

		done := make(chan struct{})
		go func() {
			defer close(done)
			_ = w.Run(ctx)
		}()

		// Advance 1 minute in virtual time: owner replies in chat-1 -> cancels tm-cancel,
		// while ob-1 finishes its retry after 2s!
		time.Sleep(1 * time.Minute)
		synctest.Wait()
		if _, err := repo.CancelTimersByKey(ctx, scope, "owner_replied:chat-1", time.Now().UTC()); err != nil {
			t.Fatalf("CancelTimersByKey: %v", err)
		}

		// Advance past the 5-minute mark: only tm-fire should have executed.
		time.Sleep(5 * time.Minute)
		synctest.Wait()

		cancel()
		<-done

		if attempts.Load() != 2 {
			t.Fatalf("expected 2 outbox attempts (1 fail + 1 success), got %d", attempts.Load())
		}
		if firedTimers.Load() != 1 {
			t.Fatalf("expected exactly 1 timer fired (tm-fire only), got %d", firedTimers.Load())
		}
		if repo.outbox["ob-1"].State != domain.OutboxStateFired {
			t.Fatalf("expected ob-1 fired, got %s", repo.outbox["ob-1"].State)
		}
		if repo.timers["tm-cancel"].State != domain.TimerStateCanceled {
			t.Fatalf("expected tm-cancel canceled, got %s", repo.timers["tm-cancel"].State)
		}
		if repo.timers["tm-fire"].State != domain.TimerStateFired {
			t.Fatalf("expected tm-fire fired, got %s", repo.timers["tm-fire"].State)
		}
	})
}

func (f *fakeOutboxRepo) CancelMatterTimers(context.Context, domain.AuthScope, string, string, time.Time) (int64, error) {
	return 0, nil
}
