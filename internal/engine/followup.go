package engine

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"time"

	"github.com/open-alex/alex/internal/domain"
)

// notifyReminder only writes a receipt. No prompt, execution or model is involved.
func (s *Service) notifyReminder(ctx context.Context, scope domain.AuthScope, main domain.Thread, d wakeupDelivery) error {
	now := s.now()
	err := s.store.WithTx(ctx, func(ctx context.Context, tx domain.Repos) error {
		if err := d.check(ctx, tx, scope); err != nil {
			return err
		}
		source := "timer:" + d.timer.ID
		turn, err := tx.Threads().CreateTurn(ctx, scope, domain.Turn{
			ThreadID: main.ID, Origin: "system", SourceChannel: "timer", SourceActor: "reminder",
			SourceMessageID: source, AssistantText: "提醒 · " + d.payload.Prompt, Status: domain.TurnStatusSucceeded, CreatedAt: now, CompletedAt: &now,
		})
		if err != nil {
			return err
		}
		if err := tx.Routing().RecordChannelMessageRef(ctx, scope, domain.ChannelMessageRef{Channel: "timer", ExternalMessageID: source, ThreadID: main.ID, TurnID: turn.ID, CreatedAt: now}); err != nil {
			return err
		}
		return d.record(ctx, tx, scope, main, "timer.reminder.delivered", "已送达总台提醒", now)
	})
	if errors.Is(err, errWakeupInactive) {
		return nil
	}
	if err == nil {
		s.notifyThreadUpdated(scope.TenantID, main)
	}
	return err
}

// followupTarget binds one occurrence to one isolated matter. Replayed
// leases reuse it. No prior conversation or repository grants are copied.
func (s *Service) followupTarget(ctx context.Context, scope domain.AuthScope, main domain.Thread, d wakeupDelivery) (domain.Thread, error) {
	var target domain.Thread
	err := s.store.WithTx(ctx, func(ctx context.Context, tx domain.Repos) error {
		if err := d.check(ctx, tx, scope); err != nil {
			return err
		}
		existing, err := tx.Threads().GetThread(ctx, scope, d.timer.ID)
		if err == nil {
			if existing.SpaceID != main.SpaceID || existing.Kind != domain.ThreadKindMatter || existing.SourceChannel != "timer" || existing.OwnerUserID != scope.UserID {
				return domain.ErrConflict
			}
			if existing.State != domain.ThreadStateOpen {
				return errWakeupInactive
			}
			target = existing
			return nil
		}
		if !errors.Is(err, domain.ErrNotFound) {
			return err
		}
		in := CreateMatterInput{SpaceID: main.SpaceID, OriginThreadID: main.ID, Kind: domain.MatterKindGeneral, Mode: domain.MatterModeAuto,
			Title: "定时检查 · " + deriveConciseTitle(d.payload.Prompt), Intent: d.payload.Prompt, ReadOnly: true, SourceChannel: "timer", SourceRef: d.timer.ID}
		thread, m := newMatterRecords(scope, in, matterAttenuation{VisibilityCeiling: domain.VisibilityPrivate, ReadOnlyLocked: true}, s.now())
		thread.ID = d.timer.ID
		m.ThreadID = thread.ID
		if err := insertMatter(ctx, tx, scope, thread, m); err != nil {
			return err
		}
		target = thread
		return nil
	})
	return target, err
}

// A user-created plan uses a per-space limit, separate from the much
// smaller limit for self-scheduling within a conversation.
func checkFollowupLimit(ctx context.Context, tx domain.Repos, scope domain.AuthScope, p ThreadWakeupPayload) error {
	const maxSpacePlans = 200
	timers, err := tx.Outbox().ListScheduledTimers(ctx, scope, TimerKindThreadWakeup, -1)
	if err != nil {
		return err
	}
	count, limit := 0, maxScheduledTimersPerThread
	if p.Delivery != "" {
		limit = maxSpacePlans
	}
	for _, tm := range timers {
		var other ThreadWakeupPayload
		if err := json.Unmarshal(tm.PayloadJSON, &other); err != nil {
			return err
		}
		if p.Delivery != "" && other.Delivery != "" && other.SpaceID == p.SpaceID || p.Delivery == "" && other.Delivery == "" && p.ThreadID == other.ThreadID {
			count++
		}
	}
	if count >= limit {
		return fmt.Errorf("已达到跟进上限 %d: %w", limit, domain.ErrConflict)
	}
	return nil
}

// closeUnusedCheck records a missed occurrence without leaving an empty
// open card. Never close a matter that has subsequently received user work.
func closeUnusedCheck(ctx context.Context, tx domain.Repos, scope domain.AuthScope, m domain.Matter, now time.Time) error {
	cur, err := tx.Matters().GetMatter(ctx, scope, m.ID)
	if err != nil {
		return err
	}
	if cur.SourceChannel != "timer" || cur.State != domain.MatterStateIntake {
		return nil
	}
	turns, err := tx.Threads().ListTurnsByThread(ctx, scope, cur.ThreadID, 1)
	if err != nil || len(turns) != 0 {
		return err
	}
	runs, err := tx.Runs().ListRunsByMatter(ctx, scope, m.ID)
	if err != nil || len(runs) != 0 {
		return err
	}
	if err := tx.Matters().TransitionMatterState(ctx, scope, m.ID, cur.State, domain.MatterStateCanceled, now); err != nil {
		return err
	}
	return setMatterThreadClosed(ctx, tx, scope, cur, true, now)
}
