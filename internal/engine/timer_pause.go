package engine

import (
	"context"
	"encoding/json/v2"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/obs"
)

// ChangeTimerSchedule pauses an unclaimed wakeup or resumes its remaining
// schedule. The displayed version guards against delayed clicks from older tabs.
func (s *Service) ChangeTimerSchedule(ctx context.Context, scope domain.AuthScope, space, id string, pause bool, version time.Time) (ThreadTimerView, error) {
	var result ThreadTimerView
	err := s.store.WithTx(ctx, func(ctx context.Context, tx domain.Repos) error {
		tm, err := tx.Outbox().GetTimer(ctx, scope, id)
		if err != nil {
			return err
		}
		var p ThreadWakeupPayload
		if tm.Kind != TimerKindThreadWakeup || json.Unmarshal(tm.PayloadJSON, &p) != nil || p.TenantID != scope.TenantID || p.UserID != scope.UserID || p.SpaceID != space || space == "" {
			return domain.ErrNotFound
		}
		if !tm.UpdatedAt.Equal(version) {
			return domain.ErrConflict
		}
		if !pause {
			if err := canResumeWakeup(ctx, tx, scope, p); err != nil {
				return err
			}
		}
		now := s.now().UTC()
		if !now.After(tm.UpdatedAt) {
			now = tm.UpdatedAt.Add(time.Nanosecond)
		}
		next, err := changeWakeup(tm, p, pause, now)
		if err != nil {
			return err
		}
		if err := tx.Outbox().SetTimerPaused(ctx, scope, tm, next.State, next.FireAt, now); err != nil {
			return err
		}
		result = ThreadTimerView{Timer: next, Payload: p}
		return scheduleChangeReceipt(ctx, tx, scope, result, now)
	})
	return result, err
}

func canResumeWakeup(ctx context.Context, tx domain.Repos, scope domain.AuthScope, p ThreadWakeupPayload) error {
	thread, err := tx.Threads().GetThread(ctx, scope, p.ThreadID)
	if err != nil {
		return err
	}
	if thread.OwnerUserID != scope.UserID || thread.SpaceID != p.SpaceID || thread.State != domain.ThreadStateOpen {
		return domain.ErrConflict
	}
	if p.MatterID == "" {
		return nil
	}
	m, err := tx.Matters().GetMatter(ctx, scope, p.MatterID)
	if err != nil {
		return err
	}
	if m.OwnerUserID != scope.UserID || m.SpaceID != p.SpaceID || m.ThreadID != thread.ID || m.State == domain.MatterStateDone || m.State == domain.MatterStateCanceled {
		return domain.ErrConflict
	}
	return nil
}

func changeWakeup(tm domain.Timer, p ThreadWakeupPayload, pause bool, now time.Time) (domain.Timer, error) {
	next := domain.TimerStatePaused
	if !pause {
		next = domain.TimerStateScheduled
	}
	if tm.State != domain.TimerStateScheduled && tm.State != domain.TimerStatePaused {
		return tm, domain.ErrConflict
	}
	if err := domain.TransitionTimer(tm.State, next); err != nil {
		return tm, err
	}
	switch {
	case pause:
		if !tm.FireAt.After(now) {
			return tm, domain.ErrConflict
		}
	case p.CronExpr != "":
		when, _, err := nextCronFireAt(p.CronExpr, p.Timezone, now)
		if err != nil {
			return tm, err
		}
		tm.FireAt = when
	default:
		// A one-shot delay is a countdown. Never dispatch a missed run on resume.
		tm.FireAt = now.Add(max(minWakeupDelay, tm.FireAt.Sub(tm.UpdatedAt)))
	}
	tm.State = next
	tm.UpdatedAt = now
	return tm, nil
}

func scheduleChangeReceipt(ctx context.Context, tx domain.Repos, scope domain.AuthScope, v ThreadTimerView, now time.Time) error {
	event := domain.Event{ID: domain.NewID(), SpaceID: v.Payload.SpaceID, ThreadID: v.Payload.ThreadID, MatterID: v.Payload.MatterID, ActorUserID: scope.UserID, Source: "timer", Identity: domain.IdentityOwner, Visibility: domain.VisibilityPrivate, OccurredAt: now, TraceID: obs.GetCorrelation(ctx).TraceID, Kind: "timer.wakeup.paused", Summary: "已暂停定时跟进"}
	if v.Timer.State == domain.TimerStateScheduled {
		event.Kind = "timer.wakeup.resumed"
		event.Summary = "已恢复定时跟进"
	}
	raw, err := json.Marshal(map[string]any{"timer_id": v.Timer.ID, "fire_at": v.Timer.FireAt})
	if err != nil {
		return err
	}
	event.PayloadJSON = raw
	if err := tx.Events().AppendEvent(ctx, scope, event); err != nil {
		return err
	}
	return tx.Outbox().EnqueueOutbox(ctx, scope, domain.OutboxTask{ID: domain.NewID(), Topic: OutboxWorkspaceChanged, PayloadJSON: []byte("{}"), TraceID: event.TraceID, RunAt: now, MaxAttempts: 3, IdempotencyKey: event.ID})
}
