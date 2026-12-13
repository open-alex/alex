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

const goalExecuteAfter = "execute_after_success_once"

func linearSuccessor(first, second domain.Step) bool {
	return first.ID != "" && second.ID != first.ID && first.MatterID == second.MatterID &&
		second.State == domain.StepStatePending && slices.Equal(second.DependsOn, []string{first.ID}) && strings.TrimSpace(second.Prompt) != "" && (!first.ReadOnly || second.ReadOnly)
}

func isAfterGate(g domain.Gate) bool {
	return g.Kind == domain.GateKindHumanQuestion && strings.HasPrefix(g.IdempotencyKey, goalGatePrefix) && len(g.EvidenceRefs) == 2 && strings.HasPrefix(g.EvidenceRefs[0], "turn:") && strings.HasPrefix(g.EvidenceRefs[1], "after:") && slices.ContainsFunc(g.Options, func(o domain.GateOption) bool { return o.ID == goalExecuteAfter })
}
func isGoalExecutionGate(g domain.Gate) bool { return isImmediateGoalGate(g) || isAfterGate(g) }
func goalExecutionOption(g domain.Gate) string {
	if isAfterGate(g) {
		return goalExecuteAfter
	}
	return goalExecuteNow
}

func successorReady(g domain.GoalRevision, after string, step domain.Step, steps []domain.Step, runs []domain.Run) bool {
	if g.Action != "result" || g.RunID != after || g.FollowStep != step.ID || len(steps) != 2 {
		return false
	}
	return slices.ContainsFunc(steps, func(first domain.Step) bool {
		return first.State == domain.StepStateSucceeded && linearSuccessor(first, step) && slices.ContainsFunc(runs, func(run domain.Run) bool {
			return run.ID == after && run.StepID == first.ID && run.MatterID == g.Matter && run.State == domain.RunStateSucceeded
		})
	})
}

// RequestGoalNext asks for a separate owner decision for one direct successor.
// No execution is authorized by this request, by the plan or by the first grant.
func (s *Service) RequestGoalNext(ctx context.Context, scope domain.AuthScope, space, id string, version int) error {
	var opened domain.Gate
	err := s.store.WithTx(ctx, func(ctx context.Context, tx domain.Repos) error {
		if err := goalAccess(ctx, tx, scope, space); err != nil {
			return err
		}
		rows, err := tx.Goals().GoalList(ctx, scope, space, id, 0)
		if err != nil {
			return err
		}
		if id == "" || len(rows) == 0 || rows[0].Version != version {
			return domain.ErrConflict
		}
		g := rows[0]
		now := s.now()
		if g.Status != "active" || g.Blocker != "" || g.FollowStep == "" || g.Due < now.UTC().Format(time.DateOnly) {
			return domain.ErrConflict
		}
		run, err := tx.Runs().GetRun(ctx, scope, g.RunID)
		if err != nil {
			return err
		}
		if g.Action == "dispatch" && run.State != domain.RunStateRunning || g.Action == "result" && run.State != domain.RunStateSucceeded {
			return domain.ErrConflict
		}
		d, err := followDispatch(ctx, tx, scope, space, g, run)
		if err != nil {
			return err
		}
		key, err := d.key()
		if err != nil {
			return err
		}
		gates, err := tx.Gates().ListGatesByMatter(ctx, scope, g.Matter)
		if err != nil {
			return err
		}
		for _, gate := range gates {
			if gate.IdempotencyKey == key {
				return nil
			}
			if gate.State == domain.GateStateOpen || gate.State == domain.GateStateResolving {
				return domain.ErrAwaitingApproval
			}
		}
		opened, err = openFollowGate(ctx, tx, scope, d, key, now)
		return err
	})
	if err == nil && opened.ID != "" && s.onGateOpened != nil {
		s.onGateOpened(opened)
	}
	return err
}

// The only permitted version increment between approval and launch is the
// predecessor's own terminal result. No caller-supplied task text is used.
func followDispatch(ctx context.Context, tx domain.Repos, scope domain.AuthScope, space string, g domain.GoalRevision, run domain.Run) (goalDispatch, error) {
	var d goalDispatch
	sent, err := tx.Goals().GoalDispatch(ctx, scope, space, run.ID)
	if err != nil {
		return d, err
	}
	if sent.Id != g.Id || sent.FollowStep == "" || sent.FollowStep != g.FollowStep || sent.Matter != run.MatterID || g.Matter != sent.Matter || sent.Phase != g.Phase || run.TurnID != "" {
		return d, domain.ErrConflict
	}
	switch g.Action {
	case "dispatch":
		if sent.Version != g.Version {
			return d, domain.ErrConflict
		}
		g.Version++
	case "result":
		if sent.Version+1 != g.Version {
			return d, domain.ErrConflict
		}
	default:
		return d, domain.ErrConflict
	}
	m, err := tx.Matters().GetMatter(ctx, scope, g.Matter)
	if err != nil {
		return d, err
	}
	if m.SpaceID != space || m.OwnerUserID != scope.UserID || m.State != domain.MatterStateActive || m.Mode != domain.MatterModeAuto {
		return d, domain.ErrConflict
	}
	steps, err := tx.Runs().ListStepsByMatter(ctx, scope, m.ID)
	if err != nil {
		return d, err
	}
	if len(steps) != 2 {
		return d, domain.ErrConflict
	}
	first, second := steps[0], steps[1]
	if first.ID != run.StepID {
		first, second = second, first
	}
	if first.ID != run.StepID || second.ID != g.FollowStep || !linearSuccessor(first, second) || run.ReadOnly && !second.ReadOnly || m.ReadOnlyLocked && !second.ReadOnly {
		return d, domain.ErrConflict
	}
	if run.State == domain.RunStateSucceeded && first.State != domain.StepStateSucceeded || run.State == domain.RunStateRunning && first.State != domain.StepStateRunning {
		return d, domain.ErrConflict
	}
	return goalDispatch{goal: g, matter: m, step: second, after: run.ID, automatic: true}, nil
}

func openFollowGate(ctx context.Context, tx domain.Repos, scope domain.AuthScope, d goalDispatch, key string, now time.Time) (domain.Gate, error) {
	main, err := tx.Threads().GetMainThread(ctx, scope, d.matter.SpaceID)
	if err != nil {
		return domain.Gate{}, err
	}
	origin, err := tx.Threads().GetTurn(ctx, scope, d.goal.ReceiptID)
	if err != nil {
		return domain.Gate{}, err
	}
	if !goalWebTurn(scope, main, origin) {
		return domain.Gate{}, domain.ErrForbidden
	}
	expires := now.Add(goalGrantTTL)
	receipt := domain.NewID()
	g := domain.Gate{ID: domain.NewID(), TenantID: scope.TenantID, OwnerUserID: scope.UserID, SpaceID: main.SpaceID, MatterID: d.matter.ID, ThreadID: d.matter.ThreadID, StepID: d.step.ID, Kind: domain.GateKindHumanQuestion, State: domain.GateStateOpen, IdempotencyKey: key, ExpiresAt: &expires, CreatedAt: now, UpdatedAt: now,
		EvidenceRefs: []string{"turn:" + receipt, "after:" + d.after}, Title: "单独授权下一步 · " + d.step.Name,
		Summary: fmt.Sprintf("仅在前序运行 %s 和步骤均成功后执行一次。目标 %s 第 %d 阶段，步骤 %s，只读 %t。24 小时内有效，目标或计划变化即停止，不自动验收。\n%s", d.after, d.goal.Name, d.goal.Phase, d.step.ID, d.step.ReadOnly, goalQuote(d.step.Prompt)),
		Options: []domain.GateOption{{ID: goalExecuteAfter, Label: "前步成功后仅执行本步一次"}, {ID: "decline", Label: "不授权"}}}
	meta, err := json.Marshal(domain.TurnTriageMeta{Lane: domain.TriageLaneDirectAnswer, GoalRefs: []string{d.goal.Id}, GoalPendingGate: g.ID})
	if err != nil {
		return domain.Gate{}, err
	}
	if _, err := tx.Threads().CreateTurn(ctx, scope, domain.Turn{ID: receipt, ThreadID: main.ID, SourceChannel: "web", Origin: "web", UserText: "申请独立授权下一步", AssistantText: "待单独审批及前序成功，尚未派发。\n" + goalQuote(g.Title+" · "+g.ID), TriageMetaJSON: string(meta), Status: domain.TurnStatusSucceeded, CreatedAt: now, CompletedAt: &now}); err != nil {
		return domain.Gate{}, err
	}
	if err := tx.Gates().CreateGate(ctx, scope, g); err != nil {
		return domain.Gate{}, err
	}
	if err := queueGoalResume(ctx, tx, scope, g, expires, "expiry"); err != nil {
		return domain.Gate{}, err
	}
	if err := tx.Events().AppendEvent(ctx, scope, domain.Event{ID: domain.NewID(), Kind: "gate.goal_next.opened", Source: "goal", SpaceID: g.SpaceID, ThreadID: g.ThreadID, MatterID: g.MatterID, StepID: g.StepID, GateID: g.ID, Visibility: domain.VisibilityPrivate, Summary: g.Title, TraceID: obs.GetCorrelation(ctx).TraceID, OccurredAt: now}); err != nil {
		return domain.Gate{}, err
	}
	return g, goalStepChanged(ctx, tx, scope, g.SpaceID, main.ID, "下一步待单独审批", now)
}

type completionReview struct {
	reason, next, block string
	queued              bool
}

func reviewCompletion(ctx context.Context, tx domain.Repos, scope domain.AuthScope, run domain.Run, sent, current domain.GoalRevision, now time.Time) (completionReview, error) {
	stop := func(reason string) completionReview {
		return completionReview{reason: reason, block: reason, next: "核对原事项、证据和阶段范围后重新对齐，不自动重试"}
	}
	m, err := tx.Matters().GetMatter(ctx, scope, sent.Matter)
	if err != nil {
		return completionReview{}, err
	}
	var decision completionReview
	switch {
	case run.State != domain.RunStateSucceeded:
		decision = stop("前序运行未成功，禁止接续")
	case current.Status != "active" || current.Version != sent.Version || current.Blocker != "" || current.Due < now.UTC().Format(time.DateOnly):
		decision = stop("目标暂停、变更、受阻或到期")
	case m.State != domain.MatterStateActive:
		decision = stop("事项已停止或进入验收")
	}
	gates, err := tx.Gates().ListGatesByMatter(ctx, scope, m.ID)
	if err != nil {
		return completionReview{}, err
	}
	var grant domain.Gate
	for _, g := range gates {
		if isAfterGate(g) && g.EvidenceRefs[1] == "after:"+run.ID && g.StepID == sent.FollowStep {
			grant = g
		}
	}
	if decision.block == "" {
		d, err := followDispatch(ctx, tx, scope, m.SpaceID, current, run)
		if err != nil {
			if !errors.Is(err, domain.ErrConflict) {
				return completionReview{}, err
			}
			decision = stop("缺少唯一就绪的直接后继或前步证据不一致")
		} else {
			decision, err = evaluateFollowGate(ctx, tx, scope, d, grant, now)
			if err != nil {
				return completionReview{}, err
			}
		}
	}
	if grant.ID != "" && decision.block != "" {
		if err := closeFollowRequest(ctx, tx, scope, grant, decision, now); err != nil {
			return completionReview{}, err
		}
	}
	return decision, nil
}

func evaluateFollowGate(ctx context.Context, tx domain.Repos, scope domain.AuthScope, d goalDispatch, g domain.Gate, now time.Time) (completionReview, error) {
	review := completionReview{reason: "前步执行成功，目标尚未验收", next: d.step.Name + " · 请在目标详情申请下一步独立授权"}
	if g.ID == "" {
		return review, nil
	}
	key, err := d.key()
	if err != nil {
		return completionReview{}, err
	}
	switch {
	case key != g.IdempotencyKey || g.ExpiresAt == nil || !g.ExpiresAt.After(now):
		review.block = "计划或授权已失效"
		review.next = "重新对齐后申请授权"
	case g.State == domain.GateStateOpen:
		review.next = "等待下一步单独审批 " + g.ID
	case g.State != domain.GateStateResolved || g.ChosenOption != goalExecuteAfter || g.ActorUserID != scope.UserID || g.ResolvedAt == nil || g.ResolvedAt.After(now):
		review.block = "下一步未获有效授权"
		review.next = "保留结果，若需继续请重新对齐"
	default:
		review.queued = true
		review.next = d.step.Name + " · 独立授权已记录，等待调度重验。审批 " + g.ID
		if err := queueGoalResume(ctx, tx, scope, g, now, "completion"); err != nil {
			return completionReview{}, err
		}
	}
	return review, nil
}

func closeFollowRequest(ctx context.Context, tx domain.Repos, scope domain.AuthScope, g domain.Gate, r completionReview, now time.Time) error {
	a, pending, err := pendingGoalTurn(ctx, tx, scope, g)
	if err != nil || !pending {
		return err
	}
	if g.State == domain.GateStateOpen {
		if err := tx.Gates().TransitionGateState(ctx, scope, g.ID, g.State, domain.GateStateCanceled, "", "", nil, now); err != nil {
			return err
		}
	}
	meta, err := json.Marshal(domain.TurnTriageMeta{Lane: domain.TriageLaneDirectAnswer, GoalRefs: a.refs})
	if err != nil {
		return err
	}
	return settleGoalTurn(ctx, tx, scope, a.turn.ID, string(meta), "未派发。"+r.block+"。"+r.next+"\n"+goalQuote(g.EvidenceRefs[1]), now)
}

// A scheduled turn on the same managed matter must not race the step outbox.
func goalOwnsWakeup(ctx context.Context, r domain.Repos, scope domain.AuthScope, m domain.Matter, created time.Time) (bool, error) {
	if isTopicPlan(m) {
		return true, nil
	}
	gates, err := r.Gates().ListGatesByMatter(ctx, scope, m.ID)
	if err != nil {
		return false, err
	}
	for _, g := range gates {
		if !isGoalExecutionGate(g) || g.OwnerUserID != scope.UserID || g.SpaceID != m.SpaceID {
			continue
		}
		if g.State == domain.GateStateOpen || g.State == domain.GateStateResolving || !created.After(g.UpdatedAt) {
			return true, nil
		}
		if g.ChosenOption != goalExecutionOption(g) {
			continue
		}
		// Only suppress timers overlapping this delegation. A later explicit
		// reminder remains independent of a completed historical grant.
		turn, err := r.Threads().GetTurn(ctx, scope, strings.TrimPrefix(g.EvidenceRefs[0], "turn:"))
		if err != nil {
			return false, err
		}
		if turn.CompletedAt != nil && !created.After(*turn.CompletedAt) {
			return true, nil
		}
		var meta domain.TurnTriageMeta
		if err := json.Unmarshal([]byte(turn.TriageMetaJSON), &meta); err != nil {
			return false, err
		}
		if meta.GoalPendingGate == g.ID {
			return true, nil
		}
		if meta.GoalResultRunID == "" {
			runs, err := r.Runs().ListRunsByMatter(ctx, scope, m.ID)
			if err != nil {
				return false, err
			}
			if slices.ContainsFunc(runs, func(run domain.Run) bool { return run.StepID == g.StepID }) {
				return true, nil
			}
		}
	}
	return false, nil
}
