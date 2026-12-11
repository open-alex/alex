package engine

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/robfig/cron/v3"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/obs"
)

const (
	// TimerKindThreadWakeup fires a persisted self-scheduled wakeup Turn onto a Thread.
	TimerKindThreadWakeup = "thread.wakeup"

	maxScheduledTimersPerThread = 8
	minWakeupDelay              = 10 * time.Second
	maxWakeupDelay              = 30 * 24 * time.Hour
	minCronInterval             = 1 * time.Minute
)

var standardCronParser = cron.NewParser(cron.Minute | cron.Hour | cron.Dom | cron.Month | cron.Dow | cron.Descriptor)

// ThreadWakeupPayload is the persisted JSON payload stored on TimerKindThreadWakeup timers.
type ThreadWakeupPayload struct {
	TenantID          string `json:"tenant_id"`
	UserID            string `json:"user_id"`
	ThreadID          string `json:"thread_id"`
	MatterID          string `json:"matter_id,omitempty"`
	Prompt            string `json:"prompt"`
	Reason            string `json:"reason,omitempty"`
	CronExpr          string `json:"cron_expr,omitempty"`
	Timezone          string `json:"timezone,omitempty"`
	MaxRuns           int    `json:"max_runs,omitempty"`
	RunCount          int    `json:"run_count,omitempty"`
	SeriesID          string `json:"series_id,omitempty"`
	HarnessInstanceID string `json:"harness_instance_id,omitempty"`
	Model             string `json:"model,omitempty"`
	Workdir           string `json:"workdir,omitempty"`
	CreatedByRunID    string `json:"created_by_run_id,omitempty"`
}

// ScheduleWakeupInput configures a persistent cancelable wakeup timer (one-shot or recurring Cron) for a Thread.
type ScheduleWakeupInput struct {
	ThreadID            string
	Prompt              string
	Reason              string
	DelaySeconds        int64
	FireAt              *time.Time
	CronExpr            string
	Timezone            string
	MaxRuns             int
	CancelOnKey         string
	MarkWaitingExternal bool
	HarnessInstanceID   string
	Model               string
	Workdir             string
	CreatedByRunID      string
}

// ThreadTimerView pairs a scheduled domain.Timer with its decoded ThreadWakeupPayload.
type ThreadTimerView struct {
	Timer   domain.Timer
	Payload ThreadWakeupPayload
}

// ScheduleThreadWakeup schedules a persistent cancelable wakeup timer on threadID with a hard
// per-thread active cap (maxScheduledTimersPerThread) to prevent self-waking storms.
func (s *Service) ScheduleThreadWakeup(ctx context.Context, scope domain.AuthScope, in ScheduleWakeupInput) (domain.Timer, error) {
	threadID := strings.TrimSpace(in.ThreadID)
	prompt := strings.TrimSpace(in.Prompt)
	if threadID == "" || prompt == "" {
		return domain.Timer{}, fmt.Errorf("thread_id and prompt are required: %w", domain.ErrInvalidInput)
	}
	thread, err := s.store.Threads().GetThread(ctx, scope, threadID)
	if err != nil {
		return domain.Timer{}, fmt.Errorf("engine.schedule_wakeup.get_thread(%s): %w", threadID, err)
	}
	if thread.State != domain.ThreadStateOpen {
		return domain.Timer{}, fmt.Errorf("thread %s is %s: %w", thread.ID, thread.State, domain.ErrConflict)
	}
	var linkedMatter *domain.Matter
	if m, found, mErr := s.store.Matters().GetMatterByThread(ctx, scope, thread.ID); mErr != nil {
		return domain.Timer{}, fmt.Errorf("engine.schedule_wakeup.get_matter: %w", mErr)
	} else if found {
		if m.State == domain.MatterStateDone || m.State == domain.MatterStateCanceled {
			return domain.Timer{}, fmt.Errorf("matter %s is %s: %w", m.ID, m.State, domain.ErrInvalidTransition)
		}
		linkedMatter = &m
	}

	now := s.now()
	cronExpr := strings.TrimSpace(in.CronExpr)
	tzName := strings.TrimSpace(in.Timezone)
	if in.MaxRuns < 0 {
		return domain.Timer{}, fmt.Errorf("max_runs cannot be negative: %w", domain.ErrInvalidInput)
	}
	var fireAt time.Time
	switch {
	case cronExpr != "":
		nextAt, normTZ, cErr := nextCronFireAt(cronExpr, tzName, now)
		if cErr != nil {
			return domain.Timer{}, cErr
		}
		fireAt = nextAt
		tzName = normTZ
	case in.FireAt != nil && !in.FireAt.IsZero():
		fireAt = in.FireAt.UTC()
	case in.DelaySeconds > 0:
		fireAt = now.Add(time.Duration(in.DelaySeconds) * time.Second)
	default:
		return domain.Timer{}, fmt.Errorf("delay_seconds, fire_at, or cron_expr is required: %w", domain.ErrInvalidInput)
	}
	if cronExpr == "" {
		delay := fireAt.Sub(now)
		if delay < minWakeupDelay {
			return domain.Timer{}, fmt.Errorf("wakeup delay must be at least %s: %w", minWakeupDelay, domain.ErrInvalidInput)
		}
		if delay > maxWakeupDelay {
			return domain.Timer{}, fmt.Errorf("wakeup delay cannot exceed %s: %w", maxWakeupDelay, domain.ErrInvalidInput)
		}
	}

	// Enforce per-thread scheduled timer cap to avoid runaway self-scheduling storms.
	existing, err := s.store.Outbox().ListScheduledTimers(ctx, scope, TimerKindThreadWakeup, 200)
	if err != nil {
		return domain.Timer{}, fmt.Errorf("engine.schedule_wakeup.list_timers: %w", err)
	}
	threadCount := 0
	for _, tm := range existing {
		var p ThreadWakeupPayload
		if uErr := json.Unmarshal(tm.PayloadJSON, &p); uErr == nil && p.ThreadID == thread.ID {
			threadCount++
		}
	}
	if threadCount >= maxScheduledTimersPerThread {
		s.metrics.LoopCapHits.WithLabelValues("timer_per_thread_cap").Inc()
		return domain.Timer{}, fmt.Errorf("thread %s reached max %d active scheduled wakeups: %w", thread.ID, maxScheduledTimersPerThread, domain.ErrConflict)
	}

	matterID := ""
	if linkedMatter != nil {
		matterID = linkedMatter.ID
	}
	timerID := domain.NewID()
	seriesID := ""
	if cronExpr != "" {
		seriesID = timerID
	}
	cancelKey := strings.TrimSpace(in.CancelOnKey)
	if cancelKey == "" {
		if seriesID != "" {
			cancelKey = "cron:" + seriesID
		} else {
			cancelKey = "thread:" + thread.ID
		}
	}
	payload := ThreadWakeupPayload{
		TenantID:          scope.TenantID,
		UserID:            scope.UserID,
		ThreadID:          thread.ID,
		MatterID:          matterID,
		Prompt:            prompt,
		Reason:            strings.TrimSpace(in.Reason),
		CronExpr:          cronExpr,
		Timezone:          tzName,
		MaxRuns:           in.MaxRuns,
		RunCount:          0,
		SeriesID:          seriesID,
		HarnessInstanceID: strings.TrimSpace(in.HarnessInstanceID),
		Model:             strings.TrimSpace(in.Model),
		Workdir:           strings.TrimSpace(in.Workdir),
		CreatedByRunID:    strings.TrimSpace(in.CreatedByRunID),
	}
	payloadJSON, err := json.Marshal(payload)
	if err != nil {
		return domain.Timer{}, fmt.Errorf("engine.schedule_wakeup.marshal: %w", err)
	}
	corr := obs.GetCorrelation(ctx)
	tm := domain.Timer{
		ID:          timerID,
		TenantID:    scope.TenantID,
		Kind:        TimerKindThreadWakeup,
		State:       domain.TimerStateScheduled,
		Key:         fmt.Sprintf("wakeup:%s:%s", thread.ID, timerID),
		CancelOnKey: cancelKey,
		PayloadJSON: payloadJSON,
		TraceID:     corr.TraceID,
		FireAt:      fireAt,
		CreatedAt:   now,
		UpdatedAt:   now,
	}
	err = s.store.WithTx(ctx, func(ctx context.Context, tx domain.Repos) error {
		if err := tx.Outbox().ScheduleTimer(ctx, scope, tm); err != nil {
			return err
		}
		if in.MarkWaitingExternal && linkedMatter != nil && linkedMatter.State == domain.MatterStateActive {
			if err := tx.Matters().TransitionMatterState(ctx, scope, linkedMatter.ID, domain.MatterStateActive, domain.MatterStateWaitingExternal, now); err != nil {
				return err
			}
		}
		return tx.Events().AppendEvent(ctx, scope, domain.Event{
			SpaceID:     thread.SpaceID,
			Visibility:  domain.VisibilityPrivate,
			Source:      "timer",
			Identity:    domain.IdentitySystem,
			Kind:        "timer.wakeup.scheduled",
			ThreadID:    thread.ID,
			MatterID:    matterID,
			RunID:       in.CreatedByRunID,
			TraceID:     corr.TraceID,
			Summary:     fmt.Sprintf("Scheduled wakeup at %s: %s", fireAt.Format(time.RFC3339), fallbackTitleStr(in.Reason, prompt)),
			PayloadJSON: payloadJSON,
			OccurredAt:  now,
		})
	})
	if err != nil {
		return domain.Timer{}, fmt.Errorf("engine.schedule_wakeup.tx: %w", err)
	}
	return tm, nil
}

// CancelThreadTimers cancels a specific timer by ID or all scheduled timers matching cancelOnKey.
func (s *Service) CancelThreadTimers(ctx context.Context, scope domain.AuthScope, timerID, cancelOnKey string) (int64, error) {
	now := s.now()
	if cleanID := strings.TrimSpace(timerID); cleanID != "" {
		ok, err := s.store.Outbox().CancelTimerByID(ctx, scope, cleanID, now)
		if err != nil {
			return 0, fmt.Errorf("engine.cancel_timer(%s): %w", cleanID, err)
		}
		if ok {
			return 1, nil
		}
		return 0, nil
	}
	if cleanKey := strings.TrimSpace(cancelOnKey); cleanKey != "" {
		n, err := s.store.Outbox().CancelTimersByKey(ctx, scope, cleanKey, now)
		if err != nil {
			return 0, fmt.Errorf("engine.cancel_timers_by_key(%s): %w", cleanKey, err)
		}
		return n, nil
	}
	return 0, fmt.Errorf("timer_id or cancel_on_key required: %w", domain.ErrInvalidInput)
}

// ListThreadTimers returns scheduled wakeup timers (optionally filtered to one threadID).
func (s *Service) ListThreadTimers(ctx context.Context, scope domain.AuthScope, threadID string) ([]ThreadTimerView, error) {
	timers, err := s.store.Outbox().ListScheduledTimers(ctx, scope, TimerKindThreadWakeup, 200)
	if err != nil {
		return nil, err
	}
	filterThread := strings.TrimSpace(threadID)
	out := make([]ThreadTimerView, 0, len(timers))
	for _, tm := range timers {
		var payload ThreadWakeupPayload
		if uErr := json.Unmarshal(tm.PayloadJSON, &payload); uErr != nil {
			continue
		}
		if filterThread != "" && payload.ThreadID != filterThread {
			continue
		}
		out = append(out, ThreadTimerView{Timer: tm, Payload: payload})
	}
	return out, nil
}

// HandleThreadWakeupTimer implements reactor.TimerHandler for TimerKindThreadWakeup.
// It wakes a waiting_external Matter back to active (if applicable) and sends a serialized
// Turn onto the target Thread (queued cleanly into thread_inbox if the Thread is busy).
func (s *Service) HandleThreadWakeupTimer(ctx context.Context, tm domain.Timer) error {
	var payload ThreadWakeupPayload
	if err := json.Unmarshal(tm.PayloadJSON, &payload); err != nil {
		return fmt.Errorf("engine.wakeup_timer.unmarshal: %w", err)
	}
	if payload.ThreadID == "" || strings.TrimSpace(payload.Prompt) == "" {
		return nil
	}
	scope := domain.AuthScope{TenantID: payload.TenantID, UserID: payload.UserID}
	if scope.TenantID == "" {
		scope = domain.DefaultAuthScope()
	}
	thread, err := s.store.Threads().GetThread(ctx, scope, payload.ThreadID)
	if err != nil {
		if errors.Is(err, domain.ErrNotFound) {
			return nil
		}
		return fmt.Errorf("engine.wakeup_timer.get_thread(%s): %w", payload.ThreadID, err)
	}
	if thread.State != domain.ThreadStateOpen {
		return nil
	}

	now := s.now()
	if m, found, mErr := s.store.Matters().GetMatterByThread(ctx, scope, thread.ID); mErr == nil && found {
		if m.State == domain.MatterStateDone || m.State == domain.MatterStateCanceled {
			return nil
		}
		if m.State == domain.MatterStateWaitingExternal {
			if tErr := s.store.Matters().TransitionMatterState(ctx, scope, m.ID, domain.MatterStateWaitingExternal, domain.MatterStateActive, now); tErr != nil && !errors.Is(tErr, domain.ErrConflict) {
				obs.Logger(ctx).Warn("wakeup timer transition waiting_external -> active failed", "matter_id", m.ID, "err", tErr)
			}
		}
	}

	wakeupPrompt := "[Scheduled Wakeup]\n" + payload.Prompt
	if reason := strings.TrimSpace(payload.Reason); reason != "" {
		wakeupPrompt = fmt.Sprintf("[Scheduled Wakeup · %s]\n%s", reason, payload.Prompt)
	}

	_, err = s.SendThreadTurn(ctx, scope, thread.ID, SendThreadTurnInput{
		Prompt:            wakeupPrompt,
		HarnessInstanceID: payload.HarnessInstanceID,
		Model:             payload.Model,
		Workdir:           payload.Workdir,
		SourceChannel:     "timer",
		SourceActor:       "timer",
		SourceMessageID:   "timer:" + tm.ID,
		Origin:            "timer",
	})
	if err != nil {
		// If thread is awaiting human approval or budget-capped, log and let timer finish rather than spinning infinitely.
		if errors.Is(err, domain.ErrAwaitingApproval) || errors.Is(err, domain.ErrBudgetExceeded) || errors.Is(err, domain.ErrConflict) {
			obs.Logger(ctx).Warn("wakeup timer skipped due to thread guardrail", "timer_id", tm.ID, "thread_id", thread.ID, "err", err)
			return nil
		}
		return fmt.Errorf("engine.wakeup_timer.send_turn(%s): %w", thread.ID, err)
	}
	if aErr := s.store.Events().AppendEvent(ctx, scope, domain.Event{
		SpaceID:     thread.SpaceID,
		Visibility:  domain.VisibilityPrivate,
		Source:      "timer",
		Identity:    domain.IdentitySystem,
		Kind:        "timer.wakeup.fired",
		ThreadID:    thread.ID,
		MatterID:    payload.MatterID,
		TraceID:     tm.TraceID,
		Summary:     fmt.Sprintf("Fired scheduled wakeup: %s", fallbackTitleStr(payload.Reason, payload.Prompt)),
		PayloadJSON: tm.PayloadJSON,
		OccurredAt:  now,
	}); aErr != nil {
		obs.Logger(ctx).Warn("append timer.wakeup.fired event failed", "timer_id", tm.ID, "err", aErr)
	}
	if strings.TrimSpace(payload.CronExpr) != "" {
		s.rescheduleNextCronWakeup(ctx, scope, tm, payload, now)
	}
	return nil
}

func (s *Service) rescheduleNextCronWakeup(ctx context.Context, scope domain.AuthScope, fired domain.Timer, payload ThreadWakeupPayload, now time.Time) {
	nextCount := payload.RunCount + 1
	if payload.MaxRuns > 0 && nextCount >= payload.MaxRuns {
		return
	}
	nextFireAt, normTZ, err := nextCronFireAt(payload.CronExpr, payload.Timezone, now)
	if err != nil {
		obs.Logger(ctx).Warn("reschedule recurring cron wakeup failed", "timer_id", fired.ID, "cron_expr", payload.CronExpr, "err", err)
		return
	}
	seriesID := strings.TrimSpace(payload.SeriesID)
	if seriesID == "" {
		seriesID = fired.ID
	}
	nextPayload := payload
	nextPayload.SeriesID = seriesID
	nextPayload.Timezone = normTZ
	nextPayload.RunCount = nextCount
	raw, err := json.Marshal(nextPayload)
	if err != nil {
		obs.Logger(ctx).Warn("marshal next cron wakeup payload failed", "timer_id", fired.ID, "err", err)
		return
	}
	nextTimer := domain.Timer{
		ID:          domain.NewID(),
		TenantID:    scope.TenantID,
		Kind:        TimerKindThreadWakeup,
		State:       domain.TimerStateScheduled,
		Key:         fmt.Sprintf("cron:%s:%d", seriesID, nextFireAt.Unix()),
		CancelOnKey: fired.CancelOnKey,
		PayloadJSON: raw,
		TraceID:     fired.TraceID,
		FireAt:      nextFireAt,
		CreatedAt:   now,
		UpdatedAt:   now,
	}
	if err := s.store.Outbox().ScheduleTimer(ctx, scope, nextTimer); err != nil && !errors.Is(err, domain.ErrConflict) {
		obs.Logger(ctx).Warn("persist next recurring cron wakeup failed", "series_id", seriesID, "err", err)
	}
}

func nextCronFireAt(cronExpr, tzName string, after time.Time) (time.Time, string, error) {
	expr := strings.TrimSpace(cronExpr)
	sched, err := standardCronParser.Parse(expr)
	if err != nil {
		return time.Time{}, "", fmt.Errorf("invalid 5-field cron_expr %q: %w", expr, domain.ErrInvalidInput)
	}
	loc := time.Local
	normTZ := strings.TrimSpace(tzName)
	if normTZ != "" {
		loaded, lErr := time.LoadLocation(normTZ)
		if lErr != nil {
			return time.Time{}, "", fmt.Errorf("invalid timezone %q: %w", normTZ, domain.ErrInvalidInput)
		}
		loc = loaded
	} else {
		normTZ = loc.String()
	}
	base := after.In(loc)
	next1 := sched.Next(base)
	if next1.IsZero() {
		return time.Time{}, "", fmt.Errorf("cron_expr %q has no upcoming fire time: %w", expr, domain.ErrInvalidInput)
	}
	next2 := sched.Next(next1)
	if !next2.IsZero() && next2.Sub(next1) < minCronInterval {
		return time.Time{}, "", fmt.Errorf("cron_expr %q interval must be at least %s: %w", expr, minCronInterval, domain.ErrInvalidInput)
	}
	return next1.UTC(), normTZ, nil
}
