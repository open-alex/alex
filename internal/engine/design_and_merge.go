package engine

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/obs"
)

// RequestDesignConfirm opens a Design Mode confirmation Gate so the user can approve
// publishing the agreed design (HTML / external publisher) or request another revision.
func (s *Service) RequestDesignConfirm(ctx context.Context, scope domain.AuthScope, matterID, draftTitle, draftSummary string) (domain.Gate, error) {
	matter, err := s.store.Matters().GetMatter(ctx, scope, matterID)
	if err != nil {
		return domain.Gate{}, err
	}
	now := s.now()
	g := domain.Gate{
		ID:             domain.NewID(),
		TenantID:       scope.TenantID,
		SpaceID:        matter.SpaceID,
		MatterID:       matter.ID,
		OwnerUserID:    scope.UserID,
		Kind:           domain.GateKindDesignConfirm,
		Priority:       domain.GatePriorityNormal,
		State:          domain.GateStateOpen,
		Title:          "Confirm Design: " + draftTitle,
		Summary:        draftSummary,
		IdempotencyKey: "design_confirm:" + matter.ID + ":" + domain.NewID(),
		Options: []domain.GateOption{
			{ID: "publish_html", Label: "Approve & Publish HTML", Style: "primary"},
			{ID: "spawn_coding", Label: "Approve & Start Coding"},
			{ID: "revise", Label: "Request Changes"},
		},
		CreatedAt: now,
		UpdatedAt: now,
	}
	err = s.store.WithTx(ctx, func(ctx context.Context, tx domain.Repos) error {
		if matter.State == domain.MatterStateIntake {
			if err := tx.Matters().TransitionMatterState(ctx, scope, matter.ID, domain.MatterStateIntake, domain.MatterStateActive, now); err != nil {
				return err
			}
			matter.State = domain.MatterStateActive
		}
		if matter.State == domain.MatterStateActive || matter.State == domain.MatterStateVerifying {
			if err := tx.Matters().TransitionMatterState(ctx, scope, matter.ID, matter.State, domain.MatterStateWaitingHuman, now); err != nil {
				return err
			}
			if err := enqueueMatterMilestoneTx(ctx, tx, scope, matter, matter.State, domain.MatterStateWaitingHuman, g.Title, now); err != nil {
				return err
			}
		}
		if err := tx.Gates().CreateGate(ctx, scope, g); err != nil {
			return err
		}
		return tx.Events().AppendEvent(ctx, scope, domain.Event{
			SpaceID:    matter.SpaceID,
			Visibility: domain.VisibilitySpace,
			Source:     "design_mode",
			Identity:   domain.IdentitySystem,
			Kind:       "gate.design_confirm.opened",
			MatterID:   matter.ID,
			GateID:     g.ID,
			TraceID:    obs.GetCorrelation(ctx).TraceID,
			Summary:    g.Title,
			OccurredAt: now,
		})
	})
	if err == nil && s.onGateOpened != nil {
		s.onGateOpened(g)
	}
	return g, err
}

// RequestSecretGrant opens a secret_grant Gate when an Agent requests access to a Vault secret
// via alex_secret_use so plaintext is never disclosed without explicit human approval.
func (s *Service) RequestSecretGrant(ctx context.Context, scope domain.AuthScope, matterID, spaceID, secretName, reason string) (domain.Gate, error) {
	if strings.TrimSpace(secretName) == "" {
		return domain.Gate{}, fmt.Errorf("secret name required: %w", domain.ErrInvalidInput)
	}
	if spaceID == "" {
		spaceID = domain.DefaultSpaceID
	}
	now := s.now()
	g := domain.Gate{
		ID:             domain.NewID(),
		TenantID:       scope.TenantID,
		SpaceID:        spaceID,
		MatterID:       matterID,
		OwnerUserID:    scope.UserID,
		Kind:           domain.GateKindSecretGrant,
		Priority:       domain.GatePriorityUrgent,
		State:          domain.GateStateOpen,
		Title:          fmt.Sprintf("Grant secret %s/%s", spaceID, secretName),
		Summary:        strings.TrimSpace(reason),
		IdempotencyKey: fmt.Sprintf("secret_grant:%s:%s:%s:%s", matterID, spaceID, secretName, domain.NewID()),
		EvidenceRefs:   []string{fmt.Sprintf("secret:%s:%s", spaceID, secretName)},
		Options: []domain.GateOption{
			{ID: "approve_once", Label: "Approve Once", Style: "primary"},
			{ID: "deny", Label: "Deny", Style: "danger"},
		},
		CreatedAt: now,
		UpdatedAt: now,
	}
	if g.Summary == "" {
		g.Summary = fmt.Sprintf("Agent requested one-time injection of Vault secret %q in space %q.", secretName, spaceID)
	}
	err := s.store.WithTx(ctx, func(ctx context.Context, tx domain.Repos) error {
		if err := tx.Gates().CreateGate(ctx, scope, g); err != nil {
			return err
		}
		return tx.Events().AppendEvent(ctx, scope, domain.Event{
			SpaceID:    spaceID,
			Visibility: domain.VisibilityPrivate,
			Source:     "vault_gate",
			Identity:   domain.IdentitySystem,
			Kind:       "gate.secret_grant.opened",
			MatterID:   matterID,
			GateID:     g.ID,
			TraceID:    obs.GetCorrelation(ctx).TraceID,
			Summary:    g.Title,
			OccurredAt: now,
		})
	})
	if err == nil && s.onGateOpened != nil {
		s.onGateOpened(g)
	}
	return g, err
}

// CapabilityPermissionInput captures a structured external-capability authorization request
// (e.g. missing lark-cli OAuth for Feishu doc creation, GitHub PR write token, email scope).
type CapabilityPermissionInput struct {
	SpaceID       string
	ThreadID      string
	MatterID      string
	RunID         string
	ReadOnly      bool
	Capability    string
	Title         string
	Reason        string
	FallbackLabel string
	SetupURL      string
	ResumePrompt  string
}

const maxPermissionRequestsPerRun = 2

// RequestCapabilityPermission opens an urgent permission_request Gate before an Agent degrades
// an explicit external-write request (such as creating a Feishu document) into raw chat text.
// Duplicate requests for the same (thread, capability) return the existing open Gate idempotently,
// per-run volume is capped, and read-only runs cannot propose writable authorization escalation.
func (s *Service) RequestCapabilityPermission(ctx context.Context, scope domain.AuthScope, in CapabilityPermissionInput) (domain.Gate, error) {
	capability := strings.TrimSpace(in.Capability)
	if capability == "" {
		return domain.Gate{}, fmt.Errorf("capability is required: %w", domain.ErrInvalidInput)
	}
	spaceID := strings.TrimSpace(in.SpaceID)
	if spaceID == "" {
		spaceID = domain.DefaultSpaceID
	}
	threadID := strings.TrimSpace(in.ThreadID)
	matterID := strings.TrimSpace(in.MatterID)
	runID := strings.TrimSpace(in.RunID)
	title := strings.TrimSpace(in.Title)
	if title == "" {
		title = fmt.Sprintf("需要授权「%s」权限后才能继续", capability)
	}
	summary := strings.TrimSpace(in.Reason)
	if summary == "" {
		summary = fmt.Sprintf("当前执行环境缺少「%s」外部写入或访问权限。请完成授权后继续，或明确选择替代方案。", capability)
	}
	fallbackLabel := strings.TrimSpace(in.FallbackLabel)
	if fallbackLabel == "" {
		fallbackLabel = "仅本次直接发正文替代"
	}

	now := s.now()
	var (
		result  domain.Gate
		created bool
	)
	err := s.store.WithTx(ctx, func(ctx context.Context, tx domain.Repos) error {
		sourceReadOnly := in.ReadOnly
		sourceHarness := ""
		sourceModel := ""
		if runID != "" {
			if srcRun, rErr := tx.Runs().GetRun(ctx, scope, runID); rErr == nil {
				sourceReadOnly = sourceReadOnly || srcRun.ReadOnly
				sourceHarness = strings.TrimSpace(srcRun.HarnessInstanceID)
				sourceModel = strings.TrimSpace(srcRun.Model)
				if threadID == "" {
					threadID = srcRun.ThreadID
				}
				if matterID == "" {
					matterID = srcRun.MatterID
				}
			}
		}

		// Deduplicate open permission_request Gates on the same (thread/matter, capability)
		// and cap per-run permission_request volume to prevent spam from injected prompts.
		var existing []domain.Gate
		if threadID != "" {
			if list, lErr := tx.Gates().ListGatesByThread(ctx, scope, threadID); lErr == nil {
				existing = list
			}
		} else if matterID != "" {
			if list, lErr := tx.Gates().ListGatesByMatter(ctx, scope, matterID); lErr == nil {
				existing = list
			}
		}
		runPermCount := 0
		capRef := "capability:" + capability
		for _, eg := range existing {
			if eg.Kind != domain.GateKindPermissionRequest {
				continue
			}
			if runID != "" && eg.RunID == runID {
				runPermCount++
			}
			if eg.State == domain.GateStateOpen && slices.Contains(eg.EvidenceRefs, capRef) {
				result = eg
				return nil
			}
		}
		if runID != "" && runPermCount >= maxPermissionRequestsPerRun {
			return fmt.Errorf("permission_request limit (%d per run) reached: %w", maxPermissionRequestsPerRun, domain.ErrForbidden)
		}

		refs := []string{capRef}
		if sourceReadOnly {
			refs = append(refs, "source_readonly:true")
		}
		if sourceHarness != "" {
			refs = append(refs, "source_harness:"+sourceHarness)
		}
		if sourceModel != "" {
			refs = append(refs, "source_model:"+sourceModel)
		}
		if setupURL := strings.TrimSpace(in.SetupURL); setupURL != "" {
			refs = append(refs, "setup_url:"+truncateRunes(setupURL, 400))
		}
		if resume := strings.TrimSpace(in.ResumePrompt); resume != "" {
			refs = append(refs, "resume_prompt:"+truncateRunes(resume, 800))
		}

		opts := make([]domain.GateOption, 0, 3)
		if !sourceReadOnly {
			opts = append(opts, domain.GateOption{ID: "authorize_and_continue", Label: "已完成授权，继续执行", Style: "primary"})
		}
		fallbackStyle := ""
		if sourceReadOnly {
			fallbackStyle = "primary"
		}
		opts = append(opts,
			domain.GateOption{ID: "fallback_text", Label: fallbackLabel, Style: fallbackStyle},
			domain.GateOption{ID: "cancel", Label: "取消本次任务", Style: "danger"},
		)

		g := domain.Gate{
			ID:             domain.NewID(),
			TenantID:       scope.TenantID,
			SpaceID:        spaceID,
			ThreadID:       threadID,
			MatterID:       matterID,
			RunID:          runID,
			OwnerUserID:    scope.UserID,
			Kind:           domain.GateKindPermissionRequest,
			Priority:       domain.GatePriorityUrgent,
			State:          domain.GateStateOpen,
			Title:          title,
			Summary:        summary,
			IdempotencyKey: fmt.Sprintf("perm_req:%s:%s:%s:%s", threadID, matterID, capability, domain.NewID()),
			EvidenceRefs:   refs,
			Options:        opts,
			CreatedAt:      now,
			UpdatedAt:      now,
		}
		if err := tx.Gates().CreateGate(ctx, scope, g); err != nil {
			return err
		}
		if err := tx.Events().AppendEvent(ctx, scope, domain.Event{
			SpaceID:    spaceID,
			Visibility: domain.VisibilityPrivate,
			Source:     "permission_gate",
			Identity:   domain.IdentitySystem,
			Kind:       "gate.permission_request.opened",
			ThreadID:   g.ThreadID,
			MatterID:   g.MatterID,
			RunID:      g.RunID,
			GateID:     g.ID,
			TraceID:    obs.GetCorrelation(ctx).TraceID,
			Summary:    g.Title,
			OccurredAt: now,
		}); err != nil {
			return err
		}
		result = g
		created = true
		return nil
	})
	if err == nil && created && s.onGateOpened != nil {
		s.onGateOpened(result)
	}
	return result, err
}

func (s *Service) executePermissionGateResolution(ctx context.Context, scope domain.AuthScope, g domain.Gate, chosenOption, note string) {
	if chosenOption == "cancel" {
		if g.MatterID != "" {
			if _, err := s.MoveMatter(ctx, scope, g.MatterID, domain.MatterStateCanceled, "主人拒绝权限申请并取消本次任务"); err != nil {
				obs.Logger(ctx).Warn("cancel matter after permission_request gate failed", "gate_id", g.ID, "matter_id", g.MatterID, "err", err)
			}
		}
		return
	}
	if g.ThreadID == "" {
		return
	}
	if chosenOption != "authorize_and_continue" && chosenOption != "fallback_text" {
		return
	}
	var (
		capability        string
		sourceReadOnly    bool
		sourceHarness     string
		sourceModel       string
		sourceShowProcess *bool
		sourceAudience    domain.Audience
	)
	for _, ref := range g.EvidenceRefs {
		switch {
		case strings.HasPrefix(ref, "capability:"):
			capability = strings.TrimPrefix(ref, "capability:")
		case ref == "source_readonly:true":
			sourceReadOnly = true
		case strings.HasPrefix(ref, "source_harness:"):
			sourceHarness = strings.TrimPrefix(ref, "source_harness:")
		case strings.HasPrefix(ref, "source_model:"):
			sourceModel = strings.TrimPrefix(ref, "source_model:")
		}
	}
	if g.RunID != "" {
		if srcRun, rErr := s.store.Runs().GetRun(ctx, scope, g.RunID); rErr == nil {
			sourceReadOnly = sourceReadOnly || srcRun.ReadOnly
			if sourceHarness == "" {
				sourceHarness = strings.TrimSpace(srcRun.HarnessInstanceID)
			}
			if sourceModel == "" {
				sourceModel = strings.TrimSpace(srcRun.Model)
			}
			if srcRun.TurnID != "" {
				if srcTurn, tErr := s.store.Threads().GetTurn(ctx, scope, srcRun.TurnID); tErr == nil {
					if srcTurn.SenderTrust == domain.SenderTrustExternal {
						obs.Logger(ctx).Warn("refused permission_request resume for untrusted external turn", "gate_id", g.ID, "turn_id", srcTurn.ID)
						return
					}
					if srcTurn.ShowProcess != nil {
						sourceShowProcess = cloneBoolPtr(srcTurn.ShowProcess)
					}
					sourceAudience = strictestAudience(sourceAudience, srcTurn.Audience)
				}
			}
		}
	}
	if g.MatterID != "" {
		if m, mErr := s.store.Matters().GetMatter(ctx, scope, g.MatterID); mErr == nil {
			sourceAudience = strictestAudience(sourceAudience, m.Audience)
			if m.OriginTurnID != "" {
				if ot, tErr := s.store.Threads().GetTurn(ctx, scope, m.OriginTurnID); tErr == nil {
					if ot.SenderTrust == domain.SenderTrustExternal {
						obs.Logger(ctx).Warn("refused permission_request resume for untrusted origin turn", "gate_id", g.ID, "turn_id", ot.ID)
						return
					}
					if sourceShowProcess == nil && ot.ShowProcess != nil {
						sourceShowProcess = cloneBoolPtr(ot.ShowProcess)
					}
					sourceAudience = strictestAudience(sourceAudience, ot.Audience)
				}
			}
		}
	}
	if sourceAudience == "" {
		sourceAudience = domain.AudienceOwnerPrivate
	}
	// Never escalate a ReadOnly source run into a writable authorization continuation.
	if sourceReadOnly && chosenOption == "authorize_and_continue" {
		chosenOption = "fallback_text"
	}

	// Build strictly deterministic system-authored resume text. Never inject agent-authored
	// resume_prompt into UserText (prevents indirect prompt injection from impersonating owner).
	var prompt strings.Builder
	if chosenOption == "authorize_and_continue" {
		fmt.Fprintf(&prompt, "[权限审批结果] 主人已完成「%s」权限授权并批准继续执行上一轮请求（请基于当前会话上下文继续，不要重复询问）。", fallbackTitleStr(capability, g.Title))
	} else {
		fmt.Fprintf(&prompt, "[权限审批结果] 主人决定本次不配置「%s」外部写入权限，请直接把完整结果整理后发回当前对话。", fallbackTitleStr(capability, g.Title))
	}
	if cleanNote := strings.TrimSpace(note); cleanNote != "" {
		fmt.Fprintf(&prompt, "\n主人补充说明：%s", cleanNote)
	}
	if _, err := s.SendThreadTurn(ctx, scope, g.ThreadID, SendThreadTurnInput{
		Prompt:            prompt.String(),
		SourceChannel:     "permission_gate",
		Origin:            "system",
		SenderTrust:       domain.SenderTrustSystem,
		Audience:          sourceAudience,
		ReadOnly:          sourceReadOnly,
		ShowProcess:       sourceShowProcess,
		HarnessInstanceID: sourceHarness,
		Model:             sourceModel,
	}); err != nil {
		obs.Logger(ctx).Warn("resume thread after permission_request gate failed", "gate_id", g.ID, "thread_id", g.ThreadID, "err", err)
		now := s.now()
		if _, noticeErr := s.store.Threads().CreateTurn(ctx, scope, domain.Turn{
			ThreadID:      g.ThreadID,
			SourceChannel: "permission_gate",
			SourceActor:   "permission_gate",
			Origin:        "system",
			AssistantText: fmt.Sprintf("权限审批结果已记录，但未能自动续跑当前会话（%v）。请重新打开会话后手动发送下一条消息。", err),
			Status:        domain.TurnStatusSucceeded,
			CreatedAt:     now,
			CompletedAt:   &now,
		}); noticeErr != nil {
			obs.Logger(ctx).Warn("append permission_request resume failure notice failed", "gate_id", g.ID, "thread_id", g.ThreadID, "err", noticeErr)
		}
	}
}

// OpenPermissionRequestGate pauses a running Run into RunStateAwaitingApproval and opens a
// high_risk_tool Gate so the owner explicitly decides whether to allow or reject the tool call.
func (s *Service) OpenPermissionRequestGate(
	ctx context.Context,
	scope domain.AuthScope,
	nodeID, runID, matterID, stepID, requestID, toolName, summary string,
	opts []domain.GateOption,
) (domain.Gate, error) {
	if runID == "" || requestID == "" {
		return domain.Gate{}, fmt.Errorf("run_id and request_id required: %w", domain.ErrInvalidInput)
	}
	run, err := s.store.Runs().GetRun(ctx, scope, runID)
	if err != nil {
		return domain.Gate{}, err
	}
	if run.NodeID != nodeID || (matterID != "" && matterID != run.MatterID) || (stepID != "" && stepID != run.StepID) {
		return domain.Gate{}, domain.ErrForbidden
	}
	matterID, stepID = run.MatterID, run.StepID
	spaceID := domain.DefaultSpaceID
	if matterID != "" {
		matter, err := s.store.Matters().GetMatter(ctx, scope, matterID)
		if err != nil {
			return domain.Gate{}, err
		}
		spaceID = matter.SpaceID
	} else if run.ThreadID != "" {
		thread, err := s.store.Threads().GetThread(ctx, scope, run.ThreadID)
		if err != nil {
			return domain.Gate{}, err
		}
		spaceID = thread.SpaceID
	}
	if len(opts) == 0 {
		opts = []domain.GateOption{
			{ID: "allow_once", Label: "Allow Once", Style: "primary"},
			{ID: "reject_once", Label: "Deny", Style: "danger"},
		}
	}
	now := s.now()
	g := domain.Gate{
		ID:             domain.NewID(),
		TenantID:       scope.TenantID,
		SpaceID:        spaceID,
		ThreadID:       run.ThreadID,
		MatterID:       matterID,
		StepID:         stepID,
		RunID:          runID,
		OwnerUserID:    scope.UserID,
		Kind:           domain.GateKindHighRiskTool,
		Priority:       domain.GatePriorityUrgent,
		State:          domain.GateStateOpen,
		Title:          "Approve tool: " + toolName,
		Summary:        summary,
		IdempotencyKey: fmt.Sprintf("perm:%s:%s", runID, requestID),
		EvidenceRefs: []string{
			"perm_req:" + requestID,
			"node_id:" + nodeID,
		},
		Options:   opts,
		CreatedAt: now,
		UpdatedAt: now,
	}
	err = s.store.WithTx(ctx, func(ctx context.Context, tx domain.Repos) error {
		if run.State == domain.RunStateRunning {
			if tErr := tx.Runs().TransitionRunState(ctx, scope, run.ID, domain.RunStateRunning, domain.RunStateAwaitingApproval, domain.RunPatch{
				Summary:   "Awaiting human permission approval: " + toolName,
				UpdatedAt: now,
			}); tErr != nil {
				return tErr
			}
		}
		if err := tx.Gates().CreateGate(ctx, scope, g); err != nil {
			return err
		}
		return tx.Events().AppendEvent(ctx, scope, domain.Event{
			SpaceID:    g.SpaceID,
			Visibility: domain.VisibilityPrivate,
			Source:     "permission_gate",
			Identity:   domain.IdentitySystem,
			Kind:       "run.awaiting_approval",
			MatterID:   matterID,
			StepID:     stepID,
			RunID:      runID,
			NodeID:     nodeID,
			GateID:     g.ID,
			TraceID:    obs.GetCorrelation(ctx).TraceID,
			Summary:    g.Title,
			OccurredAt: now,
		})
	})
	if err == nil && s.onGateOpened != nil {
		s.onGateOpened(g)
	}
	return g, err
}

// BuildConflictResolverPrompt constructs a semantic rebase-conflict resolution brief
// combining BOTH the current Matter's ContextPack.Intent and the upstream target branch's intent.
func BuildConflictResolverPrompt(current domain.Matter, upstreamIntent string, conflictFiles []string) string {
	var b strings.Builder
	b.WriteString("Resolve the git rebase conflicts in this worktree while preserving BOTH intents.\n\n")
	fmt.Fprintf(&b, "Current Matter (%s): %s\n", current.ID, current.Title)
	if current.ContextPack.Intent != "" {
		b.WriteString("Current Intent: " + current.ContextPack.Intent + "\n")
	}
	if upstreamIntent != "" {
		b.WriteString("Target Branch Recent Intent: " + upstreamIntent + "\n")
	}
	if len(current.ContextPack.Directives) > 0 {
		b.WriteString("Pinned Directives:\n")
		for _, d := range current.ContextPack.Directives {
			b.WriteString("- " + d.Text + "\n")
		}
	}
	b.WriteString("Conflicted Files:\n")
	for _, f := range conflictFiles {
		b.WriteString("- " + f + "\n")
	}
	b.WriteString("\nAfter resolving all conflicts, run the test suite and verify `git rebase --continue` succeeds cleanly.")
	return b.String()
}

// BudgetLimits defines opt-in USD caps. Zero disables each Hub limit independently.
// An explicit Matter budget still applies when the Hub default is disabled.
type BudgetLimits struct {
	MaxRunCostUSD    float64
	MaxMatterCostUSD float64
	MaxDailyCostUSD  float64
}

// CheckBudget verifies whether an incremental run cost breaches any hard budget guardrail.
func CheckBudget(matter domain.Matter, runCostUSD, dailySpentUSD float64, limits BudgetLimits) error {
	if limits.MaxRunCostUSD > 0 && runCostUSD > limits.MaxRunCostUSD {
		return &domain.BudgetExceededError{Tier: "run", CostUSD: runCostUSD, LimitUSD: limits.MaxRunCostUSD}
	}
	matterLimit := matter.MaxBudgetUSD
	if matterLimit <= 0 {
		matterLimit = limits.MaxMatterCostUSD
	}
	if matterLimit > 0 && matter.SpentUSD+runCostUSD > matterLimit {
		return &domain.BudgetExceededError{Tier: "matter", CostUSD: matter.SpentUSD + runCostUSD, LimitUSD: matterLimit}
	}
	if limits.MaxDailyCostUSD > 0 && dailySpentUSD+runCostUSD > limits.MaxDailyCostUSD {
		return &domain.BudgetExceededError{Tier: "daily", CostUSD: dailySpentUSD + runCostUSD, LimitUSD: limits.MaxDailyCostUSD}
	}
	return nil
}

// MergeInput specifies a Matter merge request through the persistent serialized per-(repo, branch) MergeQueue.
type MergeInput struct {
	TargetBranch      string
	UpstreamIntent    string
	Push              *bool
	FallbackHarnesses []string
}

// primaryMountRepoKey derives a stable merge-queue repository key and default base ref
// for a single Git repository mount (attached local path or managed bare-mirror key).
func primaryMountRepoKey(spaceSlug string, mounts []domain.MountedRepoSpec) (repoDir, baseRef string) {
	if len(mounts) != 1 || mounts[0].VCSType == string(domain.RepoVCSDirectory) {
		return "", ""
	}
	m := mounts[0]
	baseRef = strings.TrimSpace(m.BaseRef)
	if baseRef == "" {
		baseRef = strings.TrimSpace(m.DefaultBranch)
	}
	if m.MountMode == domain.RepoMountAttached && strings.TrimSpace(m.LocalPath) != "" {
		return strings.TrimSpace(m.LocalPath), baseRef
	}
	if strings.TrimSpace(spaceSlug) != "" && strings.TrimSpace(m.Slug) != "" {
		return "managed:" + strings.TrimSpace(spaceSlug) + "/" + strings.TrimSpace(m.Slug), baseRef
	}
	if strings.TrimSpace(m.RepositoryID) != "" {
		return "managed:" + strings.TrimSpace(m.RepositoryID), baseRef
	}
	return "", baseRef
}

// MergeOutcome reports whether a merge request was queued, opened a code_merge Gate, or spawned a conflict resolver Run.
type MergeOutcome struct {
	Status        string
	QueuePosition int
	HeadSHA       string
	ConflictFiles []string
	Gate          *domain.Gate
	ResolveRun    *domain.Run
}

// RequestMerge acquires the persistent serialized (repo, target_branch) FIFO lease, asks the Node
// to run deterministic AutoRebase, and either opens a head_sha-pinned code_merge Gate or spawns a
// semantic conflict-resolution Run carrying BOTH ContextPack intents.
func (s *Service) RequestMerge(ctx context.Context, scope domain.AuthScope, matterID string, in MergeInput) (MergeOutcome, error) {
	if strings.TrimSpace(in.TargetBranch) == "" {
		return MergeOutcome{}, fmt.Errorf("target_branch required: %w", domain.ErrInvalidInput)
	}
	if s.commander == nil {
		return MergeOutcome{}, fmt.Errorf("node commander not attached: %w", domain.ErrNodeNotOnline)
	}
	matter, err := s.store.Matters().GetMatter(ctx, scope, matterID)
	if err != nil {
		return MergeOutcome{}, fmt.Errorf("engine.merge.get_matter: %w", err)
	}
	sourceRun, err := s.findLatestWorktreeRun(ctx, scope, matterID)
	if err != nil {
		return MergeOutcome{}, err
	}

	repoKey := strings.TrimSpace(sourceRun.RepoDir)
	if repoKey == "" {
		repoKey = "worktree:" + sourceRun.WorktreePath
	}
	pushAfterMerge := strings.HasPrefix(repoKey, "managed:")
	if in.Push != nil {
		pushAfterMerge = *in.Push
	}

	now := s.now()
	acquired, pos, entry, err := s.store.MergeQueue().EnqueueOrAcquire(ctx, scope, domain.MergeQueueEntry{
		RepoDir:        repoKey,
		TargetBranch:   in.TargetBranch,
		MatterID:       matterID,
		NodeID:         sourceRun.NodeID,
		WorktreePath:   sourceRun.WorktreePath,
		UpstreamIntent: in.UpstreamIntent,
		CreatedAt:      now,
	})
	if err != nil {
		return MergeOutcome{}, fmt.Errorf("engine.merge.enqueue: %w", err)
	}
	if !acquired {
		if evErr := s.store.Events().AppendEvent(ctx, scope, domain.Event{
			SpaceID:    matter.SpaceID,
			Visibility: domain.VisibilityPrivate,
			Source:     "merge_queue",
			Identity:   domain.IdentitySystem,
			Kind:       "decision.merge.queued",
			MatterID:   matter.ID,
			TraceID:    obs.GetCorrelation(ctx).TraceID,
			Summary:    fmt.Sprintf("Merge queued at position %d for %s (%s)", pos, repoKey, in.TargetBranch),
			OccurredAt: now,
		}); evErr != nil {
			obs.Logger(ctx).Warn("append merge queued event failed", "err", evErr)
		}
		return MergeOutcome{Status: "queued", QueuePosition: pos}, nil
	}

	return s.runRebaseForMergeEntry(ctx, scope, matter, sourceRun, entry, in.FallbackHarnesses, pushAfterMerge)
}

func (s *Service) findLatestWorktreeRun(ctx context.Context, scope domain.AuthScope, matterID string) (domain.Run, error) {
	runs, err := s.store.Runs().ListRunsByMatter(ctx, scope, matterID)
	if err != nil {
		return domain.Run{}, fmt.Errorf("engine.merge.list_runs: %w", err)
	}
	for _, run := range slices.Backward(runs) {
		if run.WorktreePath != "" {
			return run, nil
		}
	}
	return domain.Run{}, fmt.Errorf("matter %s has no worktree run to merge: %w", matterID, domain.ErrInvalidInput)
}

func (s *Service) runRebaseForMergeEntry(
	ctx context.Context,
	scope domain.AuthScope,
	matter domain.Matter,
	sourceRun domain.Run,
	entry domain.MergeQueueEntry,
	fallbacks []string,
	pushAfterMerge bool,
) (MergeOutcome, error) {
	rebaseRes, err := s.commander.RebaseWorktree(ctx, entry.NodeID, entry.MatterID, entry.WorktreePath, entry.TargetBranch, false)
	if err != nil {
		s.releaseMergeLeaseAndPromoteNext(ctx, scope, entry.RepoDir, entry.TargetBranch, entry.MatterID, domain.MergeQueueStateCanceled)
		return MergeOutcome{}, fmt.Errorf("engine.merge.rebase: %w", err)
	}

	leaseRef := fmt.Sprintf("merge_lease:%s|%s", entry.RepoDir, entry.TargetBranch)
	if rebaseRes.Clean {
		if upErr := s.store.MergeQueue().UpdateHeadSHA(ctx, scope, entry.ID, rebaseRes.HeadSHA, s.now()); upErr != nil {
			obs.Logger(ctx).Warn("update merge queue head_sha failed", "entry_id", entry.ID, "err", upErr)
		}
		summary := "Clean rebase ready for merge"
		if pushAfterMerge {
			summary = "Clean rebase ready for merge & push to origin"
		}
		g, gErr := s.openCodeMergeGate(ctx, scope, matter, sourceRun, entry.TargetBranch, rebaseRes.HeadSHA, leaseRef, pushAfterMerge, summary)
		if gErr != nil {
			s.releaseMergeLeaseAndPromoteNext(ctx, scope, entry.RepoDir, entry.TargetBranch, entry.MatterID, domain.MergeQueueStateCanceled)
			return MergeOutcome{}, gErr
		}
		return MergeOutcome{Status: "gate_open", HeadSHA: rebaseRes.HeadSHA, Gate: &g}, nil
	}

	// Conflict path: enforce max_auto_fix_rounds before spawning semantic merge_resolve agent.
	steps, err := s.store.Runs().ListStepsByMatter(ctx, scope, matter.ID)
	if err != nil {
		s.releaseMergeLeaseAndPromoteNext(ctx, scope, entry.RepoDir, entry.TargetBranch, entry.MatterID, domain.MergeQueueStateCanceled)
		return MergeOutcome{}, err
	}
	resolveRounds := 0
	for _, st := range steps {
		if st.Name == "merge_resolve" {
			resolveRounds++
		}
	}
	const maxMergeResolveRounds = 2
	if resolveRounds >= maxMergeResolveRounds {
		s.metrics.LoopCapHits.WithLabelValues("merge_resolve").Inc()
		if _, abortErr := s.commander.RebaseWorktree(ctx, entry.NodeID, entry.MatterID, entry.WorktreePath, entry.TargetBranch, true); abortErr != nil {
			obs.Logger(ctx).Warn("abort conflicted rebase failed", "matter_id", matter.ID, "err", abortErr)
		}
		s.releaseMergeLeaseAndPromoteNext(ctx, scope, entry.RepoDir, entry.TargetBranch, entry.MatterID, domain.MergeQueueStateCanceled)
		g, gErr := s.openCodeMergeGate(ctx, scope, matter, sourceRun, entry.TargetBranch, "", "", false,
			fmt.Sprintf("Auto conflict resolution hit cap (%d rounds); manual merge required for files: %s",
				maxMergeResolveRounds, strings.Join(rebaseRes.ConflictFiles, ", ")))
		if gErr != nil {
			return MergeOutcome{}, gErr
		}
		return MergeOutcome{Status: "manual_gate", ConflictFiles: rebaseRes.ConflictFiles, Gate: &g}, nil
	}

	resolvePrompt := BuildConflictResolverPrompt(matter, entry.UpstreamIntent, rebaseRes.ConflictFiles)
	resolveRun, _, dispErr := s.DispatchRun(ctx, scope, matter.ID, DispatchRunInput{
		StepName:          "merge_resolve",
		HarnessInstanceID: sourceRun.HarnessInstanceID,
		Prompt:            resolvePrompt,
		Workdir:           entry.WorktreePath,
		RepoDir:           entry.RepoDir,
		BaseRef:           entry.TargetBranch,
		FallbackHarnesses: fallbacks,
		PreferredNodeID:   entry.NodeID,
	})
	if dispErr != nil {
		s.releaseMergeLeaseAndPromoteNext(ctx, scope, entry.RepoDir, entry.TargetBranch, entry.MatterID, domain.MergeQueueStateCanceled)
		return MergeOutcome{}, fmt.Errorf("engine.merge.dispatch_resolver: %w", dispErr)
	}
	return MergeOutcome{
		Status:        "resolving_conflicts",
		ConflictFiles: rebaseRes.ConflictFiles,
		ResolveRun:    &resolveRun,
	}, nil
}

// handleMergeResolveTerminal completes the merge conflict resolution loop when a `merge_resolve` Run finishes.
func (s *Service) handleMergeResolveTerminal(ctx context.Context, scope domain.AuthScope, run domain.Run, succeeded bool) {
	entry, found, err := s.store.MergeQueue().GetActiveByMatter(ctx, scope, run.MatterID)
	if err != nil || !found {
		return
	}
	matter, mErr := s.store.Matters().GetMatter(ctx, scope, run.MatterID)
	if mErr != nil {
		s.releaseMergeLeaseAndPromoteNext(ctx, scope, entry.RepoDir, entry.TargetBranch, entry.MatterID, domain.MergeQueueStateCanceled)
		return
	}
	if !succeeded {
		if s.commander != nil {
			if _, abortErr := s.commander.RebaseWorktree(ctx, entry.NodeID, entry.MatterID, entry.WorktreePath, entry.TargetBranch, true); abortErr != nil {
				obs.Logger(ctx).Warn("abort conflicted rebase after failed merge_resolve", "matter_id", matter.ID, "err", abortErr)
			}
		}
		s.releaseMergeLeaseAndPromoteNext(ctx, scope, entry.RepoDir, entry.TargetBranch, entry.MatterID, domain.MergeQueueStateCanceled)
		if _, gErr := s.openCodeMergeGate(ctx, scope, matter, run, entry.TargetBranch, "", "", false,
			"Automated merge conflict resolution failed; manual merge review required"); gErr != nil {
			obs.Logger(ctx).Warn("open manual code_merge gate after merge_resolve failure failed", "matter_id", matter.ID, "err", gErr)
		}
		return
	}
	if s.commander == nil {
		s.releaseMergeLeaseAndPromoteNext(ctx, scope, entry.RepoDir, entry.TargetBranch, entry.MatterID, domain.MergeQueueStateCanceled)
		return
	}
	pushAfterMerge := strings.HasPrefix(entry.RepoDir, "managed:")
	if _, rErr := s.runRebaseForMergeEntry(ctx, scope, matter, run, entry, nil, pushAfterMerge); rErr != nil {
		obs.Logger(ctx).Warn("continue merge after merge_resolve succeeded failed", "matter_id", matter.ID, "err", rErr)
	}
}

func (s *Service) openCodeMergeGate(
	ctx context.Context,
	scope domain.AuthScope,
	matter domain.Matter,
	sourceRun domain.Run,
	targetBranch, headSHA, leaseRef string,
	pushAfterMerge bool,
	summary string,
) (domain.Gate, error) {
	now := s.now()
	evidence := make([]string, 0, 5)
	if headSHA != "" {
		evidence = append(evidence, "head_sha:"+headSHA)
	}
	if leaseRef != "" {
		evidence = append(evidence, leaseRef)
	}
	if sourceRun.NodeID != "" {
		evidence = append(evidence, "node_id:"+sourceRun.NodeID)
	}
	if sourceRun.WorktreePath != "" {
		evidence = append(evidence, "worktree:"+sourceRun.WorktreePath)
	}
	if pushAfterMerge {
		evidence = append(evidence, "push:true")
	} else {
		evidence = append(evidence, "push:false")
	}
	approveLabel := "Approve & Merge"
	if pushAfterMerge {
		approveLabel = "Approve, Merge & Push"
	}
	g := domain.Gate{
		ID:             domain.NewID(),
		TenantID:       scope.TenantID,
		SpaceID:        matter.SpaceID,
		MatterID:       matter.ID,
		StepID:         sourceRun.StepID,
		RunID:          sourceRun.ID,
		OwnerUserID:    scope.UserID,
		Kind:           domain.GateKindCodeMerge,
		Priority:       domain.GatePriorityNormal,
		State:          domain.GateStateOpen,
		Title:          fmt.Sprintf("Merge %s into %s", matter.Title, targetBranch),
		Summary:        summary,
		EvidenceRefs:   evidence,
		IdempotencyKey: "code_merge:" + matter.ID + ":" + headSHA + ":" + domain.NewID(),
		Options: []domain.GateOption{
			{ID: "approve", Label: approveLabel, Style: "primary"},
			{ID: "reject", Label: "Reject", Style: "danger"},
		},
		CreatedAt: now,
		UpdatedAt: now,
	}
	err := s.store.WithTx(ctx, func(ctx context.Context, tx domain.Repos) error {
		if matter.State == domain.MatterStateActive || matter.State == domain.MatterStateVerifying {
			if err := tx.Matters().TransitionMatterState(ctx, scope, matter.ID, matter.State, domain.MatterStateWaitingHuman, now); err != nil {
				return err
			}
			if err := enqueueMatterMilestoneTx(ctx, tx, scope, matter, matter.State, domain.MatterStateWaitingHuman, g.Title+" ("+headSHA+")", now); err != nil {
				return err
			}
		}
		if err := tx.Gates().CreateGate(ctx, scope, g); err != nil {
			return err
		}
		return tx.Events().AppendEvent(ctx, scope, domain.Event{
			SpaceID:    matter.SpaceID,
			Visibility: domain.VisibilitySpace,
			Source:     "merge_queue",
			Identity:   domain.IdentitySystem,
			Kind:       "gate.code_merge.opened",
			MatterID:   matter.ID,
			StepID:     sourceRun.StepID,
			RunID:      sourceRun.ID,
			GateID:     g.ID,
			TraceID:    obs.GetCorrelation(ctx).TraceID,
			Summary:    g.Title + " (" + headSHA + ")",
			OccurredAt: now,
		})
	})
	if err == nil && s.onGateOpened != nil {
		s.onGateOpened(g)
	}
	return g, err
}

func parseMergeGateRefs(g domain.Gate) (repo, branch, headSHA, nodeID, worktreePath string, push bool) {
	pushExplicit := false
	for _, ref := range g.EvidenceRefs {
		switch {
		case strings.HasPrefix(ref, "merge_lease:"):
			if key, ok := strings.CutPrefix(ref, "merge_lease:"); ok {
				repo, branch, _ = strings.Cut(key, "|")
			}
		case strings.HasPrefix(ref, "head_sha:"):
			headSHA = strings.TrimPrefix(ref, "head_sha:")
		case strings.HasPrefix(ref, "node_id:"):
			nodeID = strings.TrimPrefix(ref, "node_id:")
		case strings.HasPrefix(ref, "worktree:"):
			worktreePath = strings.TrimPrefix(ref, "worktree:")
		case ref == "push:true":
			push = true
			pushExplicit = true
		case ref == "push:false":
			push = false
			pushExplicit = true
		}
	}
	if !pushExplicit {
		push = strings.HasPrefix(repo, "managed:")
	}
	return repo, branch, headSHA, nodeID, worktreePath, push
}

// executeCodeMergeGateResolution executes the real Node git merge on approval, marks the Matter done,
// and releases the persistent MergeQueue lease while waking the next FIFO queued Matter.
func (s *Service) executeCodeMergeGateResolution(ctx context.Context, scope domain.AuthScope, g domain.Gate, chosenOption string) error {
	repo, branch, headSHA, nodeID, worktreePath, push := parseMergeGateRefs(g)
	if entry, found, err := s.store.MergeQueue().GetActiveByMatter(ctx, scope, g.MatterID); err == nil && found {
		if repo == "" {
			repo = entry.RepoDir
		}
		if branch == "" {
			branch = entry.TargetBranch
		}
		if headSHA == "" {
			headSHA = entry.HeadSHA
		}
		if nodeID == "" {
			nodeID = entry.NodeID
		}
		if worktreePath == "" {
			worktreePath = entry.WorktreePath
		}
	}
	if chosenOption != "approve" {
		if repo != "" && branch != "" {
			s.releaseMergeLeaseAndPromoteNext(ctx, scope, repo, branch, g.MatterID, domain.MergeQueueStateCanceled)
		}
		return nil
	}

	if repo == "" || branch == "" || nodeID == "" || worktreePath == "" {
		return nil
	}
	if s.commander == nil {
		s.releaseMergeLeaseAndPromoteNext(ctx, scope, repo, branch, g.MatterID, domain.MergeQueueStateCanceled)
		return fmt.Errorf("engine.merge.approve: node commander unavailable: %w", domain.ErrNodeNotOnline)
	}

	mergeRes, err := s.commander.MergeWorktree(ctx, nodeID, g.MatterID, repo, worktreePath, branch, headSHA, push)
	if err != nil {
		now := s.now()
		if evErr := s.store.Events().AppendEvent(ctx, scope, domain.Event{
			SpaceID:    g.SpaceID,
			Visibility: domain.VisibilityPrivate,
			Source:     "merge_queue",
			Identity:   domain.IdentitySystem,
			Kind:       "merge.failed",
			MatterID:   g.MatterID,
			GateID:     g.ID,
			TraceID:    obs.GetCorrelation(ctx).TraceID,
			Summary:    fmt.Sprintf("Git merge into %s failed: %s", branch, err.Error()),
			OccurredAt: now,
		}); evErr != nil {
			obs.Logger(ctx).Warn("append merge.failed event failed", "err", evErr)
		}
		s.releaseMergeLeaseAndPromoteNext(ctx, scope, repo, branch, g.MatterID, domain.MergeQueueStateCanceled)
		return fmt.Errorf("engine.merge.execute(%s): %w", branch, err)
	}

	// Merge succeeded: record completion event, update ContextPack.Progress, and transition Matter -> done.
	now := s.now()
	shortSHA := mergeRes.MergedSHA
	if len(shortSHA) > 10 {
		shortSHA = shortSHA[:10]
	}
	doneSummary := fmt.Sprintf("Merged into %s (%s)", branch, shortSHA)
	if mergeRes.Pushed {
		doneSummary = fmt.Sprintf("Merged into %s (%s) and pushed to origin", branch, shortSHA)
	}
	if m, mErr := s.store.Matters().GetMatter(ctx, scope, g.MatterID); mErr == nil {
		if tErr := s.store.WithTx(ctx, func(ctx context.Context, tx domain.Repos) error {
			if m.State != domain.MatterStateDone {
				if err := tx.Matters().TransitionMatterState(ctx, scope, m.ID, m.State, domain.MatterStateDone, now); err != nil {
					return err
				}
				if err := enqueueMatterMilestoneTx(ctx, tx, scope, m, m.State, domain.MatterStateDone, doneSummary, now); err != nil {
					return err
				}
			}
			pack := m.ContextPack
			pack.Version++
			if !slices.Contains(pack.Progress.Completed, doneSummary) {
				pack.Progress.Completed = append(pack.Progress.Completed, doneSummary)
			}
			if err := tx.Matters().UpdateContextPack(ctx, scope, m.ID, pack, now); err != nil {
				return err
			}
			return tx.Events().AppendEvent(ctx, scope, domain.Event{
				SpaceID:    m.SpaceID,
				Visibility: domain.VisibilitySpace,
				Source:     "merge_queue",
				Identity:   domain.IdentitySystem,
				Kind:       "merge.completed",
				MatterID:   m.ID,
				GateID:     g.ID,
				TraceID:    obs.GetCorrelation(ctx).TraceID,
				Summary:    doneSummary,
				OccurredAt: now,
			})
		}); tErr != nil {
			obs.Logger(ctx).Warn("finalize matter after git merge failed", "matter_id", m.ID, "err", tErr)
		} else if m.State != domain.MatterStateDone && m.ThreadID != "" {
			s.scheduleAutoSediment(scope, m.ThreadID, true)
		}
	}

	s.releaseMergeLeaseAndPromoteNext(ctx, scope, repo, branch, g.MatterID, domain.MergeQueueStateDone)
	return nil
}

func (s *Service) releaseMergeLeaseAndPromoteNext(
	ctx context.Context,
	scope domain.AuthScope,
	repoDir, targetBranch, matterID string,
	finalState domain.MergeQueueState,
) {
	promoted, err := s.store.MergeQueue().ReleaseAndPromote(ctx, scope, repoDir, targetBranch, matterID, finalState, s.now())
	if err != nil {
		obs.Logger(ctx).Warn("release persistent merge queue lease failed", "matter_id", matterID, "err", err)
		return
	}
	s.advancePromotedEntry(ctx, scope, promoted)
}

// advancePromotedEntry performs remote work only after the lease transaction commits.
func (s *Service) advancePromotedEntry(ctx context.Context, scope domain.AuthScope, promoted *domain.MergeQueueEntry) {
	if promoted == nil || s.commander == nil {
		return
	}
	nextMatter, mErr := s.store.Matters().GetMatter(ctx, scope, promoted.MatterID)
	if mErr != nil {
		return
	}
	sourceRun, rErr := s.findLatestWorktreeRun(ctx, scope, promoted.MatterID)
	if rErr != nil {
		return
	}
	pushAfterMerge := strings.HasPrefix(promoted.RepoDir, "managed:")
	if _, err := s.runRebaseForMergeEntry(ctx, scope, nextMatter, sourceRun, *promoted, nil, pushAfterMerge); err != nil {
		obs.Logger(ctx).Warn("auto-advance promoted merge waiter failed", "matter_id", promoted.MatterID, "err", err)
	}
}
