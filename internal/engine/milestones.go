package engine

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/obs"
)

// MatterMilestonePayload is the JSON body stored in OutboxTopicMatterMilestone when a derived
// Matter (one with OriginThreadID set) enters a human-relevant milestone state.
type MatterMilestonePayload struct {
	TenantID             string             `json:"tenant_id"`
	UserID               string             `json:"user_id"`
	SpaceID              string             `json:"space_id"`
	MatterID             string             `json:"matter_id"`
	MatterThreadID       string             `json:"matter_thread_id"`
	OriginThreadID       string             `json:"origin_thread_id"`
	OriginTurnID         string             `json:"origin_turn_id,omitempty"`
	SourceChannel        string             `json:"source_channel,omitempty"`
	Audience             domain.Audience    `json:"audience,omitempty"`
	Title                string             `json:"title"`
	FromState            domain.MatterState `json:"from_state"`
	ToState              domain.MatterState `json:"to_state"`
	Summary              string             `json:"summary"`
	ReadOnly             bool               `json:"readonly,omitempty"`
	SuppressExternalEcho bool               `json:"suppress_external_echo,omitempty"`
	Outcome              string             `json:"outcome,omitempty"`
	ErrorCode            string             `json:"error_code,omitempty"`
	OccurredAt           time.Time          `json:"occurred_at"`
}

type matterMilestoneOpts struct {
	readOnly             bool
	suppressExternalEcho bool
	outcome              string
	errorCode            string
}

func isMatterMilestoneState(state domain.MatterState) bool {
	switch state {
	case domain.MatterStateWaitingHuman,
		domain.MatterStateVerifying,
		domain.MatterStateDone,
		domain.MatterStateCanceled:
		return true
	case domain.MatterStateIntake,
		domain.MatterStateActive,
		domain.MatterStateWaitingExternal:
		return false
	default:
		return false
	}
}

// enqueueMatterMilestoneTx enqueues a transactional Outbox notification whenever a forked Matter
// reaches waiting_human, verifying, done, or canceled so its origin Thread (and any bound IM chat)
// receives a zero-token low-noise status receipt.
func enqueueMatterMilestoneTx(
	ctx context.Context,
	tx domain.Repos,
	scope domain.AuthScope,
	matter domain.Matter,
	from domain.MatterState,
	to domain.MatterState,
	summary string,
	now time.Time,
) error {
	return enqueueMatterMilestoneTxWithMeta(ctx, tx, scope, matter, from, to, summary, matterMilestoneOpts{}, now)
}

func enqueueMatterMilestoneTxWithOpts(
	ctx context.Context,
	tx domain.Repos,
	scope domain.AuthScope,
	matter domain.Matter,
	from domain.MatterState,
	to domain.MatterState,
	summary string,
	readOnly bool,
	suppressExternalEcho bool,
	now time.Time,
) error {
	return enqueueMatterMilestoneTxWithMeta(ctx, tx, scope, matter, from, to, summary, matterMilestoneOpts{
		readOnly:             readOnly,
		suppressExternalEcho: suppressExternalEcho,
	}, now)
}

func enqueueMatterMilestoneTxWithMeta(
	ctx context.Context,
	tx domain.Repos,
	scope domain.AuthScope,
	matter domain.Matter,
	from domain.MatterState,
	to domain.MatterState,
	summary string,
	opts matterMilestoneOpts,
	now time.Time,
) error {
	if matter.OriginThreadID == "" || matter.OriginThreadID == matter.ThreadID {
		return nil
	}
	if from == to || !isMatterMilestoneState(to) {
		return nil
	}
	payload := MatterMilestonePayload{
		TenantID:             scope.TenantID,
		UserID:               scope.UserID,
		SpaceID:              matter.SpaceID,
		MatterID:             matter.ID,
		MatterThreadID:       matter.ThreadID,
		OriginThreadID:       matter.OriginThreadID,
		OriginTurnID:         matter.OriginTurnID,
		SourceChannel:        resolveMatterOriginChannel(ctx, tx, scope, matter),
		Audience:             matter.Audience,
		Title:                matter.Title,
		FromState:            from,
		ToState:              to,
		Summary:              strings.TrimSpace(summary),
		ReadOnly:             opts.readOnly,
		SuppressExternalEcho: opts.suppressExternalEcho,
		Outcome:              strings.TrimSpace(opts.outcome),
		ErrorCode:            strings.TrimSpace(opts.errorCode),
		OccurredAt:           now,
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("engine.matter_milestone.marshal(%s): %w", matter.ID, err)
	}
	return tx.Outbox().EnqueueOutbox(ctx, scope, domain.OutboxTask{
		ID:             domain.NewID(),
		Topic:          OutboxTopicMatterMilestone,
		PayloadJSON:    body,
		IdempotencyKey: fmt.Sprintf("matter_milestone:%s:%s:%d", matter.ID, to, now.UnixNano()),
		TraceID:        obs.GetCorrelation(ctx).TraceID,
		RunAt:          now,
		MaxAttempts:    5,
	})
}

// HandleMatterMilestoneOutbox implements reactor.OutboxHandler for OutboxTopicMatterMilestone.
// It appends a zero-token system receipt Turn onto the origin Thread, logs a timeline Event, and
// invokes the live SSE hook so Web UI and IM bridges can render a clickable status receipt.
func (s *Service) HandleMatterMilestoneOutbox(ctx context.Context, task domain.OutboxTask) error {
	var payload MatterMilestonePayload
	if err := json.Unmarshal(task.PayloadJSON, &payload); err != nil {
		return fmt.Errorf("engine.matter_milestone.unmarshal: %w", err)
	}
	if payload.OriginThreadID == "" || payload.MatterID == "" {
		return nil
	}
	scope := domain.AuthScope{TenantID: payload.TenantID, UserID: payload.UserID}
	if scope.TenantID == "" {
		scope = domain.DefaultAuthScope()
	}
	originThread, err := s.store.Threads().GetThread(ctx, scope, payload.OriginThreadID)
	if err != nil {
		if errors.Is(err, domain.ErrNotFound) {
			return nil
		}
		return fmt.Errorf("engine.matter_milestone.get_origin_thread(%s): %w", payload.OriginThreadID, err)
	}
	if strings.TrimSpace(payload.SourceChannel) == "" {
		if m, mErr := s.store.Matters().GetMatter(ctx, scope, payload.MatterID); mErr == nil {
			payload.SourceChannel = resolveMatterOriginChannel(ctx, s.store, scope, m)
		} else {
			payload.SourceChannel = strings.TrimSpace(originThread.SourceChannel)
		}
	}
	now := s.now()
	if !payload.OccurredAt.IsZero() {
		now = payload.OccurredAt
	}
	receiptText := formatMatterMilestoneText(payload)
	sourceMsgID := fmt.Sprintf("milestone:%s:%s:%s:%d", payload.MatterID, payload.MatterThreadID, payload.ToState, now.UnixNano())
	var createdTurn domain.Turn
	err = s.store.WithTx(ctx, func(ctx context.Context, tx domain.Repos) error {
		// The same durable outbox item can be leased again after a crash.
		// Use its ID for the receipt so retries do not add turns or replay hooks.
		previous, lookupErr := tx.Threads().GetTurn(ctx, scope, task.ID)
		if lookupErr == nil {
			if previous.ThreadID != originThread.ID || previous.SourceMessageID != sourceMsgID || previous.Origin != "system" {
				return fmt.Errorf("milestone receipt ID already used: %w", domain.ErrConflict)
			}
			return nil
		}
		if !errors.Is(lookupErr, domain.ErrNotFound) {
			return fmt.Errorf("get milestone receipt: %w", lookupErr)
		}
		var tErr error
		createdTurn, tErr = tx.Threads().CreateTurn(ctx, scope, domain.Turn{
			ID:              task.ID,
			TenantID:        scope.TenantID,
			ThreadID:        originThread.ID,
			SourceChannel:   "engine",
			SourceActor:     "matter",
			SourceMessageID: sourceMsgID,
			Origin:          "system",
			UserText:        "",
			AssistantText:   receiptText,
			Status:          domain.TurnStatusSucceeded,
			CreatedAt:       now,
			CompletedAt:     &now,
		})
		if tErr != nil {
			return tErr
		}
		return tx.Events().AppendEvent(ctx, scope, domain.Event{
			SpaceID:     originThread.SpaceID,
			Visibility:  domain.VisibilitySpace,
			Source:      "matter",
			Identity:    domain.IdentitySystem,
			Kind:        "matter.milestone",
			ThreadID:    originThread.ID,
			MatterID:    payload.MatterID,
			TraceID:     task.TraceID,
			Summary:     receiptText,
			PayloadJSON: task.PayloadJSON,
			OccurredAt:  now,
		})
	})
	if err != nil {
		return fmt.Errorf("engine.matter_milestone.tx(%s): %w", payload.MatterID, err)
	}
	if createdTurn.ID != "" && s.onMatterMilestone != nil {
		s.onMatterMilestone(payload, createdTurn)
	}
	return nil
}

func matterStateLabelCN(state domain.MatterState) string {
	switch state {
	case domain.MatterStateWaitingHuman:
		return "待决策"
	case domain.MatterStateVerifying:
		return "待确认"
	case domain.MatterStateDone:
		return "已完成"
	case domain.MatterStateCanceled:
		return "已取消"
	case domain.MatterStateWaitingExternal:
		return "等待外部"
	case domain.MatterStateActive:
		return "进行中"
	case domain.MatterStateIntake:
		return "待开始"
	default:
		return string(state)
	}
}

func formatMatterMilestoneText(p MatterMilestonePayload) string {
	title := strings.TrimSpace(p.Title)
	if title == "" {
		title = p.MatterID
	}
	label := matterStateLabelCN(p.ToState)
	if summary := strings.TrimSpace(p.Summary); summary != "" {
		return fmt.Sprintf("派生事项 **%s** 已进入「%s」：%s", title, label, summary)
	}
	return fmt.Sprintf("派生事项 **%s** 已进入「%s」。", title, label)
}

const maxMilestoneSummaryRunes = 800

func isMeaningfulOriginChannel(ch string) bool {
	c := strings.ToLower(strings.TrimSpace(ch))
	return c != "" && c != "engine" && c != "system" && c != "frontdesk" && c != "delegation"
}

// resolveMatterOriginChannel determines the real originating channel for a derived Matter.
// It checks the triggering origin Turn first because canonical Space main threads often record
// "web" from initial creation even when a request arrived over an IM channel (e.g. "feishu:personal").
func resolveMatterOriginChannel(ctx context.Context, repos domain.Repos, scope domain.AuthScope, matter domain.Matter) string {
	if matter.OriginTurnID != "" {
		if turn, err := repos.Threads().GetTurn(ctx, scope, matter.OriginTurnID); err == nil && isMeaningfulOriginChannel(turn.SourceChannel) {
			return strings.TrimSpace(turn.SourceChannel)
		}
	}
	if isMeaningfulOriginChannel(matter.SourceChannel) {
		return strings.TrimSpace(matter.SourceChannel)
	}
	if matter.OriginThreadID != "" {
		if th, err := repos.Threads().GetThread(ctx, scope, matter.OriginThreadID); err == nil && isMeaningfulOriginChannel(th.SourceChannel) {
			return strings.TrimSpace(th.SourceChannel)
		}
	}
	return strings.TrimSpace(matter.SourceChannel)
}

func (s *Service) completeDerivedMatterTurnMilestone(ctx context.Context, scope domain.AuthScope, run domain.Run, now time.Time) {
	if run.MatterID == "" {
		return
	}
	matter, err := s.store.Matters().GetMatter(ctx, scope, run.MatterID)
	if err != nil || matter.OriginThreadID == "" || matter.OriginThreadID == matter.ThreadID {
		return
	}
	rawSummary := strings.TrimSpace(run.Summary)
	if run.TurnID != "" {
		if turn, tErr := s.store.Threads().GetTurn(ctx, scope, run.TurnID); tErr == nil {
			if txt := strings.TrimSpace(turn.AssistantText); txt != "" {
				rawSummary = txt
			}
		}
	}
	if rawSummary == "" || rawSummary == "agy turn completed" {
		return
	}
	summary := truncateRunes(rawSummary, maxMilestoneSummaryRunes)
	traceID := obs.GetCorrelation(ctx).TraceID
	if traceID == "" {
		traceID = run.TraceID
	}
	var (
		promoted              *domain.MergeQueueEntry
		autoCompletedThreadID string
	)
	err = s.store.WithTx(ctx, func(ctx context.Context, tx domain.Repos) error {
		cur, gErr := tx.Matters().GetMatter(ctx, scope, matter.ID)
		if gErr != nil {
			return gErr
		}
		// A failed drain leaves the owner's follow-up queued. Recheck under
		// the delivery transaction so a concurrent new turn also takes priority.
		pending, err := tx.Threads().ListQueuedThreadInbox(ctx, scope, cur.ThreadID, 1)
		if err != nil || len(pending) > 0 {
			return err
		}
		steps, err := tx.Runs().ListStepsByMatter(ctx, scope, cur.ID)
		if err != nil || len(steps) > 0 {
			return err
		}
		runs, err := tx.Runs().ListRunsByThread(ctx, scope, cur.ThreadID)
		if err != nil || len(runs) == 0 || runs[len(runs)-1].ID != run.ID {
			return err
		}
		if cur.State == domain.MatterStateIntake {
			if tErr := tx.Matters().TransitionMatterState(ctx, scope, cur.ID, domain.MatterStateIntake, domain.MatterStateActive, now); tErr != nil {
				return tErr
			}
			cur.State = domain.MatterStateActive
		}
		if cur.State != domain.MatterStateActive {
			return nil
		}
		// Never auto-complete (or prematurely enter verifying) if an open Gate (e.g. permission_request)
		// is awaiting owner input on this Matter or its Thread; closeMatterTx would cancel open Gates.
		openGate, gCheckErr := hasOpenGateTx(ctx, tx, scope, cur.ID, cur.ThreadID)
		if gCheckErr != nil {
			return gCheckErr
		}
		if openGate {
			return nil
		}
		// Pure read-only derived matters (e.g. code review, repo search, research) with zero write runs
		// auto-complete directly into done so owners are never forced through redundant "verifying" clicks.
		allReadOnly := run.ReadOnly && cur.Mode != domain.MatterModeDesign &&
			!slices.ContainsFunc(runs, func(r domain.Run) bool { return !r.ReadOnly })
		targetState := domain.MatterStateVerifying
		eventSummary := fmt.Sprintf("Derived matter %s entered verifying after worker turn completed", cur.ID)
		if allReadOnly {
			targetState = domain.MatterStateDone
			eventSummary = fmt.Sprintf("Read-only derived matter %s auto-completed after worker turn succeeded", cur.ID)
		}
		if tErr := tx.Matters().TransitionMatterState(ctx, scope, cur.ID, domain.MatterStateActive, targetState, now); tErr != nil {
			return tErr
		}
		if allReadOnly {
			var cErr error
			promoted, cErr = closeMatterTx(ctx, tx, scope, cur, runs, domain.MatterStateDone, now)
			if cErr != nil {
				return cErr
			}
			autoCompletedThreadID = cur.ThreadID
		}
		if eErr := tx.Events().AppendEvent(ctx, scope, domain.Event{
			SpaceID:    cur.SpaceID,
			Visibility: domain.VisibilitySpace,
			Source:     "engine",
			Identity:   domain.IdentitySystem,
			Kind:       "matter.state_changed",
			ThreadID:   cur.ThreadID,
			MatterID:   cur.ID,
			RunID:      run.ID,
			TraceID:    traceID,
			Summary:    eventSummary,
			OccurredAt: now,
		}); eErr != nil {
			return eErr
		}
		return enqueueMatterMilestoneTxWithOpts(ctx, tx, scope, cur, domain.MatterStateActive, targetState, summary, allReadOnly, false, now)
	})
	if err != nil && !errors.Is(err, domain.ErrConflict) {
		obs.Logger(ctx).Warn("emit derived matter turn milestone failed", "matter_id", matter.ID, "run_id", run.ID, "err", err)
		return
	}
	if promoted != nil {
		s.advancePromotedEntry(ctx, scope, promoted)
	}
	if autoCompletedThreadID != "" {
		s.scheduleAutoSediment(scope, autoCompletedThreadID, true)
	}
}

func hasOpenGateTx(ctx context.Context, tx domain.Repos, scope domain.AuthScope, matterID, threadID string) (bool, error) {
	if matterID != "" {
		gates, gErr := tx.Gates().ListGatesByMatter(ctx, scope, matterID)
		if gErr != nil {
			return false, gErr
		}
		for _, g := range gates {
			if g.State == domain.GateStateOpen {
				return true, nil
			}
		}
	}
	if threadID != "" {
		gates, gErr := tx.Gates().ListGatesByThread(ctx, scope, threadID)
		if gErr != nil {
			return false, gErr
		}
		for _, g := range gates {
			if g.State == domain.GateStateOpen {
				return true, nil
			}
		}
	}
	return false, nil
}

// failDerivedMatterTurnMilestone transitions a derived Matter from active to waiting_human and
// emits a transactional matter.milestone receipt onto its origin Thread when its worker Turn Run
// terminates in failure with no retries or queued follow-ups remaining.
func (s *Service) failDerivedMatterTurnMilestone(ctx context.Context, scope domain.AuthScope, run domain.Run, now time.Time) {
	if run.MatterID == "" || run.State == domain.RunStateSucceeded || run.State == domain.RunStateCanceled {
		return
	}
	matter, err := s.store.Matters().GetMatter(ctx, scope, run.MatterID)
	if err != nil || matter.OriginThreadID == "" || matter.OriginThreadID == matter.ThreadID {
		return
	}
	errMsg := strings.TrimSpace(run.ErrorMessage)
	runSum := strings.TrimSpace(run.Summary)
	detail := fallbackTitleStr(errMsg, runSum)
	if runSum != "" && strings.HasPrefix(strings.ToLower(errMsg), "warning:") && !strings.HasPrefix(strings.ToLower(runSum), "warning:") {
		detail = runSum
	}
	if detail == "" {
		detail = "执行异常中止"
	}
	whereParts := make([]string, 0, 2)
	if n := strings.TrimSpace(run.NodeID); n != "" {
		whereParts = append(whereParts, n)
	}
	if h := strings.TrimSpace(run.HarnessInstanceID); h != "" {
		whereParts = append(whereParts, h)
	}
	prefix := "子任务执行失败"
	if run.State == domain.RunStateFailedQuota {
		prefix = "子任务额度受限且无可用备选节点"
	}
	if len(whereParts) > 0 {
		prefix += "（" + strings.Join(whereParts, " / ") + "）"
	}
	summary := truncateRunes(prefix+"："+strings.ReplaceAll(detail, "\n", " "), maxMilestoneSummaryRunes)
	traceID := obs.GetCorrelation(ctx).TraceID
	if traceID == "" {
		traceID = run.TraceID
	}
	err = s.store.WithTx(ctx, func(ctx context.Context, tx domain.Repos) error {
		cur, gErr := tx.Matters().GetMatter(ctx, scope, matter.ID)
		if gErr != nil {
			return gErr
		}
		pending, pErr := tx.Threads().ListQueuedThreadInbox(ctx, scope, cur.ThreadID, 1)
		if pErr != nil || len(pending) > 0 {
			return pErr
		}
		steps, sErr := tx.Runs().ListStepsByMatter(ctx, scope, cur.ID)
		if sErr != nil || len(steps) > 0 {
			return sErr
		}
		runs, rErr := tx.Runs().ListRunsByThread(ctx, scope, cur.ThreadID)
		if rErr != nil || len(runs) == 0 || runs[len(runs)-1].ID != run.ID {
			return rErr
		}
		if cur.State == domain.MatterStateIntake {
			if tErr := tx.Matters().TransitionMatterState(ctx, scope, cur.ID, domain.MatterStateIntake, domain.MatterStateActive, now); tErr != nil {
				return tErr
			}
			cur.State = domain.MatterStateActive
		}
		if cur.State != domain.MatterStateActive {
			return nil
		}
		openGate, gCheckErr := hasOpenGateTx(ctx, tx, scope, cur.ID, cur.ThreadID)
		if gCheckErr != nil {
			return gCheckErr
		}
		if openGate {
			return nil
		}
		if tErr := tx.Matters().TransitionMatterState(ctx, scope, cur.ID, domain.MatterStateActive, domain.MatterStateWaitingHuman, now); tErr != nil {
			return tErr
		}
		if eErr := tx.Events().AppendEvent(ctx, scope, domain.Event{
			SpaceID:    cur.SpaceID,
			Visibility: domain.VisibilitySpace,
			Source:     "engine",
			Identity:   domain.IdentitySystem,
			Kind:       "matter.run_failed",
			ThreadID:   cur.ThreadID,
			MatterID:   cur.ID,
			RunID:      run.ID,
			TraceID:    traceID,
			Summary:    summary,
			OccurredAt: now,
		}); eErr != nil {
			return eErr
		}
		outcome := "failed"
		if run.State == domain.RunStateFailedQuota {
			outcome = "quota_exhausted"
		}
		return enqueueMatterMilestoneTxWithMeta(ctx, tx, scope, cur, domain.MatterStateActive, domain.MatterStateWaitingHuman, summary, matterMilestoneOpts{
			readOnly:  run.ReadOnly,
			outcome:   outcome,
			errorCode: run.ErrorCode,
		}, now)
	})
	if err != nil && !errors.Is(err, domain.ErrConflict) {
		obs.Logger(ctx).Warn("emit derived matter failure milestone failed", "matter_id", matter.ID, "run_id", run.ID, "err", err)
	}
}
