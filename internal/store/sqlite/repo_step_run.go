package sqlite

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"gorm.io/gorm"

	"github.com/open-alex/alex/internal/domain"
)

func (b *repoBundle) CreateStep(ctx context.Context, scope domain.AuthScope, step domain.Step) error {
	scope, err := requireScope(scope)
	if err != nil {
		return err
	}
	// Verify parent matter belongs to the caller's tenant (prevents cross-tenant FK attachment).
	var matterCount int64
	if err := b.w.WithContext(ctx).Model(&matterRow{}).
		Where("tenant_id = ? AND id = ?", scope.TenantID, step.MatterID).
		Count(&matterCount).Error; err != nil {
		return b.store.classifyErr(err)
	}
	if matterCount == 0 {
		return fmt.Errorf("matter(%s) not found in tenant: %w", step.MatterID, domain.ErrNotFound)
	}
	if step.ID == "" {
		step.ID = domain.NewID()
	}
	if step.State == "" {
		step.State = domain.StepStatePending
	}
	selJSON, err := marshalJSONString(step.NodeSelector)
	if err != nil {
		return err
	}
	depJSON, err := marshalJSONString(step.DependsOn)
	if err != nil {
		return err
	}
	fbJSON, err := marshalJSONString(step.FallbackHarnesses)
	if err != nil {
		return err
	}
	repoIDs := step.RepoIDs
	if repoIDs == nil {
		repoIDs = []string{}
	}
	repoIDsJSON, err := marshalJSONString(repoIDs)
	if err != nil {
		return err
	}
	preferTags := step.PreferTags
	if preferTags == nil {
		preferTags = []string{}
	}
	preferTagsJSON, err := marshalJSONString(preferTags)
	if err != nil {
		return err
	}
	now := time.Now().UTC().UnixNano()
	return b.store.classifyErr(b.w.WithContext(ctx).Create(&stepRow{
		ID:                    step.ID,
		TenantID:              scope.TenantID,
		MatterID:              step.MatterID,
		Name:                  step.Name,
		State:                 string(step.State),
		CapabilityProfile:     step.CapabilityProfile,
		CapabilityID:          strings.TrimSpace(step.CapabilityID),
		PreferTagsJSON:        preferTagsJSON,
		PreferredNodeID:       strings.TrimSpace(step.PreferredNodeID),
		Model:                 step.Model,
		ReasoningEffort:       step.ReasoningEffort,
		Prompt:                step.Prompt,
		Workdir:               step.Workdir,
		RepoDir:               step.RepoDir,
		RepoIDsJSON:           repoIDsJSON,
		RepoAccessMode:        string(step.RepoAccessMode),
		BaseRef:               step.BaseRef,
		ReadOnly:              step.ReadOnly,
		FallbackHarnessesJSON: fbJSON,
		NodeSelectorJSON:      selJSON,
		DependsOnJSON:         depJSON,
		MaxHandoffs:           step.MaxHandoffs,
		HandoffCount:          step.HandoffCount,
		MaxAutoFixRounds:      step.MaxAutoFixRounds,
		AutoFixCount:          step.AutoFixCount,
		CreatedAt:             now,
		UpdatedAt:             now,
	}).Error)
}

func (b *repoBundle) GetStep(ctx context.Context, scope domain.AuthScope, id string) (domain.Step, error) {
	scope, err := requireScope(scope)
	if err != nil {
		return domain.Step{}, err
	}
	var row stepRow
	if err := b.r.WithContext(ctx).Where("tenant_id = ? AND id = ?", scope.TenantID, id).First(&row).Error; err != nil {
		return domain.Step{}, b.store.classifyErr(err)
	}
	return mapStep(row)
}

func (b *repoBundle) ListStepsByMatter(ctx context.Context, scope domain.AuthScope, matterID string) ([]domain.Step, error) {
	scope, err := requireScope(scope)
	if err != nil {
		return nil, err
	}
	var rows []stepRow
	if err := b.r.WithContext(ctx).Where("tenant_id = ? AND matter_id = ?", scope.TenantID, matterID).
		Order("created_at ASC, id ASC").Find(&rows).Error; err != nil {
		return nil, b.store.classifyErr(err)
	}
	out := make([]domain.Step, 0, len(rows))
	for _, row := range rows {
		st, err := mapStep(row)
		if err != nil {
			return nil, err
		}
		out = append(out, st)
	}
	return out, nil
}

func (b *repoBundle) TransitionStepState(ctx context.Context, scope domain.AuthScope, id string, from, to domain.StepState, updatedAt time.Time) error {
	scope, err := requireScope(scope)
	if err != nil {
		return err
	}
	if err := domain.TransitionStep(from, to); err != nil {
		b.metrics.FSMConflicts.WithLabelValues("step").Inc()
		b.metrics.FSMTransitions.WithLabelValues("step", string(from), string(to), "invalid").Inc()
		return err
	}
	res := b.w.WithContext(ctx).Model(&stepRow{}).
		Where("tenant_id = ? AND id = ? AND state = ?", scope.TenantID, id, string(from)).
		Updates(map[string]any{
			"state":      string(to),
			"updated_at": updatedAt.UTC().UnixNano(),
		})
	if res.Error != nil {
		return b.store.classifyErr(res.Error)
	}
	if res.RowsAffected == 0 {
		b.metrics.FSMConflicts.WithLabelValues("step").Inc()
		return fmt.Errorf("step(%s) state mismatch for %s->%s: %w", id, from, to, domain.ErrConflict)
	}
	b.metrics.FSMTransitions.WithLabelValues("step", string(from), string(to), "ok").Inc()
	return nil
}

func (b *repoBundle) IncrementStepHandoff(ctx context.Context, scope domain.AuthScope, id string, updatedAt time.Time) error {
	scope, err := requireScope(scope)
	if err != nil {
		return err
	}
	res := b.w.WithContext(ctx).Model(&stepRow{}).
		Where("tenant_id = ? AND id = ?", scope.TenantID, id).
		Updates(map[string]any{
			"handoff_count": gorm.Expr("handoff_count + 1"),
			"updated_at":    updatedAt.UTC().UnixNano(),
		})
	if res.Error != nil {
		return b.store.classifyErr(res.Error)
	}
	if res.RowsAffected == 0 {
		return domain.ErrNotFound
	}
	return nil
}

func mapStep(row stepRow) (domain.Step, error) {
	var sel domain.NodeSelector
	if err := unmarshalJSONString(row.NodeSelectorJSON, &sel); err != nil {
		return domain.Step{}, err
	}
	var deps []string
	if err := unmarshalJSONString(row.DependsOnJSON, &deps); err != nil {
		return domain.Step{}, err
	}
	var fallbacks []string
	if err := unmarshalJSONString(row.FallbackHarnessesJSON, &fallbacks); err != nil {
		return domain.Step{}, err
	}
	var repoIDs []string
	if err := unmarshalJSONString(row.RepoIDsJSON, &repoIDs); err != nil {
		return domain.Step{}, err
	}
	var preferTags []string
	if err := unmarshalJSONString(row.PreferTagsJSON, &preferTags); err != nil {
		return domain.Step{}, err
	}
	return domain.Step{
		ID:                row.ID,
		TenantID:          row.TenantID,
		MatterID:          row.MatterID,
		Name:              row.Name,
		State:             domain.StepState(row.State),
		CapabilityProfile: row.CapabilityProfile,
		CapabilityID:      row.CapabilityID,
		PreferTags:        preferTags,
		PreferredNodeID:   row.PreferredNodeID,
		Model:             row.Model,
		ReasoningEffort:   row.ReasoningEffort,
		Prompt:            row.Prompt,
		Workdir:           row.Workdir,
		RepoDir:           row.RepoDir,
		RepoIDs:           repoIDs,
		RepoAccessMode:    domain.RepoAccessMode(row.RepoAccessMode),
		BaseRef:           row.BaseRef,
		ReadOnly:          row.ReadOnly,
		FallbackHarnesses: fallbacks,
		NodeSelector:      sel,
		DependsOn:         deps,
		MaxHandoffs:       row.MaxHandoffs,
		HandoffCount:      row.HandoffCount,
		MaxAutoFixRounds:  row.MaxAutoFixRounds,
		AutoFixCount:      row.AutoFixCount,
		CreatedAt:         time.Unix(0, row.CreatedAt).UTC(),
		UpdatedAt:         time.Unix(0, row.UpdatedAt).UTC(),
	}, nil
}

func (b *repoBundle) CreateRun(ctx context.Context, scope domain.AuthScope, run domain.Run) error {
	scope, err := requireScope(scope)
	if err != nil {
		return err
	}
	isStep := run.StepID != ""
	isTurn := run.TurnID != ""
	if isStep == isTurn {
		return fmt.Errorf("run must belong exclusively to either a step or a turn: %w", domain.ErrInvalidInput)
	}
	if isStep {
		// Verify parent step belongs to the caller's tenant (prevents cross-tenant step DoS).
		var stepCount int64
		if err := b.w.WithContext(ctx).Model(&stepRow{}).
			Where("tenant_id = ? AND id = ? AND matter_id = ?", scope.TenantID, run.StepID, run.MatterID).
			Count(&stepCount).Error; err != nil {
			return b.store.classifyErr(err)
		}
		if stepCount == 0 {
			return fmt.Errorf("step(%s) not found in tenant: %w", run.StepID, domain.ErrNotFound)
		}
	} else {
		var turnCount int64
		if err := b.w.WithContext(ctx).Model(&turnRow{}).
			Where("tenant_id = ? AND id = ? AND thread_id = ?", scope.TenantID, run.TurnID, run.ThreadID).
			Count(&turnCount).Error; err != nil {
			return b.store.classifyErr(err)
		}
		if turnCount == 0 {
			return fmt.Errorf("turn(%s) not found in tenant: %w", run.TurnID, domain.ErrNotFound)
		}
		if run.MatterID != "" {
			var matterCount int64
			if err := b.w.WithContext(ctx).Model(&matterRow{}).
				Where("tenant_id = ? AND id = ?", scope.TenantID, run.MatterID).
				Count(&matterCount).Error; err != nil {
				return b.store.classifyErr(err)
			}
			if matterCount == 0 {
				return fmt.Errorf("matter(%s) not found in tenant: %w", run.MatterID, domain.ErrNotFound)
			}
		}
	}
	if run.ID == "" {
		run.ID = domain.NewID()
	}
	if run.State == "" {
		run.State = domain.RunStateQueued
	}
	fallbacksJSON, err := marshalJSONString(run.FallbackHarnesses)
	if err != nil {
		return err
	}
	now := time.Now().UTC().UnixNano()
	return b.store.classifyErr(b.w.WithContext(ctx).Create(&runRow{
		ID:                    run.ID,
		TenantID:              scope.TenantID,
		MatterID:              strPtrOrNil(run.MatterID),
		StepID:                strPtrOrNil(run.StepID),
		ThreadID:              strPtrOrNil(run.ThreadID),
		TurnID:                strPtrOrNil(run.TurnID),
		NodeID:                run.NodeID,
		HarnessInstanceID:     run.HarnessInstanceID,
		Model:                 run.Model,
		ReasoningEffort:       run.ReasoningEffort,
		State:                 string(run.State),
		ParkedSessionID:       run.ParkedSessionID,
		Workdir:               run.Workdir,
		RepoDir:               run.RepoDir,
		BaseRef:               run.BaseRef,
		WorktreePath:          run.WorktreePath,
		LastCheckpointRef:     run.LastCheckpointRef,
		ReadOnly:              run.ReadOnly,
		FallbackHarnessesJSON: fallbacksJSON,
		StopRequested:         run.StopRequested,
		LastAckedSeq:          run.LastAckedSeq,
		TraceID:               run.TraceID,
		Prompt:                run.Prompt,
		AttachmentsJSON:       domain.MarshalAttachmentsJSON(run.Attachments),
		Summary:               run.Summary,
		ErrorCode:             run.ErrorCode,
		ErrorMessage:          run.ErrorMessage,
		CacheReadTokens:       run.CacheReadTokens,
		CacheWriteTokens:      run.CacheWriteTokens,
		ResumeRequested:       run.ResumeRequested,
		UsageBasis:            run.UsageBasis,
		UsageBaseID:           run.UsageBaseID,
		CostSource:            run.CostSource,
		WorktreeScope:         run.WorktreeScope,
		MaskFingerprint:       run.MaskFingerprint,
		ToolProfile:           run.ToolProfile,
		ColdRetry:             run.ColdRetry,
		ReportedInput:         run.ReportedInput,
		ReportedOutput:        run.ReportedOutput,
		ReportedRead:          run.ReportedRead,
		ReportedWrite:         run.ReportedWrite,
		ReportedCost:          run.ReportedCost,
		SessionWorkspace:      run.SessionWorkspace,
		TokensIn:              run.TokensIn,
		TokensOut:             run.TokensOut,
		CostUSD:               run.CostUSD,
		StartedAt:             int64PtrFromTime(run.StartedAt),
		FinishedAt:            int64PtrFromTime(run.FinishedAt),
		CreatedAt:             now,
		UpdatedAt:             now,
	}).Error)
}

func (b *repoBundle) GetRun(ctx context.Context, scope domain.AuthScope, id string) (domain.Run, error) {
	scope, err := requireScope(scope)
	if err != nil {
		return domain.Run{}, err
	}
	var row runRow
	if err := b.r.WithContext(ctx).Where("tenant_id = ? AND id = ?", scope.TenantID, id).First(&row).Error; err != nil {
		return domain.Run{}, b.store.classifyErr(err)
	}
	return mapRun(row), nil
}

func (b *repoBundle) ListRunsByMatter(ctx context.Context, scope domain.AuthScope, matterID string) ([]domain.Run, error) {
	scope, err := requireScope(scope)
	if err != nil {
		return nil, err
	}
	var rows []runRow
	if err := b.r.WithContext(ctx).Where("tenant_id = ? AND matter_id = ?", scope.TenantID, matterID).
		Order("created_at DESC, id DESC").Limit(maxSafeListRows).Find(&rows).Error; err != nil {
		return nil, b.store.classifyErr(err)
	}
	slices.Reverse(rows)
	out := make([]domain.Run, 0, len(rows))
	for _, row := range rows {
		out = append(out, mapRun(row))
	}
	return out, nil
}

var liveRunStates = []domain.RunState{domain.RunStateQueued, domain.RunStateDispatching, domain.RunStateRunning, domain.RunStateAwaitingApproval, domain.RunStateCancelling, domain.RunStateOutcomeUnknown}

func (b *repoBundle) ListRunsByMatters(ctx context.Context, scope domain.AuthScope, matterIDs []string) ([]domain.Run, error) {
	scope, err := requireScope(scope)
	if err != nil {
		return nil, err
	}
	if len(matterIDs) == 0 {
		return nil, nil
	}
	var rows []runRow
	// Unary +created_at prevents SQLite from scanning idx_runs_tenant_created across the
	// entire tenant just to avoid a temp B-tree sort over the small IN (...) result set.
	if err := b.r.WithContext(ctx).Where("tenant_id = ? AND matter_id IN ?", scope.TenantID, matterIDs).
		Order("+created_at DESC, id DESC").Limit(maxSafeListRows).Find(&rows).Error; err != nil {
		return nil, b.store.classifyErr(err)
	}
	slices.Reverse(rows)
	out := make([]domain.Run, 0, len(rows))
	for _, row := range rows {
		out = append(out, mapRun(row))
	}
	return out, nil
}

func (b *repoBundle) ListRunsByTurnIDs(ctx context.Context, scope domain.AuthScope, turnIDs []string) (map[string][]domain.Run, error) {
	scope, err := requireScope(scope)
	if err != nil {
		return nil, err
	}
	out := make(map[string][]domain.Run, len(turnIDs))
	if len(turnIDs) == 0 {
		return out, nil
	}
	var rows []runRow
	if err := b.r.WithContext(ctx).
		Where("tenant_id = ? AND turn_id IN ?", scope.TenantID, turnIDs).
		Order("+created_at ASC, id ASC").
		Limit(maxSafeListRows).
		Find(&rows).Error; err != nil {
		return nil, b.store.classifyErr(err)
	}
	for _, row := range rows {
		if row.TurnID != nil && *row.TurnID != "" {
			out[*row.TurnID] = append(out[*row.TurnID], mapRun(row))
		}
	}
	return out, nil
}

// ActiveThreadRuns avoids scanning a long-lived main conversation's transcript.
func (b *repoBundle) ActiveThreadRuns(ctx context.Context, scope domain.AuthScope, threadID string) ([]domain.Run, error) {
	scope, err := requireScope(scope)
	if err != nil {
		return nil, err
	}
	var rows []runRow
	if err := b.r.WithContext(ctx).Select("id", "state", "node_id", "harness_instance_id", "created_at", "updated_at", "started_at").
		Where("tenant_id = ? AND thread_id = ? AND state IN ?", scope.TenantID, threadID, liveRunStates).
		Where("EXISTS (SELECT 1 FROM threads t WHERE t.id = runs.thread_id AND t.tenant_id = runs.tenant_id AND t.owner_user_id = ?)", scope.UserID).
		Order("created_at DESC, id DESC").Find(&rows).Error; err != nil {
		return nil, b.store.classifyErr(err)
	}
	out := make([]domain.Run, 0, len(rows))
	for _, row := range rows {
		out = append(out, mapRun(row))
	}
	return out, nil
}

func (b *repoBundle) ListRunsByThread(ctx context.Context, scope domain.AuthScope, threadID string) ([]domain.Run, error) {
	scope, err := requireScope(scope)
	if err != nil {
		return nil, err
	}
	var rows []runRow
	if err := b.r.WithContext(ctx).Where("tenant_id = ? AND thread_id = ?", scope.TenantID, threadID).
		Order("created_at DESC, id DESC").Limit(maxSafeListRows).Find(&rows).Error; err != nil {
		return nil, b.store.classifyErr(err)
	}
	slices.Reverse(rows)
	out := make([]domain.Run, 0, len(rows))
	for _, row := range rows {
		out = append(out, mapRun(row))
	}
	return out, nil
}

func (b *repoBundle) ListActiveRunsByThreads(ctx context.Context, scope domain.AuthScope, threadIDs []string) (map[string][]domain.Run, error) {
	scope, err := requireScope(scope)
	if err != nil {
		return nil, err
	}
	out := make(map[string][]domain.Run)
	if len(threadIDs) == 0 {
		return out, nil
	}
	strStates := make([]string, 0, len(liveRunStates))
	for _, st := range liveRunStates {
		strStates = append(strStates, string(st))
	}
	var rows []runRow
	// Omit SQL ORDER BY on created_at so SQLite always seeks via idx_runs_thread / idx_runs_tenant_state
	// instead of scanning idx_runs_tenant_created across all historical runs; sort the small active set in Go.
	if err := b.r.WithContext(ctx).
		Where("tenant_id = ? AND thread_id IN ? AND state IN ?", scope.TenantID, threadIDs, strStates).
		Limit(maxSafeListRows).
		Find(&rows).Error; err != nil {
		return nil, b.store.classifyErr(err)
	}
	slices.SortFunc(rows, func(a, b runRow) int {
		if a.CreatedAt != b.CreatedAt {
			if a.CreatedAt < b.CreatedAt {
				return -1
			}
			return 1
		}
		return strings.Compare(a.ID, b.ID)
	})
	for _, row := range rows {
		tid := derefStrPtr(row.ThreadID)
		if tid != "" {
			out[tid] = append(out[tid], mapRun(row))
		}
	}
	return out, nil
}

func (b *repoBundle) ListRunsByNodeAndStates(ctx context.Context, scope domain.AuthScope, nodeID string, states []domain.RunState) ([]domain.Run, error) {
	scope, err := requireScope(scope)
	if err != nil {
		return nil, err
	}
	q := b.r.WithContext(ctx).Model(&runRow{}).Where("tenant_id = ? AND node_id = ?", scope.TenantID, nodeID)
	if len(states) > 0 {
		strStates := make([]string, 0, len(states))
		for _, st := range states {
			strStates = append(strStates, string(st))
		}
		q = q.Where("state IN ?", strStates)
	}
	var rows []runRow
	if err := q.Order("created_at ASC, id ASC").Limit(maxSafeListRows).Find(&rows).Error; err != nil {
		return nil, b.store.classifyErr(err)
	}
	out := make([]domain.Run, 0, len(rows))
	for _, row := range rows {
		out = append(out, mapRun(row))
	}
	return out, nil
}

func (b *repoBundle) ListRunsByStates(ctx context.Context, scope domain.AuthScope, states []domain.RunState) ([]domain.Run, error) {
	scope, err := requireScope(scope)
	if err != nil {
		return nil, err
	}
	q := b.r.WithContext(ctx).Model(&runRow{}).Where("tenant_id = ?", scope.TenantID)
	if len(states) > 0 {
		strStates := make([]string, 0, len(states))
		for _, st := range states {
			strStates = append(strStates, string(st))
		}
		q = q.Where("state IN ?", strStates)
	}
	var rows []runRow
	if err := q.Order("updated_at ASC").Limit(maxSafeListRows).Find(&rows).Error; err != nil {
		return nil, b.store.classifyErr(err)
	}
	out := make([]domain.Run, 0, len(rows))
	for _, row := range rows {
		out = append(out, mapRun(row))
	}
	return out, nil
}

func (b *repoBundle) ListRunsSince(ctx context.Context, scope domain.AuthScope, since time.Time, limit int) ([]domain.Run, error) {
	scope, err := requireScope(scope)
	if err != nil {
		return nil, err
	}
	if limit <= 0 || limit > 10000 {
		limit = 5000
	}
	var rows []runRow
	if err := b.r.WithContext(ctx).Model(&runRow{}).
		Where("tenant_id = ? AND created_at >= ?", scope.TenantID, since.UTC().UnixNano()).
		Order("created_at DESC, id DESC").
		Limit(limit).
		Find(&rows).Error; err != nil {
		return nil, b.store.classifyErr(err)
	}
	out := make([]domain.Run, 0, len(rows))
	for _, row := range rows {
		out = append(out, mapRun(row))
	}
	return out, nil
}

func (b *repoBundle) TransitionRunState(ctx context.Context, scope domain.AuthScope, id string, from, to domain.RunState, patch domain.RunPatch) error {
	scope, err := requireScope(scope)
	if err != nil {
		return err
	}
	if err := domain.TransitionRun(from, to); err != nil {
		b.metrics.FSMConflicts.WithLabelValues("run").Inc()
		b.metrics.FSMTransitions.WithLabelValues("run", string(from), string(to), "invalid").Inc()
		return err
	}
	updatedAt := patch.UpdatedAt
	if updatedAt.IsZero() {
		updatedAt = time.Now().UTC()
	}
	updates := map[string]any{
		"state":      string(to),
		"updated_at": updatedAt.UTC().UnixNano(),
	}
	if to == domain.RunStateCancelling || from == domain.RunStateCancelling {
		updates["stop_requested"] = true
	}
	if patch.Summary != "" {
		updates["summary"] = patch.Summary
	}
	if patch.ParkedSessionID != "" {
		updates["parked_session_id"] = patch.ParkedSessionID
	}
	if patch.WorktreePath != "" {
		updates["worktree_path"] = patch.WorktreePath
	}
	if patch.LastCheckpointRef != "" {
		updates["last_checkpoint_ref"] = patch.LastCheckpointRef
	}
	if patch.ErrorCode != "" {
		updates["error_code"] = patch.ErrorCode
	}
	if patch.ErrorMessage != "" {
		updates["error_message"] = patch.ErrorMessage
	}
	if patch.UsageBasis != "" {
		updates["usage_basis"] = patch.UsageBasis
		updates["reported_input"] = patch.ReportedInput
		updates["reported_output"] = patch.ReportedOutput
		updates["reported_read"] = patch.ReportedRead
		updates["reported_write"] = patch.ReportedWrite
		updates["reported_cost"] = patch.ReportedCost
	}
	if patch.CostSource != "" {
		updates["cost_source"] = patch.CostSource
	}
	if patch.CacheReadTokens != nil {
		updates["cache_read_tokens"] = *patch.CacheReadTokens
	}
	if patch.CacheWriteTokens != nil {
		updates["cache_write_tokens"] = *patch.CacheWriteTokens
	}
	if patch.TokensIn != 0 {
		updates["tokens_in"] = gorm.Expr("tokens_in + ?", patch.TokensIn)
	}
	if patch.TokensOut != 0 {
		updates["tokens_out"] = gorm.Expr("tokens_out + ?", patch.TokensOut)
	}
	if patch.CostUSD != 0 {
		updates["cost_usd"] = gorm.Expr("cost_usd + ?", patch.CostUSD)
	}
	if patch.StartedAt != nil {
		updates["started_at"] = patch.StartedAt.UTC().UnixNano()
	}
	if patch.FinishedAt != nil {
		updates["finished_at"] = patch.FinishedAt.UTC().UnixNano()
	}
	res := b.w.WithContext(ctx).Model(&runRow{}).
		Where("tenant_id = ? AND id = ? AND state = ?", scope.TenantID, id, string(from)).
		Updates(updates)
	if res.Error != nil {
		return b.store.classifyErr(res.Error)
	}
	if res.RowsAffected == 0 {
		b.metrics.FSMConflicts.WithLabelValues("run").Inc()
		return fmt.Errorf("run(%s) state mismatch for %s->%s: %w", id, from, to, domain.ErrConflict)
	}
	if to == domain.RunStateOutcomeUnknown {
		b.metrics.RunOutcomeUnknown.Inc()
	}
	b.metrics.FSMTransitions.WithLabelValues("run", string(from), string(to), "ok").Inc()
	return nil
}

func (b *repoBundle) UpdateRunProgress(ctx context.Context, scope domain.AuthScope, id string, prog domain.RunProgress) error {
	scope, err := requireScope(scope)
	if err != nil {
		return err
	}
	updatedAt := prog.UpdatedAt
	if updatedAt.IsZero() {
		updatedAt = time.Now().UTC()
	}
	updates := map[string]any{
		"last_acked_seq": gorm.Expr("CASE WHEN last_acked_seq < ? THEN ? ELSE last_acked_seq END", prog.LastAckedSeq, prog.LastAckedSeq),
		"updated_at":     updatedAt.UTC().UnixNano(),
	}
	if prog.Summary != "" {
		updates["summary"] = prog.Summary
	}
	if prog.ParkedSessionID != "" {
		updates["parked_session_id"] = prog.ParkedSessionID
	}
	if prog.WorktreePath != "" {
		updates["worktree_path"] = prog.WorktreePath
	}
	if prog.LastCheckpointRef != "" {
		updates["last_checkpoint_ref"] = prog.LastCheckpointRef
	}
	if prog.Model != "" {
		updates["model"] = gorm.Expr("CASE WHEN model = '' THEN ? ELSE model END", prog.Model)
	}
	if prog.TokensIn != 0 {
		updates["tokens_in"] = gorm.Expr("tokens_in + ?", prog.TokensIn)
	}
	if prog.TokensOut != 0 {
		updates["tokens_out"] = gorm.Expr("tokens_out + ?", prog.TokensOut)
	}
	if prog.CostUSD != 0 {
		updates["cost_usd"] = gorm.Expr("cost_usd + ?", prog.CostUSD)
	}
	res := b.w.WithContext(ctx).Model(&runRow{}).
		Where("tenant_id = ? AND id = ?", scope.TenantID, id).
		Updates(updates)
	if res.Error != nil {
		return b.store.classifyErr(res.Error)
	}
	if res.RowsAffected == 0 {
		return domain.ErrNotFound
	}
	return nil
}

func (b *repoBundle) SumSpentSince(ctx context.Context, scope domain.AuthScope, since time.Time) (float64, error) {
	scope, err := requireScope(scope)
	if err != nil {
		return 0, err
	}
	var total float64
	err = b.r.WithContext(ctx).Model(&runRow{}).
		Select("COALESCE(SUM(cost_usd), 0)").
		Where("tenant_id = ? AND created_at >= ?", scope.TenantID, since.UTC().UnixNano()).
		Scan(&total).Error
	if err != nil {
		return 0, b.store.classifyErr(err)
	}
	return total, nil
}

func mapRun(row runRow) domain.Run {
	var fallbacks []string
	if err := unmarshalJSONString(row.FallbackHarnessesJSON, &fallbacks); err != nil {
		fallbacks = nil
	}
	return domain.Run{
		ID:                row.ID,
		TenantID:          row.TenantID,
		MatterID:          derefStrPtr(row.MatterID),
		StepID:            derefStrPtr(row.StepID),
		ThreadID:          derefStrPtr(row.ThreadID),
		TurnID:            derefStrPtr(row.TurnID),
		NodeID:            row.NodeID,
		HarnessInstanceID: row.HarnessInstanceID,
		Model:             row.Model,
		ReasoningEffort:   row.ReasoningEffort,
		State:             domain.RunState(row.State),
		ParkedSessionID:   row.ParkedSessionID,
		Workdir:           row.Workdir,
		RepoDir:           row.RepoDir,
		BaseRef:           row.BaseRef,
		WorktreePath:      row.WorktreePath,
		LastCheckpointRef: row.LastCheckpointRef,
		ReadOnly:          row.ReadOnly,
		FallbackHarnesses: fallbacks,
		StopRequested:     row.StopRequested,
		LastAckedSeq:      row.LastAckedSeq,
		TraceID:           row.TraceID,
		Prompt:            row.Prompt,
		Attachments:       domain.UnmarshalAttachmentsJSON(row.AttachmentsJSON),
		Summary:           row.Summary,
		ErrorCode:         row.ErrorCode,
		ErrorMessage:      row.ErrorMessage,
		CacheReadTokens:   row.CacheReadTokens,
		CacheWriteTokens:  row.CacheWriteTokens,
		ResumeRequested:   row.ResumeRequested,
		UsageBasis:        row.UsageBasis,
		UsageBaseID:       row.UsageBaseID,
		CostSource:        row.CostSource,
		WorktreeScope:     row.WorktreeScope,
		MaskFingerprint:   row.MaskFingerprint,
		ToolProfile:       row.ToolProfile,
		ColdRetry:         row.ColdRetry,
		ReportedInput:     row.ReportedInput,
		ReportedOutput:    row.ReportedOutput,
		ReportedRead:      row.ReportedRead,
		ReportedWrite:     row.ReportedWrite,
		ReportedCost:      row.ReportedCost,
		SessionWorkspace:  row.SessionWorkspace,
		TokensIn:          row.TokensIn,
		TokensOut:         row.TokensOut,
		CostUSD:           row.CostUSD,
		StartedAt:         timePtrFromInt64Ptr(row.StartedAt),
		FinishedAt:        timePtrFromInt64Ptr(row.FinishedAt),
		CreatedAt:         time.Unix(0, row.CreatedAt).UTC(),
		UpdatedAt:         time.Unix(0, row.UpdatedAt).UTC(),
	}
}
