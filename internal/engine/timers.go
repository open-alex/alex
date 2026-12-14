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
	Delivery          string             `json:"delivery,omitempty"`
	SpaceID           string             `json:"space_id,omitempty"`
	TenantID          string             `json:"tenant_id"`
	UserID            string             `json:"user_id"`
	ThreadID          string             `json:"thread_id"`
	MatterID          string             `json:"matter_id,omitempty"`
	Prompt            string             `json:"prompt"`
	Reason            string             `json:"reason,omitempty"`
	CronExpr          string             `json:"cron_expr,omitempty"`
	Timezone          string             `json:"timezone,omitempty"`
	MaxRuns           int                `json:"max_runs,omitempty"`
	RunCount          int                `json:"run_count,omitempty"`
	SeriesID          string             `json:"series_id,omitempty"`
	HarnessInstanceID string             `json:"harness_instance_id,omitempty"`
	Model             string             `json:"model,omitempty"`
	Workdir           string             `json:"workdir,omitempty"`
	CreatedByRunID    string             `json:"created_by_run_id,omitempty"`
	CreatorChannel    string             `json:"creator_channel,omitempty"`
	CreatorActor      string             `json:"creator_actor,omitempty"`
	CreatorActorID    string             `json:"creator_actor_id,omitempty"`
	CreatorTrust      domain.SenderTrust `json:"creator_trust,omitempty"`
	Audience          domain.Audience    `json:"audience,omitempty"`
	ReadOnly          bool               `json:"readonly,omitempty"`
}

// ScheduleWakeupInput configures a persistent cancelable wakeup timer (one-shot or recurring Cron) for a Thread.
type ScheduleWakeupInput struct {
	Delivery            string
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
	CreatorChannel      string
	CreatorActor        string
	CreatorActorID      string
	CreatorTrust        domain.SenderTrust
	Audience            domain.Audience
	ReadOnly            bool
	SourceSpaceID       string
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
	if in.Delivery != "" {
		if in.Delivery != "independent" && in.Delivery != "reminder" || threadID != "" || in.SourceSpaceID == "" || in.CreatedByRunID != "" || in.Workdir != "" || in.MarkWaitingExternal || in.CancelOnKey != "" || prompt == "" {
			return domain.Timer{}, domain.ErrInvalidInput
		}
		if strings.TrimSpace(in.CronExpr) != "" && (in.MaxRuns < 1 || in.MaxRuns > 100) {
			return domain.Timer{}, fmt.Errorf("recurring follow-up requires 1–100 occurrences: %w", domain.ErrInvalidInput)
		}
		if err := goalAccess(ctx, s.store, scope, in.SourceSpaceID); err != nil {
			return domain.Timer{}, err
		}
		main, err := s.EnsureMainThread(ctx, scope, in.SourceSpaceID)
		if err != nil {
			return domain.Timer{}, err
		}
		threadID = main.ID
		in.ReadOnly = true
	}
	if threadID == "" || prompt == "" {
		return domain.Timer{}, fmt.Errorf("thread_id and prompt are required: %w", domain.ErrInvalidInput)
	}
	thread, err := s.store.Threads().GetThread(ctx, scope, threadID)
	if err != nil {
		return domain.Timer{}, fmt.Errorf("engine.schedule_wakeup.get_thread(%s): %w", threadID, err)
	}
	if thread.OwnerUserID != scope.UserID || (in.SourceSpaceID != "" && in.SourceSpaceID != thread.SpaceID) {
		return domain.Timer{}, domain.ErrNotFound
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
			if in.Delivery != "" {
				cancelKey = "follow:" + timerID
			} else {
				cancelKey = "thread:" + thread.ID
			}
		}
	}
	creatorChannel := strings.TrimSpace(in.CreatorChannel)
	creatorActor := strings.TrimSpace(in.CreatorActor)
	creatorActorID := strings.TrimSpace(in.CreatorActorID)
	creatorTrust := in.CreatorTrust
	audience := domain.NormalizeAudience(in.Audience)
	if strings.TrimSpace(in.CreatedByRunID) != "" {
		if runRec, rErr := s.store.Runs().GetRun(ctx, scope, strings.TrimSpace(in.CreatedByRunID)); rErr == nil && runRec.TurnID != "" {
			if tr, tErr := s.store.Threads().GetTurn(ctx, scope, runRec.TurnID); tErr == nil {
				if tr.SenderTrust == domain.SenderTrustExternal {
					return domain.Timer{}, fmt.Errorf("untrusted external turn cannot schedule wakeup timer: %w", domain.ErrUntrustedSender)
				}
				if creatorTrust == "" && tr.SenderTrust != "" {
					creatorTrust = tr.SenderTrust
				}
				audience = strictestAudience(audience, tr.Audience)
				if creatorChannel == "" && tr.Origin != "timer" && tr.Origin != "system" {
					creatorChannel = strings.TrimSpace(tr.SourceChannel)
					if creatorActor == "" {
						creatorActor = strings.TrimSpace(tr.SourceActor)
					}
					if creatorActorID == "" {
						creatorActorID = strings.TrimSpace(tr.SourceActorID)
					}
				}
			}
		}
	}
	if creatorTrust == domain.SenderTrustExternal {
		return domain.Timer{}, fmt.Errorf("untrusted external sender cannot schedule wakeup timer: %w", domain.ErrUntrustedSender)
	}
	if creatorTrust == "" {
		creatorTrust = domain.SenderTrustOwner
	}
	if linkedMatter != nil {
		audience = strictestAudience(audience, linkedMatter.Audience)
	}
	if audience == "" {
		audience = domain.AudienceOwnerPrivate
	}
	payload := ThreadWakeupPayload{
		Delivery: in.Delivery, SpaceID: thread.SpaceID,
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
		CreatorChannel:    creatorChannel,
		CreatorActor:      creatorActor,
		CreatorActorID:    creatorActorID,
		CreatorTrust:      creatorTrust,
		Audience:          audience,
		ReadOnly:          in.ReadOnly,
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
		current, readErr := tx.Threads().GetThread(ctx, scope, thread.ID)
		if readErr != nil {
			return readErr
		}
		if current.OwnerUserID != scope.UserID || current.SpaceID != thread.SpaceID || current.State != domain.ThreadStateOpen || (in.Delivery == "" && !current.UpdatedAt.Equal(thread.UpdatedAt)) {
			return domain.ErrConflict
		}
		if linkedMatter != nil {
			latest, mErr := tx.Matters().GetMatter(ctx, scope, matterID)
			if mErr != nil {
				return mErr
			}
			if latest.OwnerUserID != scope.UserID || latest.ThreadID != thread.ID || latest.State != linkedMatter.State || !latest.UpdatedAt.Equal(linkedMatter.UpdatedAt) {
				return domain.ErrConflict
			}
		}
		if err := checkFollowupLimit(ctx, tx, scope, payload); err != nil {
			return err
		}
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
	s.notifyThreadUpdated(scope.TenantID, thread)
	return tm, nil
}

// CancelThreadTimers cancels a specific timer by ID or all scheduled timers matching cancelOnKey.
func (s *Service) CancelThreadTimers(ctx context.Context, scope domain.AuthScope, timerID, cancelOnKey string) (int64, error) {
	return s.CancelThreadTimersInSpace(ctx, scope, "", timerID, cancelOnKey)
}

// CancelThreadTimersInSpace cancels timers while enforcing space ownership when callerSpaceID is non-empty.
func (s *Service) CancelThreadTimersInSpace(ctx context.Context, scope domain.AuthScope, callerSpaceID, timerID, cancelOnKey string) (int64, error) {
	now := s.now()
	boundSpace := strings.TrimSpace(callerSpaceID)
	if cleanID := strings.TrimSpace(timerID); cleanID != "" {
		if boundSpace != "" {
			tm, err := s.store.Outbox().GetTimer(ctx, scope, cleanID)
			if errors.Is(err, domain.ErrNotFound) {
				return 0, nil
			}
			if err != nil {
				return 0, fmt.Errorf("engine.cancel_timer.get(%s): %w", cleanID, err)
			}
			var payload ThreadWakeupPayload
			if uErr := json.Unmarshal(tm.PayloadJSON, &payload); uErr != nil || strings.TrimSpace(payload.SpaceID) != boundSpace {
				return 0, fmt.Errorf("cross-space timer cancel denied: %w", domain.ErrForbidden)
			}
		}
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
		if boundSpace != "" {
			timers, err := s.store.Outbox().ListScheduledTimers(ctx, scope, TimerKindThreadWakeup, -1)
			if err != nil {
				return 0, fmt.Errorf("engine.cancel_timers_by_key.list(%s): %w", cleanKey, err)
			}
			var canceled int64
			for _, tm := range timers {
				if tm.CancelOnKey != cleanKey {
					continue
				}
				var payload ThreadWakeupPayload
				if uErr := json.Unmarshal(tm.PayloadJSON, &payload); uErr != nil || strings.TrimSpace(payload.SpaceID) != boundSpace {
					continue
				}
				if ok, cErr := s.store.Outbox().CancelTimerByID(ctx, scope, tm.ID, now); cErr != nil {
					return canceled, fmt.Errorf("engine.cancel_timers_by_key(%s): %w", tm.ID, cErr)
				} else if ok {
					canceled++
				}
			}
			return canceled, nil
		}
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
	timers, err := s.store.Outbox().ListScheduledTimers(ctx, scope, TimerKindThreadWakeup, -1)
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
		if payload.TenantID != scope.TenantID || payload.UserID != scope.UserID || filterThread != "" && payload.ThreadID != filterThread {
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

	if thread.OwnerUserID != scope.UserID {
		return domain.ErrForbidden
	}
	if payload.Delivery != "" {
		if thread.Kind != domain.ThreadKindMain || thread.SpaceID != payload.SpaceID || !payload.ReadOnly {
			return domain.ErrForbidden
		}
		d := wakeupDelivery{timer: tm, payload: payload}
		switch payload.Delivery {
		case "reminder":
			return s.notifyReminder(ctx, scope, thread, d)
		case "independent":
			thread, err = s.followupTarget(ctx, scope, thread, d)
			if errors.Is(err, errWakeupInactive) {
				return nil
			}
			if err != nil {
				return err
			}
		default:
			return domain.ErrInvalidInput
		}
	}
	matter, found, err := s.store.Matters().GetMatterByThread(ctx, scope, thread.ID)
	if err != nil {
		return fmt.Errorf("engine.wakeup_timer.get_matter: %w", err)
	}
	if found && (matter.State == domain.MatterStateDone || matter.State == domain.MatterStateCanceled) {
		return nil
	}
	if found {
		owned, err := goalOwnsWakeup(ctx, s.store, scope, matter, tm.CreatedAt)
		if err != nil || owned {
			return err
		}
	}
	delivery := wakeupDelivery{timer: tm, payload: payload}
	wakeupPrompt := "[Scheduled Wakeup]\n" + payload.Prompt
	if reason := strings.TrimSpace(payload.Reason); reason != "" {
		wakeupPrompt = fmt.Sprintf("[Scheduled Wakeup · %s]\n%s", reason, payload.Prompt)
	}

	wakeupChannel := strings.TrimSpace(payload.CreatorChannel)
	wakeupActor := strings.TrimSpace(payload.CreatorActor)
	wakeupActorID := strings.TrimSpace(payload.CreatorActorID)
	if wakeupChannel == "" || wakeupChannel == "frontdesk" {
		// Never fall back to owner web identity when no verified creator was captured.
		wakeupChannel = "timer"
		wakeupActor = "timer"
		wakeupActorID = ""
	}

	if payload.CreatorTrust == domain.SenderTrustExternal {
		obs.Logger(ctx).Warn("refused firing wakeup timer created by untrusted external sender", "timer_id", tm.ID, "thread_id", payload.ThreadID)
		return nil
	}
	wakeupAudience := domain.NormalizeAudience(payload.Audience)
	if found {
		wakeupAudience = strictestAudience(wakeupAudience, matter.Audience)
	}
	if wakeupAudience == "" {
		wakeupAudience = domain.AudienceOwnerPrivate
	}

	_, err = s.SendThreadTurn(ctx, scope, thread.ID, SendThreadTurnInput{
		wakeup:            &delivery,
		ReadOnly:          payload.ReadOnly,
		Prompt:            wakeupPrompt,
		HarnessInstanceID: payload.HarnessInstanceID,
		Model:             payload.Model,
		Workdir:           payload.Workdir,
		SourceChannel:     wakeupChannel,
		SourceActor:       wakeupActor,
		SourceActorID:     wakeupActorID,
		SourceMessageID:   "timer:" + tm.ID,
		Origin:            "timer",
		SenderTrust:       domain.SenderTrustSystem,
		Audience:          wakeupAudience,
	})
	switch {
	case err == nil, errors.Is(err, errWakeupInactive):
		return nil
	case errors.Is(err, domain.ErrAwaitingApproval), errors.Is(err, domain.ErrBudgetExceeded), errors.Is(err, domain.ErrConflict), payload.Delivery == "independent" && (errors.Is(err, domain.ErrCapacityFull) || errors.Is(err, domain.ErrNodeNotOnline) || errors.Is(err, domain.ErrNodeCapabilityUnsupported)):
		return s.reportBlockedWakeup(ctx, scope, thread, matter, delivery, err)
	default:
		return fmt.Errorf("engine.wakeup_timer.send_turn(%s): %w", thread.ID, err)
	}
}

var errWakeupInactive = errors.New("wakeup canceled or already delivered")

type wakeupDelivery struct {
	timer   domain.Timer
	payload ThreadWakeupPayload
}

// Both inbox and immediate delivery record this source reference in their write
// transaction. A lease replay must not turn an already-dispatched run into a queued follow-up.
func (d wakeupDelivery) check(ctx context.Context, tx domain.Repos, scope domain.AuthScope) error {
	pending, err := tx.Outbox().TimerPending(ctx, scope, d.timer.ID)
	if err != nil {
		return err
	}
	if !pending {
		return errWakeupInactive
	}
	_, delivered, err := tx.Routing().LookupChannelMessageRef(ctx, scope, "timer", "timer:"+d.timer.ID)
	if err != nil {
		return err
	}
	if delivered {
		return errWakeupInactive
	}
	return nil
}

func (d wakeupDelivery) admit(ctx context.Context, tx domain.Repos, scope domain.AuthScope, thread domain.Thread, now time.Time) error {
	if err := d.check(ctx, tx, scope); err != nil {
		return err
	}
	_, claimed, cErr := tx.Routing().ClaimChannelMessageRef(ctx, scope, domain.ChannelMessageRef{
		Channel:           "timer",
		ExternalMessageID: "timer:" + d.timer.ID,
		ThreadID:          thread.ID,
		CreatedAt:         now,
	})
	if cErr != nil {
		return cErr
	}
	if !claimed {
		return errWakeupInactive
	}
	m, found, err := tx.Matters().GetMatterByThread(ctx, scope, thread.ID)
	if err != nil {
		return err
	}
	if found {
		owned, err := goalOwnsWakeup(ctx, tx, scope, m, d.timer.CreatedAt)
		if err != nil {
			return err
		}
		if owned {
			return errWakeupInactive
		}
		switch m.State {
		case domain.MatterStateDone, domain.MatterStateCanceled:
			return errWakeupInactive
		case domain.MatterStateWaitingHuman:
			return domain.ErrAwaitingApproval
		case domain.MatterStateIntake, domain.MatterStateActive, domain.MatterStateVerifying:
		case domain.MatterStateWaitingExternal:
			if err := tx.Matters().TransitionMatterState(ctx, scope, m.ID, m.State, domain.MatterStateActive, now); err != nil {
				return err
			}
		}
	}
	return d.record(ctx, tx, scope, thread, "timer.wakeup.fired", "已接收定时任务 · "+fallbackTitleStr(d.payload.Reason, thread.Title), now)
}

func (d wakeupDelivery) record(ctx context.Context, tx domain.Repos, scope domain.AuthScope, thread domain.Thread, kind, summary string, now time.Time) error {
	if err := tx.Events().AppendEvent(ctx, scope, domain.Event{
		SpaceID: thread.SpaceID, Visibility: domain.VisibilityPrivate, Source: "timer", Identity: domain.IdentitySystem,
		Kind: kind, ThreadID: thread.ID, MatterID: d.payload.MatterID, TraceID: d.timer.TraceID, Summary: summary,
		PayloadJSON: d.timer.PayloadJSON, OccurredAt: now,
	}); err != nil {
		return err
	}
	if d.payload.CronExpr != "" {
		return rescheduleNextCronWakeup(ctx, tx, scope, d.timer, d.payload, now)
	}
	return nil
}

// A skipped occurrence is a system receipt, never an injected user turn or
// an approval. Keep the record in the source conversation when one exists.
func (s *Service) reportBlockedWakeup(ctx context.Context, scope domain.AuthScope, thread domain.Thread, m domain.Matter, d wakeupDelivery, cause error) error {
	now := s.now()
	reason := "会话状态已变化"
	if errors.Is(cause, domain.ErrCapacityFull) {
		reason = "在线设备暂无空闲位置"
	}
	if errors.Is(cause, domain.ErrNodeCapabilityUnsupported) {
		reason = "设备缺少所需执行能力"
	}
	if errors.Is(cause, domain.ErrNodeNotOnline) {
		reason = "没有可用的在线设备"
	}
	if errors.Is(cause, domain.ErrAwaitingApproval) {
		reason = "仍在等待审批"
	}
	if errors.Is(cause, domain.ErrBudgetExceeded) {
		reason = "已超出费用预算"
	}
	text := fmt.Sprintf("「%s」的定时任务未派发，%s。本次不会自动重试。", thread.Title, reason)
	target := thread
	err := s.store.WithTx(ctx, func(ctx context.Context, tx domain.Repos) error {
		if err := d.check(ctx, tx, scope); err != nil {
			return err
		}
		if d.payload.Delivery == "independent" {
			if err := closeUnusedCheck(ctx, tx, scope, m, now); err != nil {
				return err
			}
		}
		if m.OriginThreadID != "" {
			origin, err := tx.Threads().GetThread(ctx, scope, m.OriginThreadID)
			if err != nil && !errors.Is(err, domain.ErrNotFound) {
				return err
			}
			if err == nil && origin.SpaceID == thread.SpaceID && origin.OwnerUserID == scope.UserID && origin.State == domain.ThreadStateOpen {
				target = origin
			}
		}
		sourceID := "timer:" + d.timer.ID
		turn, err := tx.Threads().CreateTurn(ctx, scope, domain.Turn{
			ThreadID: target.ID, Origin: "system", SourceChannel: "timer", SourceActor: "timer",
			SourceMessageID: sourceID, AssistantText: text, Status: domain.TurnStatusSucceeded,
			CreatedAt: now, CompletedAt: &now,
		})
		if err != nil {
			return err
		}
		if err := tx.Routing().RecordChannelMessageRef(ctx, scope, domain.ChannelMessageRef{
			Channel: "timer", ExternalMessageID: sourceID, ThreadID: target.ID, TurnID: turn.ID, CreatedAt: now,
		}); err != nil {
			return err
		}
		if err := tx.Threads().UpdateThreadStatusLine(ctx, scope, thread.ID, text, now); err != nil {
			return err
		}
		return d.record(ctx, tx, scope, thread, "timer.wakeup.blocked", text, now)
	})
	if errors.Is(err, errWakeupInactive) {
		return nil
	}
	if err == nil {
		s.notifyThreadUpdated(scope.TenantID, target)
	}
	return err
}

// RecordTimerDeadLetter appends a structured decision audit event (AGENTS.md §5.1) and posts a
// concise system notice on the source thread when a persistent timer exhausts max_attempts and
// enters dead_letter.
func (s *Service) RecordTimerDeadLetter(ctx context.Context, tm domain.Timer, errMsg string) {
	var payload ThreadWakeupPayload
	if len(tm.PayloadJSON) > 0 {
		if uErr := json.Unmarshal(tm.PayloadJSON, &payload); uErr != nil {
			obs.Logger(ctx).Debug("decode dead-letter timer payload skipped", "timer_id", tm.ID, "kind", tm.Kind, "err", uErr)
		}
	}
	tenantID := strings.TrimSpace(tm.TenantID)
	if tenantID == "" {
		tenantID = domain.DefaultTenantID
	}
	userID := strings.TrimSpace(payload.UserID)
	if userID == "" {
		userID = domain.DefaultOwnerUserID
	}
	scope := domain.AuthScope{TenantID: tenantID, UserID: userID}
	now := s.now()
	cleanErr := truncateRunes(strings.TrimSpace(errMsg), 300)
	if cleanErr == "" {
		cleanErr = "unknown error"
	}
	auditPayload, mErr := json.Marshal(map[string]any{
		"timer_id":     tm.ID,
		"kind":         tm.Kind,
		"key":          tm.Key,
		"thread_id":    payload.ThreadID,
		"matter_id":    payload.MatterID,
		"attempts":     tm.Attempts,
		"max_attempts": tm.MaxAttempts,
		"last_error":   cleanErr,
	})
	if mErr != nil {
		auditPayload = []byte("{}")
	}

	var notifiedThread *domain.Thread
	err := s.store.WithTx(ctx, func(txCtx context.Context, tx domain.Repos) error {
		spaceID := domain.DefaultSpaceID
		var thread domain.Thread
		hasThread := false
		if payload.ThreadID != "" {
			if t, tErr := tx.Threads().GetThread(txCtx, scope, payload.ThreadID); tErr == nil {
				thread = t
				hasThread = true
				if t.SpaceID != "" {
					spaceID = t.SpaceID
				}
			}
		}
		summary := fmt.Sprintf("定时任务（%s）重试 %d 次失败已进入死信队列：%s", fallbackTitleStr(payload.Reason, tm.Kind), tm.Attempts, cleanErr)
		if err := tx.Events().AppendEvent(txCtx, scope, domain.Event{
			SpaceID:     spaceID,
			Visibility:  domain.VisibilityPrivate,
			Source:      "reactor",
			Identity:    domain.IdentitySystem,
			Kind:        "decision.timer.dead_letter",
			ThreadID:    payload.ThreadID,
			MatterID:    payload.MatterID,
			TraceID:     tm.TraceID,
			Summary:     summary,
			PayloadJSON: auditPayload,
			OccurredAt:  now,
		}); err != nil {
			return err
		}
		if hasThread && thread.State == domain.ThreadStateOpen {
			sourceID := "timer-dead:" + tm.ID
			_, already, lErr := tx.Routing().LookupChannelMessageRef(txCtx, scope, "timer", sourceID)
			if lErr == nil && !already {
				turn, cErr := tx.Threads().CreateTurn(txCtx, scope, domain.Turn{
					ThreadID:        thread.ID,
					Origin:          "system",
					SourceChannel:   "timer",
					SourceActor:     "timer",
					SourceMessageID: sourceID,
					AssistantText:   summary,
					Status:          domain.TurnStatusSucceeded,
					CreatedAt:       now,
					CompletedAt:     &now,
				})
				if cErr != nil {
					return cErr
				}
				if rErr := tx.Routing().RecordChannelMessageRef(txCtx, scope, domain.ChannelMessageRef{
					Channel:           "timer",
					ExternalMessageID: sourceID,
					ThreadID:          thread.ID,
					TurnID:            turn.ID,
					CreatedAt:         now,
				}); rErr != nil {
					return rErr
				}
				if uErr := tx.Threads().UpdateThreadStatusLine(txCtx, scope, thread.ID, summary, now); uErr != nil {
					return uErr
				}
				tCopy := thread
				notifiedThread = &tCopy
			}
		}
		return tx.Outbox().EnqueueOutbox(txCtx, scope, domain.OutboxTask{
			ID:             domain.NewID(),
			Topic:          OutboxWorkspaceChanged,
			PayloadJSON:    []byte("{}"),
			TraceID:        tm.TraceID,
			RunAt:          now,
			MaxAttempts:    3,
			IdempotencyKey: "timer.dead_letter:" + tm.ID,
		})
	})
	if err != nil {
		obs.Logger(ctx).Warn("record timer dead-letter decision failed", "timer_id", tm.ID, "err", err)
		return
	}
	if notifiedThread != nil {
		s.notifyThreadUpdated(scope.TenantID, *notifiedThread)
	}
}

func rescheduleNextCronWakeup(ctx context.Context, tx domain.Repos, scope domain.AuthScope, fired domain.Timer, payload ThreadWakeupPayload, now time.Time) error {
	nextCount := payload.RunCount + 1
	if payload.MaxRuns > 0 && nextCount >= payload.MaxRuns {
		return nil
	}
	nextFireAt, normTZ, err := nextCronFireAt(payload.CronExpr, payload.Timezone, now)
	if err != nil {
		return fmt.Errorf("reschedule recurring cron wakeup: %w", err)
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
		return fmt.Errorf("marshal next cron wakeup payload: %w", err)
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
	return tx.Outbox().ScheduleTimer(ctx, scope, nextTimer)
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
