// Package reactor implements the unified event-driven Outbox EffectWorker,
// persistent cancelable timers, and alert deduplication.
package reactor

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/obs"
)

const (
	defaultPollInterval           = 100 * time.Millisecond
	defaultLeaseTTL               = 30 * time.Second
	defaultRetryBackoff           = 2 * time.Second
	defaultTransientTimerDelay    = 60 * time.Second
	defaultMaxTransientTimerDefer = 24 * time.Hour
	defaultBatchLimit             = 32
	maxRetryBackoffCap            = 60 * time.Second
	outboxFinalizeTimeout         = 5 * time.Second
	backoffShiftExponent          = 1
)

// OutboxHandler executes one idempotent side effect after a DB transaction commits.
type OutboxHandler func(ctx context.Context, task domain.OutboxTask) error

// TimerHandler runs when a persistent cancelable timer fires.
type TimerHandler func(ctx context.Context, timer domain.Timer) error

// TimerDeadLetterHook is invoked after a persistent timer exhausts max_attempts and enters dead_letter.
type TimerDeadLetterHook func(ctx context.Context, timer domain.Timer, errMsg string)

// WorkQueue is the lease and acknowledgement surface consumed by the worker.
type WorkQueue interface {
	LeaseDueOutbox(context.Context, time.Time, time.Duration, int) ([]domain.OutboxTask, error)
	MarkOutboxFired(context.Context, string, time.Time) error
	RetryOrDeadLetterOutbox(context.Context, string, time.Time, string, time.Time) (domain.OutboxState, error)
	LeaseDueTimers(context.Context, time.Time, time.Duration, int) ([]domain.Timer, error)
	MarkTimerFired(context.Context, string, time.Time) error
	RetryOrDeadLetterTimer(context.Context, string, *time.Time, time.Time, string, time.Time) (domain.TimerState, error)
	DeferTimerWithoutAttempt(context.Context, string, *time.Time, time.Time, time.Duration, string, time.Time) (domain.TimerState, error)
}

// Worker polls transactional outbox tasks and persistent timers.
type Worker struct {
	repo                   WorkQueue
	metrics                *obs.Metrics
	pollInterval           time.Duration
	leaseTTL               time.Duration
	retryBackoff           time.Duration
	transientTimerDelay    time.Duration
	maxTransientTimerDefer time.Duration
	now                    func() time.Time
	onTimerDeadLetter      TimerDeadLetterHook

	mu             sync.RWMutex // guards outboxHandlers and timerHandlers
	outboxHandlers map[string]OutboxHandler
	timerHandlers  map[string]TimerHandler
}

// NewWorker constructs a Reactor Worker.
func NewWorker(repo WorkQueue, metrics *obs.Metrics) *Worker {
	if metrics == nil {
		metrics = obs.NewMetrics()
	}
	return &Worker{
		repo:                   repo,
		metrics:                metrics,
		pollInterval:           defaultPollInterval,
		leaseTTL:               defaultLeaseTTL,
		retryBackoff:           defaultRetryBackoff,
		transientTimerDelay:    defaultTransientTimerDelay,
		maxTransientTimerDefer: defaultMaxTransientTimerDefer,
		now:                    func() time.Time { return time.Now().UTC() },
		outboxHandlers:         make(map[string]OutboxHandler),
		timerHandlers:          make(map[string]TimerHandler),
	}
}

// WithPollInterval overrides the polling cadence (useful for deterministic tests).
func (w *Worker) WithPollInterval(d time.Duration) *Worker {
	if d > 0 {
		w.pollInterval = d
	}
	return w
}

// WithRetryBackoff overrides the initial retry backoff duration.
func (w *Worker) WithRetryBackoff(d time.Duration) *Worker {
	if d > 0 {
		w.retryBackoff = d
	}
	return w
}

// WithTransientTimerDelay overrides the backoff used when a timer cannot dispatch because
// no online/capable Node currently has capacity.
func (w *Worker) WithTransientTimerDelay(d time.Duration) *Worker {
	if d > 0 {
		w.transientTimerDelay = d
	}
	return w
}

// WithOnTimerDeadLetter registers a callback fired when a timer transitions to dead_letter.
func (w *Worker) WithOnTimerDeadLetter(fn TimerDeadLetterHook) *Worker {
	w.onTimerDeadLetter = fn
	return w
}

func isTransientSchedulingErr(err error) bool {
	return errors.Is(err, domain.ErrNodeNotOnline) ||
		errors.Is(err, domain.ErrCapacityFull) ||
		errors.Is(err, domain.ErrNodeCapabilityUnsupported)
}

// RegisterOutboxHandler binds a handler to an Outbox topic.
func (w *Worker) RegisterOutboxHandler(topic string, h OutboxHandler) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.outboxHandlers[topic] = h
}

// RegisterTimerHandler binds a handler to a persistent Timer kind.
func (w *Worker) RegisterTimerHandler(kind string, h TimerHandler) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.timerHandlers[kind] = h
}

// Run loops until ctx is canceled, draining due outbox tasks and timers.
func (w *Worker) Run(ctx context.Context) error {
	ticker := time.NewTicker(w.pollInterval)
	defer ticker.Stop()

	for {
		if err := w.StepOnce(ctx); err != nil && ctx.Err() == nil {
			obs.Logger(ctx).Warn("reactor step error", "err", err)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}

// StepOnce leases and processes one batch of due outbox tasks and due timers.
func (w *Worker) StepOnce(ctx context.Context) error {
	now := w.now()
	tasks, err := w.repo.LeaseDueOutbox(ctx, now, w.leaseTTL, defaultBatchLimit)
	if err != nil {
		return fmt.Errorf("reactor.lease_outbox: %w", err)
	}
	if len(tasks) > 0 {
		lag := now.Sub(tasks[0].RunAt).Seconds()
		if lag < 0 {
			lag = 0
		}
		w.metrics.OutboxLagSeconds.Set(lag)
	} else {
		w.metrics.OutboxLagSeconds.Set(0)
	}
	for _, task := range tasks {
		w.processOutboxTask(ctx, task)
	}

	timers, err := w.repo.LeaseDueTimers(ctx, now, w.leaseTTL, defaultBatchLimit)
	if err != nil {
		return fmt.Errorf("reactor.lease_timers: %w", err)
	}
	for _, tm := range timers {
		w.processTimer(ctx, tm, now)
	}
	return nil
}

func finalizeContext(parent context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(parent), outboxFinalizeTimeout)
}

func (w *Worker) processOutboxTask(ctx context.Context, task domain.OutboxTask) {
	w.mu.RLock()
	h, ok := w.outboxHandlers[task.Topic]
	w.mu.RUnlock()

	tCtx := obs.WithCorrelation(ctx, obs.Correlation{TraceID: task.TraceID})
	if !ok {
		fCtx, cancel := finalizeContext(ctx)
		defer cancel()
		delay := min(w.retryBackoff<<min(max(task.Attempts-backoffShiftExponent, 0), 5), maxRetryBackoffCap)
		state, retryErr := w.repo.RetryOrDeadLetterOutbox(fCtx, task.ID, w.now().Add(delay), "no outbox handler registered for topic "+task.Topic, w.now())
		obs.Logger(tCtx).Warn("no outbox handler registered", "topic", task.Topic, "outbox_id", task.ID, "next_state", state, "retry_err", retryErr)
		return
	}
	if err := h(tCtx, task); err != nil {
		fCtx, cancel := finalizeContext(ctx)
		defer cancel()
		delay := min(w.retryBackoff<<min(max(task.Attempts-backoffShiftExponent, 0), 5), maxRetryBackoffCap)
		nextAt := w.now().Add(delay)
		state, retryErr := w.repo.RetryOrDeadLetterOutbox(fCtx, task.ID, nextAt, err.Error(), w.now())
		obs.Logger(tCtx).Warn("outbox task failed", "topic", task.Topic, "outbox_id", task.ID, "next_state", state, "err", err, "retry_err", retryErr)
		return
	}
	fCtx, cancel := finalizeContext(ctx)
	defer cancel()
	if err := w.repo.MarkOutboxFired(fCtx, task.ID, w.now()); err != nil {
		obs.Logger(tCtx).Warn("mark outbox fired failed", "outbox_id", task.ID, "err", err)
	}
}

func (w *Worker) processTimer(ctx context.Context, tm domain.Timer, now time.Time) {
	w.mu.RLock()
	h, ok := w.timerHandlers[tm.Kind]
	w.mu.RUnlock()

	tCtx := obs.WithCorrelation(ctx, obs.Correlation{TraceID: tm.TraceID})
	drift := now.Sub(tm.FireAt).Seconds()
	if drift >= 0 {
		w.metrics.TimerDriftSeconds.Observe(drift)
	}
	if !ok {
		fCtx, cancel := finalizeContext(ctx)
		defer cancel()
		errMsg := "no timer handler registered for kind " + tm.Kind
		delay := min(w.retryBackoff<<min(max(tm.Attempts-backoffShiftExponent, 0), 5), maxRetryBackoffCap)
		state, retryErr := w.repo.RetryOrDeadLetterTimer(fCtx, tm.ID, tm.LeasedUntil, w.now().Add(delay), errMsg, w.now())
		obs.Logger(tCtx).Warn("no timer handler registered", "kind", tm.Kind, "timer_id", tm.ID, "next_state", state, "retry_err", retryErr)
		if retryErr == nil && state == domain.TimerStateDeadLetter && w.onTimerDeadLetter != nil {
			w.onTimerDeadLetter(fCtx, tm, errMsg)
		}
		return
	}
	if err := h(tCtx, tm); err != nil {
		fCtx, cancel := finalizeContext(ctx)
		defer cancel()
		if isTransientSchedulingErr(err) {
			nextAt := w.now().Add(w.transientTimerDelay)
			state, deferErr := w.repo.DeferTimerWithoutAttempt(fCtx, tm.ID, tm.LeasedUntil, nextAt, w.maxTransientTimerDefer, err.Error(), w.now())
			switch {
			case deferErr != nil:
				obs.Logger(tCtx).Warn("defer timer after transient scheduling error failed", "kind", tm.Kind, "timer_id", tm.ID, "err", err, "defer_err", deferErr)
			case state == domain.TimerStateDeadLetter:
				obs.Logger(tCtx).Warn("timer exceeded max transient deferral window; moved to dead_letter", "kind", tm.Kind, "timer_id", tm.ID, "err", err)
				if w.onTimerDeadLetter != nil {
					w.onTimerDeadLetter(fCtx, tm, err.Error())
				}
			default:
				obs.Logger(tCtx).Info("timer deferred awaiting available node", "kind", tm.Kind, "timer_id", tm.ID, "retry_at", nextAt, "err", err)
			}
			return
		}
		delay := min(w.retryBackoff<<min(max(tm.Attempts-backoffShiftExponent, 0), 5), maxRetryBackoffCap)
		state, retryErr := w.repo.RetryOrDeadLetterTimer(fCtx, tm.ID, tm.LeasedUntil, w.now().Add(delay), err.Error(), w.now())
		obs.Logger(tCtx).Warn("timer handler failed", "kind", tm.Kind, "timer_id", tm.ID, "next_state", state, "err", err, "retry_err", retryErr)
		if retryErr == nil && state == domain.TimerStateDeadLetter && w.onTimerDeadLetter != nil {
			w.onTimerDeadLetter(fCtx, tm, err.Error())
		}
		return
	}
	fCtx, cancel := finalizeContext(ctx)
	defer cancel()
	if err := w.repo.MarkTimerFired(fCtx, tm.ID, w.now()); err != nil {
		obs.Logger(tCtx).Warn("mark timer fired failed", "timer_id", tm.ID, "err", err)
	}
}
