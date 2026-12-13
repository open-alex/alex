package engine

import (
	"context"
	"crypto/sha256"
	"encoding/json/v2"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/obs"
)

const (
	goalChoice     = "__resume_goal_step__"
	goalGatePrefix = "goal-step:"
	goalGrantTTL   = 24 * time.Hour
)

type goalAnchor struct {
	turn domain.Turn
	refs []string
}

func (s *Service) recentGoal(ctx context.Context, scope domain.AuthScope, main domain.Thread) (*goalAnchor, error) {
	rows, err := s.store.Threads().ListRecentCompletedTurns(ctx, scope, main.ID, 1)
	if err != nil || len(rows) == 0 || !goalWebTurn(scope, main, rows[0]) || rows[0].TriageMetaJSON == "" {
		return nil, err
	}
	var meta domain.TurnTriageMeta
	if err := json.Unmarshal([]byte(rows[0].TriageMetaJSON), &meta); err != nil {
		return nil, err
	}
	if len(meta.GoalRefs) == 0 {
		return nil, nil
	}
	return &goalAnchor{rows[0], meta.GoalRefs}, nil
}

type goalDispatch struct {
	anchor    goalAnchor
	goal      domain.GoalRevision
	matter    domain.Matter
	step      domain.Step
	grant     domain.Gate
	question  string
	receipt   domain.Turn
	automatic bool
	follow    string
	after     string
}

func (s *Service) continueGoal(ctx context.Context, scope domain.AuthScope, main domain.Thread, in SendFrontDeskInput, prompt string, a goalAnchor, out ClassifierOutput) (FrontDeskResult, error) {
	stop := func(reason string) (FrontDeskResult, error) {
		meta := domain.TurnTriageMeta{Lane: domain.TriageLaneDirectAnswer, GoalRefs: a.refs}
		receipt, err := s.createFrontDeskReceiptTurn(ctx, scope, main.ID, prompt, reason, meta, s.now())
		return FrontDeskResult{MainThreadID: main.ID, Lane: meta.Lane, Turn: &receipt, ReplyText: reason}, err
	}
	if len(a.refs) != 1 {
		return stop("有多个候选目标，请先指定目标及要推进的事项。")
	}
	rows, err := s.Goals(ctx, scope, main.SpaceID, a.refs[0], 0)
	if err != nil {
		return FrontDeskResult{}, err
	}
	if len(rows) == 0 {
		return stop("原目标不可用，请重新选择。")
	}
	g := rows[0]
	if strings.HasPrefix(out.Backend, "heuristic") {
		return stop("当前分诊无法可靠判断是否接续，未执行。请明确指向已有事项，或在原事项查看计划。")
	}
	if !clearContinuation(out) {
		return stop("请确认是继续原目标的下一步，还是另有安排。未派发。\n" + goalQuote(g.Name+" · "+g.Next))
	}
	if g.Action == "dispatch" || g.Action == "result" {
		receipt, err := s.store.Threads().GetTurn(ctx, scope, g.ReceiptID)
		if err != nil {
			return FrontDeskResult{}, err
		}
		if receipt.ThreadID != main.ID {
			return FrontDeskResult{}, domain.ErrForbidden
		}
		return FrontDeskResult{MainThreadID: main.ID, Lane: domain.TriageLaneDirectAnswer, Turn: &receipt, ReplyText: receipt.AssistantText}, nil
	}
	if g.Status != "active" || g.Blocker != "" || g.Due < s.now().UTC().Format(time.DateOnly) {
		return stop("阶段已暂停、过期或受阻，请先对齐。\n" + goalQuote(g.Blocker))
	}
	if g.Matter == "" {
		goals, err := s.Goals(ctx, scope, main.SpaceID, "", 0)
		if err != nil {
			return FrontDeskResult{}, err
		}
		var names []string
		for _, child := range goals {
			if child.Parent == g.Id && child.Status == "active" && child.Matter != "" {
				names = append(names, child.Name)
			}
		}
		if len(names) > 0 {
			return stop("请确认要推进哪个子目标。\n" + goalQuote(strings.Join(names, "、")))
		}
		return stop("会话链接不授予执行权限。请在目标详情关联一件事项，并在原事项中确认一个步骤及其读写范围。\n" + goalQuote(g.Name+" · "+g.Next))
	}
	d := goalDispatch{anchor: a, goal: g, question: prompt}
	issue, err := d.inspect(ctx, s.store, scope, main.SpaceID, s.now())
	if err != nil {
		return FrontDeskResult{}, err
	}
	if issue != "" {
		return stop(issue)
	}
	if in.ExplicitNodeID != "" {
		return stop("本步使用原计划的调度约束，请先确认节点选择，未执行。")
	}
	if (in.ReadOnly || in.RepoAccessMode == domain.RepoAccessReadOnly || d.matter.ReadOnlyLocked) && !d.step.ReadOnly {
		return stop("当前为只读，不能执行此写入步骤。\n" + goalQuote(d.step.Name))
	}
	if d.grant.ID == "" {
		if err := s.requestGoalGrant(ctx, scope, &d); err != nil {
			if errors.Is(err, domain.ErrConflict) {
				return stop("计划或审批已变化，请先核对原事项，未重复申请。")
			}
			return FrontDeskResult{}, err
		}
		return FrontDeskResult{MainThreadID: main.ID, Lane: domain.TriageLaneDirectAnswer, Turn: &d.receipt, ReplyText: d.receipt.AssistantText}, nil
	}
	run, err := s.dispatchExistingStep(ctx, scope, d.matter, d.step, &d)
	if errors.Is(err, domain.ErrConflict) || errors.Is(err, domain.ErrAwaitingApproval) {
		return stop("计划、授权或执行状态已变化，未重复派发。请回查原事项。")
	}
	if err != nil {
		return FrontDeskResult{}, err
	}
	return FrontDeskResult{MainThreadID: main.ID, Lane: domain.TriageLaneDirectAnswer, Turn: &d.receipt, Run: &run, ReplyText: d.receipt.AssistantText}, nil
}

func clearContinuation(o ClassifierOutput) bool {
	if o.TargetChoice != goalChoice || strings.HasPrefix(o.Backend, "heuristic") || o.IsMultiIntent >= triageAmbiguousFloor || o.IsStatusInquiry >= triageAmbiguousFloor || o.IsOneShotLookup >= triageAmbiguousFloor {
		return false
	}
	score := o.TargetConfidence
	if p, ok := o.CandidateProbs[goalChoice]; ok {
		score = min(score, p)
	}
	for id, p := range o.CandidateProbs {
		if id != goalChoice && score-p < triageConfidenceMargin {
			return false
		}
	}
	return score >= triageHighConfidenceThreshold && score <= 1
}

// inspect checks persisted ownership and execution state. The classifier never supplies IDs or grants.
func (d *goalDispatch) inspect(ctx context.Context, r domain.Repos, scope domain.AuthScope, space string, now time.Time) (string, error) {
	m, err := r.Matters().GetMatter(ctx, scope, d.goal.Matter)
	if err != nil {
		return "", err
	}
	if isTopicPlan(m) && (d.goal.PlanSource == "" || m.OriginThreadID != d.goal.PlanSource || m.SourceRef != topicPlanPrefix+d.goal.PlanSource) {
		return "", domain.ErrForbidden
	}
	if m.SpaceID != space || m.OwnerUserID != scope.UserID || m.TenantID != scope.TenantID {
		return "", domain.ErrForbidden
	}
	th, err := r.Threads().GetThread(ctx, scope, m.ThreadID)
	if err != nil {
		return "", err
	}
	if th.SpaceID != space || th.OwnerUserID != scope.UserID || th.OriginMaskID != "" || th.State != domain.ThreadStateOpen || (th.SourceChannel != "web" && th.SourceChannel != "frontdesk") {
		return "原事项工作会话不可接续，请先核对来源。", nil
	}
	d.matter = m
	gates, err := r.Gates().ListGatesByMatter(ctx, scope, m.ID)
	if err != nil {
		return "", err
	}
	threadGates, err := r.Gates().ListGatesByThread(ctx, scope, m.ThreadID)
	if err != nil {
		return "", err
	}
	for _, gate := range append(slices.Clone(gates), threadGates...) {
		if gate.State == domain.GateStateOpen || gate.State == domain.GateStateResolving {
			return "等待审批，未派发。\n" + goalQuote(gate.Title+" · "+gate.ID), nil
		}
	}
	if m.State != domain.MatterStateActive || m.Mode != domain.MatterModeAuto {
		return "请确认原事项处于可执行状态。\n" + goalQuote(m.Title+" · "+string(m.State)), nil
	}
	steps, err := r.Runs().ListStepsByMatter(ctx, scope, m.ID)
	if err != nil {
		return "", err
	}
	issue := d.selectStep(steps)
	if issue != "" {
		return issue, nil
	}
	runs, err := r.Runs().ListRunsByMatter(ctx, scope, m.ID)
	if err != nil {
		return "", err
	}
	others, err := r.Runs().ListRunsByThread(ctx, scope, m.ThreadID)
	if err != nil {
		return "", err
	}
	for _, run := range append(runs, others...) {
		if domain.IsActiveRunState(run.State) || run.StepID == d.step.ID {
			return "已有执行记录，请先核对结果，不重复派发。\n" + goalQuote(run.ID+" · "+string(run.State)), nil
		}
	}
	if d.after != "" {
		if !successorReady(d.goal, d.after, d.step, steps, runs) {
			return "前序结果、目标或依赖不匹配，请复核计划。", nil
		}
	}
	key, err := d.key()
	if err != nil {
		return "", err
	}
	for _, gate := range gates {
		if gate.IdempotencyKey != key {
			continue
		}
		option := "execute_once"
		if d.automatic {
			option = goalExecuteNow
			if d.after != "" {
				option = goalExecuteAfter
			}
		} else if isImmediateGoalGate(gate) {
			return "本次申请已有裁决，请回查原总台回执。若已停止，请重新对齐目标与计划。", nil
		}
		if gate.MatterID != m.ID || gate.TenantID != scope.TenantID || gate.OwnerUserID != scope.UserID || gate.ActorUserID != scope.UserID || gate.SpaceID != space || gate.Kind != domain.GateKindHumanQuestion || gate.ThreadID != m.ThreadID || gate.StepID != d.step.ID || gate.State != domain.GateStateResolved || gate.ChosenOption != option || gate.ResolvedAt == nil || gate.ResolvedAt.After(now) || gate.ExpiresAt == nil || !gate.ExpiresAt.After(now) {
			return "一次授权无效、已拒绝或过期，请重新对齐计划。\n" + goalQuote(d.step.Name), nil
		}
		d.grant = gate
		break
	}
	return "", nil
}

func (d *goalDispatch) selectStep(steps []domain.Step) string {
	done := map[string]bool{}
	var names []string
	for _, step := range steps {
		if step.State == domain.StepStateSucceeded || step.State == domain.StepStateSkipped {
			done[step.ID] = true
			continue
		}
		names = append(names, step.Name+" · "+string(step.State))
		d.step = step
	}
	if len(names) == 0 {
		return "没有可执行计划，请在原事项中确认一个步骤、操作对象和读写范围。事项 " + goalQuote(d.matter.ID) + "\n" + goalQuote(d.goal.Next)
	}
	if len(names) == 2 && len(steps) == 2 {
		for i, first := range steps {
			second := steps[1-i]
			if len(first.DependsOn) == 0 && linearSuccessor(first, second) {
				d.step = first
				d.follow = second.ID
				names = names[:1]
				break
			}
		}
	}
	if len(names) > 1 {
		return "存在多项未完步骤，请先确认本次执行边界。\n" + goalQuote(strings.Join(names, "\n"))
	}
	if (d.step.State != domain.StepStateReady && d.step.State != domain.StepStatePending) || strings.TrimSpace(d.step.Prompt) == "" {
		return "步骤尚未就绪，请先核对计划。\n" + goalQuote(names[0])
	}
	for _, dep := range d.step.DependsOn {
		if !done[dep] {
			return "前置步骤未完成，未派发。"
		}
	}
	return ""
}

func (d *goalDispatch) key() (string, error) {
	binding := []any{d.goal.Id, d.goal.Version, d.matter.ID, d.matter.ProjectID, d.matter.ReadOnlyLocked, d.matter.ContextPack, d.matter.AllowedToolsRestricted, d.matter.AllowedTools, d.matter.VisibilityCeiling, d.step}
	if d.after != "" {
		binding = append(binding, goalExecuteAfter, d.after)
	}
	if d.follow != "" {
		binding = append(binding, d.follow)
	}
	data, err := json.Marshal(binding, json.Deterministic(true))
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%s%x", goalGatePrefix, sha256.Sum256(data)), nil
}

func goalStepChanged(ctx context.Context, tx domain.Repos, scope domain.AuthScope, space, thread, summary string, now time.Time) error {
	event := domain.Event{ID: domain.NewID(), Source: "web", Visibility: domain.VisibilityPrivate, Kind: OutboxGoalChanged, SpaceID: space, ThreadID: thread, ActorUserID: scope.UserID, TraceID: obs.GetCorrelation(ctx).TraceID, Summary: summary, OccurredAt: now}
	if err := tx.Events().AppendEvent(ctx, scope, event); err != nil {
		return err
	}
	return tx.Outbox().EnqueueOutbox(ctx, scope, domain.OutboxTask{ID: domain.NewID(), Topic: OutboxGoalChanged, PayloadJSON: []byte("{}"), IdempotencyKey: "goal:" + event.ID, TraceID: event.TraceID, RunAt: now, MaxAttempts: 5})
}

func (s *Service) requestGoalGrant(ctx context.Context, scope domain.AuthScope, d *goalDispatch) error {
	now := s.now()
	expires := now.Add(goalGrantTTL)
	key, err := d.key()
	if err != nil {
		return err
	}
	receiptID := domain.NewID()
	g := domain.Gate{EvidenceRefs: []string{"turn:" + receiptID}, ID: domain.NewID(), TenantID: scope.TenantID, OwnerUserID: scope.UserID, SpaceID: d.matter.SpaceID, MatterID: d.matter.ID, ThreadID: d.matter.ThreadID, StepID: d.step.ID, Kind: domain.GateKindHumanQuestion, State: domain.GateStateOpen, Title: "一次执行 · " + d.step.Name, Summary: fmt.Sprintf("批准后立即执行这一步，仅一次。目标 %s 第 %d 版，步骤 %s。只读 %t。24 小时有效，计划变化即停止，不自动验收或进入下阶段。\n%s", d.goal.Name, d.goal.Version, d.step.ID, d.step.ReadOnly, goalQuote(d.step.Prompt)), Options: []domain.GateOption{{ID: goalExecuteNow, Label: "批准后立即执行这一步"}, {ID: "decline", Label: "不授权"}}, IdempotencyKey: key, ExpiresAt: &expires, CreatedAt: now, UpdatedAt: now}
	err = s.store.WithTx(ctx, func(ctx context.Context, tx domain.Repos) error {
		if err := d.check(ctx, tx, scope, now); err != nil {
			return err
		}
		meta, err := json.Marshal(domain.TurnTriageMeta{Lane: domain.TriageLaneDirectAnswer, GoalRefs: d.anchor.refs, GoalPendingGate: g.ID})
		if err != nil {
			return err
		}
		note := "等待审批，批准后立即执行这一步，仅一次。\n" + goalQuote(d.step.Name+" · 事项 "+g.MatterID+" · 审批 "+g.ID)
		d.receipt, err = tx.Threads().CreateTurn(ctx, scope, domain.Turn{ID: receiptID, ThreadID: d.anchor.turn.ThreadID, SourceChannel: "web", Origin: "web", UserText: d.question, AssistantText: note, TriageMetaJSON: string(meta), Status: domain.TurnStatusSucceeded, CreatedAt: now, CompletedAt: &now})
		if err != nil {
			return err
		}
		if err := queueGoalResume(ctx, tx, scope, g, expires, "expiry"); err != nil {
			return err
		}
		if err := tx.Gates().CreateGate(ctx, scope, g); err != nil {
			return err
		}
		if err := tx.Events().AppendEvent(ctx, scope, domain.Event{ID: domain.NewID(), SpaceID: g.SpaceID, ThreadID: g.ThreadID, MatterID: g.MatterID, StepID: g.StepID, GateID: g.ID, Visibility: domain.VisibilityPrivate, Source: "goal", Kind: "gate.goal_step.opened", Summary: g.Title, OccurredAt: now, TraceID: obs.GetCorrelation(ctx).TraceID}); err != nil {
			return err
		}
		return goalStepChanged(ctx, tx, scope, g.SpaceID, g.ThreadID, "等待本步授权", now)
	})
	if err == nil && s.onGateOpened != nil {
		s.onGateOpened(g)
	}
	return err
}

func (d *goalDispatch) check(ctx context.Context, tx domain.Repos, scope domain.AuthScope, now time.Time) error {
	main, err := tx.Threads().GetMainThread(ctx, scope, d.matter.SpaceID)
	if err != nil {
		return err
	}
	if d.automatic {
		_, pending, err := pendingGoalTurn(ctx, tx, scope, d.grant)
		if err != nil {
			return err
		}
		if !pending {
			return domain.ErrConflict
		}
	} else {
		recent, err := tx.Threads().ListRecentCompletedTurns(ctx, scope, main.ID, 1)
		if err != nil {
			return err
		}
		if len(recent) != 1 || recent[0].ID != d.anchor.turn.ID || !goalWebTurn(scope, main, recent[0]) {
			return domain.ErrConflict
		}
	}
	rows, err := tx.Goals().GoalList(ctx, scope, main.SpaceID, d.goal.Id, 0)
	if err != nil {
		return err
	}
	if len(rows) == 0 || rows[0].Version != d.goal.Version || rows[0].Status != "active" || rows[0].Blocker != "" || rows[0].Due < now.UTC().Format(time.DateOnly) {
		return domain.ErrConflict
	}
	fresh := goalDispatch{goal: rows[0], automatic: d.automatic, after: d.after}
	issue, err := fresh.inspect(ctx, tx, scope, main.SpaceID, now)
	if err != nil {
		return err
	}
	if issue != "" || fresh.grant.ID != d.grant.ID || fresh.follow != d.follow {
		return domain.ErrConflict
	}
	key, err := fresh.key()
	if err != nil {
		return err
	}
	expected, err := d.key()
	if err != nil {
		return err
	}
	if key != expected {
		return domain.ErrConflict
	}
	return nil
}

func (d *goalDispatch) admit(ctx context.Context, tx domain.Repos, scope domain.AuthScope, run domain.Run, now time.Time) error {
	if d.grant.ID == "" || run.StepID != d.step.ID || run.MatterID != d.matter.ID {
		return domain.ErrForbidden
	}
	if err := d.check(ctx, tx, scope, now); err != nil {
		return err
	}
	raw, err := json.Marshal(domain.TurnTriageMeta{Lane: domain.TriageLaneDirectAnswer, GoalRefs: d.anchor.refs})
	if err != nil {
		return err
	}
	note := "已派发原步骤，等待执行结果。\n" + goalQuote(d.step.Name+" · "+run.ID)
	if d.automatic {
		d.receipt = d.anchor.turn
		err = settleGoalTurn(ctx, tx, scope, d.receipt.ID, string(raw), note, now)
	} else {
		d.receipt, err = tx.Threads().CreateTurn(ctx, scope, domain.Turn{ThreadID: d.anchor.turn.ThreadID, SourceChannel: "web", Origin: "web", UserText: d.question, AssistantText: note, TriageMetaJSON: string(raw), Status: domain.TurnStatusSucceeded, CreatedAt: now, CompletedAt: &now})
	}
	if err != nil {
		return err
	}
	g, err := domain.TransitionGoal(d.goal, domain.GoalChange{Action: "dispatch", FollowStep: d.follow, Version: d.goal.Version, RunID: run.ID, ReceiptID: d.receipt.ID, Note: note, Reason: "一次授权 " + d.grant.ID}, now)
	if err != nil {
		return err
	}
	if err := tx.Goals().AppendGoals(ctx, scope, d.matter.SpaceID, "dispatch:"+run.ID, d.grant.ID, []domain.GoalRevision{g}); err != nil {
		return err
	}
	return goalStepChanged(ctx, tx, scope, d.matter.SpaceID, d.receipt.ThreadID, "已派发目标步骤", now)
}

// finishGoalStep consumes a terminal event once. No model verdict can satisfy a goal.
func (s *Service) finishGoalStep(ctx context.Context, scope domain.AuthScope, run domain.Run) (bool, error) {
	m, err := s.store.Matters().GetMatter(ctx, scope, run.MatterID)
	if err != nil {
		return false, err
	}
	sent, err := s.store.Goals().GoalDispatch(ctx, scope, m.SpaceID, run.ID)
	if err != nil || sent.Id == "" {
		return false, err
	}
	if sent.Matter != run.MatterID || m.OwnerUserID != scope.UserID {
		return true, domain.ErrForbidden
	}
	now := s.now()
	return true, s.store.WithTx(ctx, func(ctx context.Context, tx domain.Repos) error {
		key := "result:" + run.ID
		digest, err := tx.Goals().GoalDigest(ctx, scope, m.SpaceID, key)
		if err != nil || digest != "" {
			return err
		}
		step, err := tx.Runs().GetStep(ctx, scope, run.StepID)
		if err != nil {
			return err
		}
		if step.State == domain.StepStateRunning && (run.State == domain.RunStateFailedQuota || run.State == domain.RunStateFailedTransient) {
			if err := tx.Runs().TransitionStepState(ctx, scope, step.ID, domain.StepStateRunning, domain.StepStateFailed, now); err != nil {
				return err
			}
			step.State = domain.StepStateFailed
		}
		if step.MatterID != m.ID {
			return domain.ErrForbidden
		}
		receipts, err := tx.Threads().GetMainThread(ctx, scope, m.SpaceID)
		if err != nil {
			return err
		}
		turn, err := tx.Threads().GetTurn(ctx, scope, sent.ReceiptID)
		if err != nil {
			return err
		}
		if !goalWebTurn(scope, receipts, turn) {
			return domain.ErrForbidden
		}
		var meta domain.TurnTriageMeta
		if err := json.Unmarshal([]byte(turn.TriageMetaJSON), &meta); err != nil {
			return err
		}
		if meta.GoalResultRunID == run.ID {
			return nil
		}
		if !slices.Equal(meta.GoalRefs, []string{sent.Id}) {
			return domain.ErrConflict
		}
		artifacts, err := tx.Artifacts().ListArtifactsByMatter(ctx, scope, m.ID, 100)
		if err != nil {
			return err
		}
		var details strings.Builder
		fmt.Fprintf(&details, "%s · %s\n事项 %s · 步骤 %s · 运行 %s", step.Name, run.State, m.ID, step.ID, run.ID)
		if run.State == domain.RunStateSucceeded && run.Summary != "" {
			details.WriteString("\n执行摘要（待核验） " + run.Summary)
		}
		next := "核对失败原因并确认后续处理，不自动重试"
		gap := "本步未成功"
		if run.State == domain.RunStateSucceeded && step.State == domain.StepStateSucceeded {
			currentMatter, err := tx.Matters().GetMatter(ctx, scope, m.ID)
			if err != nil {
				return err
			}
			steps, err := tx.Runs().ListStepsByMatter(ctx, scope, m.ID)
			if err != nil {
				return err
			}
			if currentMatter.State == domain.MatterStateActive && !slices.ContainsFunc(steps, func(st domain.Step) bool {
				return st.State != domain.StepStateSkipped && st.State != domain.StepStateSucceeded
			}) {
				if err := tx.Matters().TransitionMatterState(ctx, scope, m.ID, domain.MatterStateActive, domain.MatterStateVerifying, now); err != nil {
					return err
				}
			}
			next = "阶段边界，停止派发。对照完成标准核验本步结果：" + sent.Standard
			gap = "步骤成功，缺少已核验的达标证据"
		} else if run.ErrorCode != "" {
			details.WriteString("\n错误码 " + run.ErrorCode)
		}
		for _, a := range artifacts {
			if a.RunID == run.ID && a.SpaceID == m.SpaceID && a.SHA256 != "" && (a.ExpiresAt == nil || a.ExpiresAt.After(now)) {
				details.WriteString("\n产物 " + a.ID + " · SHA256 " + a.SHA256)
			}
		}
		rows, err := tx.Goals().GoalList(ctx, scope, m.SpaceID, sent.Id, 0)
		if err != nil {
			return err
		}
		if len(rows) == 0 {
			return domain.ErrNotFound
		}
		current := rows[0]
		resuming := false
		if sent.FollowStep != "" {
			decision, err := reviewCompletion(ctx, tx, scope, run, sent, current, now)
			if err != nil {
				return err
			}
			next, gap = decision.next, decision.block
			resuming = decision.queued
			details.WriteString("\n完成复核：" + decision.reason)
		}
		if current.Version != sent.Version {
			next = current.Next
			gap = "目标状态 " + current.Status + "，版本已变更。请核对新范围后再接续。" + current.Blocker
			details.WriteString("\n目标已更新，保留现有阶段与下一步。")
		}
		message := goalQuote(details.String() + "\n" + gap + "\n下一步：" + next)
		meta.GoalResultRunID = run.ID
		encoded, err := json.Marshal(meta)
		if err != nil {
			return err
		}
		if err := tx.Threads().UpdateTurnTriageMeta(ctx, scope, turn.ID, string(encoded), now); err != nil {
			return err
		}
		if err := tx.Threads().CompleteTurn(ctx, scope, turn.ID, domain.TurnStatusSucceeded, message, now); err != nil {
			return err
		}
		if current.Version == sent.Version {
			result, err := domain.TransitionGoal(current, domain.GoalChange{Action: "result", Version: current.Version, RunID: run.ID, Note: details.String(), Reason: "来自运行终态，不自动验收", Blocker: gap, Next: next}, now)
			if err != nil {
				return err
			}
			if err := tx.Goals().AppendGoals(ctx, scope, m.SpaceID, key, run.ID, []domain.GoalRevision{result}); err != nil {
				return err
			}
		}
		if resuming {
			return goalStepChanged(ctx, tx, scope, m.SpaceID, turn.ThreadID, "前步结果已记录，等待复核下一步授权", now)
		}
		return goalNotice(ctx, tx, scope, m.SpaceID, m.ID, turn.ID, "本步已停止，结果可回查", now)
	})
}
