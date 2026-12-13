package engine

import (
	"context"
	"encoding/json/v2"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/obs"
)

// OutboxGoalResume rechecks one explicit request after a decision or its deadline.
const OutboxGoalResume = "goal.resume"
const goalExecuteNow = "execute_now_once"

type goalTrigger struct{ User, Gate string }

func isImmediateGoalGate(g domain.Gate) bool {
	return g.Kind == domain.GateKindHumanQuestion && strings.HasPrefix(g.IdempotencyKey, goalGatePrefix) &&
		len(g.EvidenceRefs) == 1 && strings.HasPrefix(g.EvidenceRefs[0], "turn:") &&
		slices.ContainsFunc(g.Options, func(o domain.GateOption) bool { return o.ID == goalExecuteNow })
}

func queueGoalResume(ctx context.Context, tx domain.Repos, scope domain.AuthScope, g domain.Gate, at time.Time, reason string) error {
	raw, err := json.Marshal(goalTrigger{scope.UserID, g.ID})
	if err != nil {
		return err
	}
	return tx.Outbox().EnqueueOutbox(ctx, scope, domain.OutboxTask{ID: domain.NewID(), Topic: OutboxGoalResume, PayloadJSON: raw, IdempotencyKey: "resume:" + g.ID + ":" + reason, RunAt: at, TraceID: obs.GetCorrelation(ctx).TraceID, MaxAttempts: 5})
}

// The reciprocal gate and web turn references are consumed in the same transaction
// as either run admission or a stop. A redelivery cannot overwrite a later result.
func pendingGoalTurn(ctx context.Context, r domain.Repos, scope domain.AuthScope, g domain.Gate) (goalAnchor, bool, error) {
	if !isGoalExecutionGate(g) || g.TenantID != scope.TenantID || g.OwnerUserID != scope.UserID {
		return goalAnchor{}, false, domain.ErrForbidden
	}
	main, err := r.Threads().GetMainThread(ctx, scope, g.SpaceID)
	if err != nil {
		return goalAnchor{}, false, err
	}
	turn, err := r.Threads().GetTurn(ctx, scope, strings.TrimPrefix(g.EvidenceRefs[0], "turn:"))
	if err != nil {
		return goalAnchor{}, false, err
	}
	if !goalWebTurn(scope, main, turn) {
		return goalAnchor{}, false, domain.ErrForbidden
	}
	var meta domain.TurnTriageMeta
	if err := json.Unmarshal([]byte(turn.TriageMetaJSON), &meta); err != nil {
		return goalAnchor{}, false, err
	}
	return goalAnchor{turn, meta.GoalRefs}, len(meta.GoalRefs) == 1 && meta.GoalPendingGate == g.ID, nil
}

func settleGoalTurn(ctx context.Context, tx domain.Repos, scope domain.AuthScope, id, meta, note string, now time.Time) error {
	if err := tx.Threads().UpdateTurnTriageMeta(ctx, scope, id, meta, now); err != nil {
		return err
	}
	return tx.Threads().CompleteTurn(ctx, scope, id, domain.TurnStatusSucceeded, note, now)
}

// HandleGoalResume dispatches only the approved step, never a new conversational run.
func (s *Service) HandleGoalResume(ctx context.Context, task domain.OutboxTask) error {
	var trigger goalTrigger
	if err := json.Unmarshal(task.PayloadJSON, &trigger); err != nil {
		return err
	}
	scope := domain.AuthScope{TenantID: task.TenantID, UserID: trigger.User}
	g, err := s.store.Gates().GetGate(ctx, scope, trigger.Gate)
	if err != nil {
		return err
	}
	a, pending, err := pendingGoalTurn(ctx, s.store, scope, g)
	if err != nil || !pending {
		return err
	}
	now := s.now()
	stop := func(reason string) error { return s.stopGoalResume(ctx, scope, g, reason) }
	if g.ExpiresAt == nil || !g.ExpiresAt.After(now) {
		return stop("授权已过期，请重新对齐本阶段并申请。")
	}
	if g.State == domain.GateStateOpen {
		return nil
	}
	if g.State != domain.GateStateResolved || g.ChosenOption != goalExecutionOption(g) {
		return stop("未获批准，已停止。需要变更时请重新对齐目标。")
	}
	rows, err := s.Goals(ctx, scope, g.SpaceID, a.refs[0], 0)
	if err != nil {
		return err
	}
	if len(rows) == 0 || rows[0].Matter != g.MatterID || rows[0].Status != "active" || rows[0].Blocker != "" || rows[0].Due < now.UTC().Format(time.DateOnly) {
		return stop("目标已变更、暂停、受阻或过期，请核对阶段。")
	}
	d := goalDispatch{goal: rows[0], anchor: a, automatic: true}
	if isAfterGate(g) {
		d.after = strings.TrimPrefix(g.EvidenceRefs[1], "after:")
		if d.goal.Action == "dispatch" && d.goal.RunID == d.after {
			return nil
		}
		if d.goal.Action != "result" || d.goal.RunID != d.after || d.goal.FollowStep != g.StepID {
			return stop("前序运行或目标已变化，请重新核对计划。")
		}
	}
	issue, err := d.inspect(ctx, s.store, scope, g.SpaceID, now)
	if err != nil {
		return err
	}
	if issue != "" {
		return stop(issue)
	}
	if d.grant.ID != g.ID || d.step.ID != g.StepID || d.matter.ReadOnlyLocked && !d.step.ReadOnly {
		return stop("目标版本、权限或步骤已变化，请重新确认计划。")
	}
	_, err = s.dispatchExistingStep(ctx, scope, d.matter, d.step, &d)
	switch {
	case err == nil:
		return nil
	case errors.Is(err, domain.ErrBudgetExceeded):
		return stop("预算不足，请核对原事项预算和审批。")
	case errors.Is(err, domain.ErrNodeNotOnline), errors.Is(err, domain.ErrDisjointRepoNodes):
		return stop("没有可用节点，请检查节点状态，恢复后重新对齐阶段并申请。")
	case ctx.Err() != nil:
		return ctx.Err()
	default:
		return stop("调度未通过，请核对原事项的节点、计划和授权状态。")
	}
}

func (s *Service) stopGoalResume(ctx context.Context, scope domain.AuthScope, g domain.Gate, reason string) error {
	return s.store.WithTx(ctx, func(ctx context.Context, tx domain.Repos) error {
		now := s.now()
		a, pending, err := pendingGoalTurn(ctx, tx, scope, g)
		if err != nil || !pending {
			return err
		}
		if g.State == domain.GateStateOpen {
			if err := tx.Gates().TransitionGateState(ctx, scope, g.ID, g.State, domain.GateStateExpired, "", "", nil, now); err != nil {
				return err
			}
		}
		meta, err := json.Marshal(domain.TurnTriageMeta{Lane: domain.TriageLaneDirectAnswer, GoalRefs: a.refs})
		if err != nil {
			return err
		}
		text := "未派发。下一步：" + reason + "\n" + goalQuote("目标 "+a.refs[0]+" · 事项 "+g.MatterID+" · 步骤 "+g.StepID+" · 审批 "+g.ID)
		if err := settleGoalTurn(ctx, tx, scope, a.turn.ID, string(meta), text, now); err != nil {
			return err
		}
		return goalNotice(ctx, tx, scope, g.SpaceID, g.MatterID, a.turn.ID, "本次接续已停止，请查看原因", now)
	})
}

// GoalNotice carries routing keys only. The answer stays on the scoped main turn.
type GoalNotice struct{ User, Space, Matter, Turn string }

func goalNotice(ctx context.Context, tx domain.Repos, scope domain.AuthScope, space, matter, turn, summary string, now time.Time) error {
	raw, err := json.Marshal(GoalNotice{scope.UserID, space, matter, turn})
	if err != nil {
		return err
	}
	trace := obs.GetCorrelation(ctx).TraceID
	if err := tx.Events().AppendEvent(ctx, scope, domain.Event{ID: domain.NewID(), Source: "goal", Visibility: domain.VisibilityPrivate, Kind: OutboxGoalChanged, SpaceID: space, MatterID: matter, TraceID: trace, Summary: summary, OccurredAt: now}); err != nil {
		return err
	}
	return tx.Outbox().EnqueueOutbox(ctx, scope, domain.OutboxTask{ID: domain.NewID(), Topic: OutboxGoalChanged, PayloadJSON: raw, IdempotencyKey: "goal-notice:" + turn + ":" + summary, TraceID: trace, RunAt: now, MaxAttempts: 5})
}

// GoalStartAllowed checks the committed dispatch again at the transport boundary.
func GoalStartAllowed(ctx context.Context, tx domain.Repos, scope domain.AuthScope, p DispatchStartRunPayload, now time.Time) (bool, error) {
	g, err := tx.Gates().GetGate(ctx, scope, p.GoalGateID)
	if err != nil {
		return false, err
	}
	if !isGoalExecutionGate(g) || g.State != domain.GateStateResolved || g.ChosenOption != goalExecutionOption(g) || g.OwnerUserID != scope.UserID || g.ActorUserID != scope.UserID || g.ExpiresAt == nil || !g.ExpiresAt.After(now) || g.StepID != p.StepID || g.MatterID != p.MatterID {
		return false, nil
	}
	sent, err := tx.Goals().GoalDispatch(ctx, scope, g.SpaceID, p.RunID)
	if err != nil || sent.Id == "" || sent.Matter != g.MatterID || "turn:"+sent.ReceiptID != g.EvidenceRefs[0] {
		return false, err
	}
	rows, err := tx.Goals().GoalList(ctx, scope, g.SpaceID, sent.Id, 0)
	if err != nil || len(rows) == 0 || rows[0].Version != sent.Version || sent.Due < now.UTC().Format(time.DateOnly) {
		return false, err
	}
	m, err := tx.Matters().GetMatter(ctx, scope, p.MatterID)
	if err != nil {
		return false, err
	}
	if m.State != domain.MatterStateActive || m.SpaceID != g.SpaceID || m.OwnerUserID != scope.UserID || m.ReadOnlyLocked && !p.ReadOnly || m.MaxBudgetUSD > 0 && m.SpentUSD >= m.MaxBudgetUSD {
		return false, nil
	}
	node, err := tx.Nodes().GetNode(ctx, scope, p.NodeID)
	if err != nil || node.State != domain.NodeStateOnline {
		return false, err
	}
	steps, err := tx.Runs().ListStepsByMatter(ctx, scope, m.ID)
	if err != nil {
		return false, err
	}
	if isAfterGate(g) {
		prior, err := tx.Runs().GetRun(ctx, scope, strings.TrimPrefix(g.EvidenceRefs[1], "after:"))
		if err != nil {
			return false, err
		}
		if len(steps) != 2 || prior.State != domain.RunStateSucceeded || prior.MatterID != m.ID || !slices.ContainsFunc(steps, func(st domain.Step) bool { return st.ID == prior.StepID && st.State == domain.StepStateSucceeded }) || !slices.ContainsFunc(steps, func(st domain.Step) bool {
			return st.ID == p.StepID && slices.Equal(st.DependsOn, []string{prior.StepID})
		}) {
			return false, nil
		}
	}
	found := false
	for _, st := range steps {
		switch {
		case st.ID == p.StepID:
			found = st.MatterID == m.ID && st.State == domain.StepStateRunning && st.ReadOnly == p.ReadOnly
		case st.ID == sent.FollowStep && len(steps) == 2 && st.State == domain.StepStatePending && slices.Equal(st.DependsOn, []string{p.StepID}):
			continue
		case st.State != domain.StepStateSkipped && st.State != domain.StepStateSucceeded:
			return false, nil
		}
	}
	gates, err := tx.Gates().ListGatesByMatter(ctx, scope, m.ID)
	if err != nil {
		return false, err
	}
	return found && !slices.ContainsFunc(gates, func(other domain.Gate) bool {
		return other.State == domain.GateStateOpen || other.State == domain.GateStateResolving
	}), nil
}

// ReportGoalUnknown keeps the original receipt visible until journal reconciliation.
func ReportGoalUnknown(ctx context.Context, tx domain.Repos, scope domain.AuthScope, run domain.Run, now time.Time) error {
	if run.StepID == "" || run.MatterID == "" {
		return nil
	}
	m, err := tx.Matters().GetMatter(ctx, scope, run.MatterID)
	if err != nil {
		return err
	}
	sent, err := tx.Goals().GoalDispatch(ctx, scope, m.SpaceID, run.ID)
	if err != nil || sent.Id == "" {
		return err
	}
	note := "执行结果未知，未重试。下一步：请检查节点连接，等待执行日志对账。\n" + goalQuote("事项 "+m.ID+" · 步骤 "+run.StepID+" · 运行 "+run.ID)
	if err := tx.Threads().CompleteTurn(ctx, scope, sent.ReceiptID, domain.TurnStatusSucceeded, note, now); err != nil {
		return err
	}
	err = goalNotice(ctx, tx, scope, m.SpaceID, m.ID, sent.ReceiptID, "执行结果未知，等待节点对账", now)
	if errors.Is(err, domain.ErrConflict) {
		return nil
	}
	return err
}
