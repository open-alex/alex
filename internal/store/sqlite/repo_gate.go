package sqlite

import (
	"context"
	"fmt"
	"time"

	"github.com/open-alex/alex/internal/domain"
)

func (b *repoBundle) CreateGate(ctx context.Context, scope domain.AuthScope, g domain.Gate) error {
	scope, err := requireScope(scope)
	if err != nil {
		return err
	}
	if g.ID == "" {
		g.ID = domain.NewID()
	}
	if g.State == "" {
		g.State = domain.GateStateOpen
	}
	if g.Priority == "" {
		g.Priority = domain.GatePriorityNormal
	}
	if g.IdempotencyKey == "" {
		g.IdempotencyKey = g.ID
	}
	evJSON, err := marshalJSONString(g.EvidenceRefs)
	if err != nil {
		return err
	}
	optJSON, err := marshalJSONString(g.Options)
	if err != nil {
		return err
	}
	now := time.Now().UTC().UnixNano()
	return b.store.classifyErr(b.w.WithContext(ctx).Create(&gateRow{
		ID:               g.ID,
		TenantID:         scope.TenantID,
		SpaceID:          g.SpaceID,
		ThreadID:         g.ThreadID,
		MatterID:         g.MatterID,
		StepID:           g.StepID,
		RunID:            g.RunID,
		OwnerUserID:      scope.UserID,
		Kind:             string(g.Kind),
		Priority:         string(g.Priority),
		State:            string(g.State),
		Title:            g.Title,
		Summary:          g.Summary,
		EvidenceRefsJSON: evJSON,
		OptionsJSON:      optJSON,
		IdempotencyKey:   g.IdempotencyKey,
		ChosenOption:     g.ChosenOption,
		DecisionNote:     g.DecisionNote,
		ActorUserID:      g.ActorUserID,
		DeferredUntil:    int64PtrFromTime(g.DeferredUntil),
		ExpiresAt:        int64PtrFromTime(g.ExpiresAt),
		ResolvedAt:       int64PtrFromTime(g.ResolvedAt),
		CreatedAt:        now,
		UpdatedAt:        now,
	}).Error)
}

func (b *repoBundle) GetGate(ctx context.Context, scope domain.AuthScope, id string) (domain.Gate, error) {
	scope, err := requireScope(scope)
	if err != nil {
		return domain.Gate{}, err
	}
	var row gateRow
	if err := b.r.WithContext(ctx).Where("tenant_id = ? AND id = ?", scope.TenantID, id).First(&row).Error; err != nil {
		return domain.Gate{}, b.store.classifyErr(err)
	}
	return mapGate(row)
}

func (b *repoBundle) ListOpenGates(ctx context.Context, scope domain.AuthScope, spaceID string, limit int) ([]domain.Gate, error) {
	scope, err := requireScope(scope)
	if err != nil {
		return nil, err
	}
	q := b.r.WithContext(ctx).Model(&gateRow{}).Where("tenant_id = ? AND owner_user_id = ? AND state = ?", scope.TenantID, scope.UserID, string(domain.GateStateOpen))
	if spaceID != "" {
		q = q.Where("space_id = ?", spaceID)
	}
	var rows []gateRow
	if limit >= 0 {
		q = q.Limit(normalizeLimit(limit))
	}
	if err := q.Order("CASE priority WHEN 'urgent' THEN 0 ELSE 1 END, created_at DESC, id DESC").Find(&rows).Error; err != nil {
		return nil, b.store.classifyErr(err)
	}
	out := make([]domain.Gate, 0, len(rows))
	for _, row := range rows {
		g, err := mapGate(row)
		if err != nil {
			return nil, err
		}
		out = append(out, g)
	}
	return out, nil
}

func (b *repoBundle) ListGatesByMatter(ctx context.Context, scope domain.AuthScope, matterID string) ([]domain.Gate, error) {
	scope, err := requireScope(scope)
	if err != nil {
		return nil, err
	}
	var rows []gateRow
	if err := b.r.WithContext(ctx).
		Where("tenant_id = ? AND matter_id = ?", scope.TenantID, matterID).
		Order("created_at DESC").
		Find(&rows).Error; err != nil {
		return nil, b.store.classifyErr(err)
	}
	out := make([]domain.Gate, 0, len(rows))
	for _, row := range rows {
		g, err := mapGate(row)
		if err != nil {
			return nil, err
		}
		out = append(out, g)
	}
	return out, nil
}

func (b *repoBundle) ListGatesByThread(ctx context.Context, scope domain.AuthScope, threadID string) ([]domain.Gate, error) {
	scope, err := requireScope(scope)
	if err != nil {
		return nil, err
	}
	var rows []gateRow
	if err := b.r.WithContext(ctx).
		Where("tenant_id = ? AND thread_id = ?", scope.TenantID, threadID).
		Order("created_at DESC").
		Find(&rows).Error; err != nil {
		return nil, b.store.classifyErr(err)
	}
	out := make([]domain.Gate, 0, len(rows))
	for _, row := range rows {
		g, err := mapGate(row)
		if err != nil {
			return nil, err
		}
		out = append(out, g)
	}
	return out, nil
}

func (b *repoBundle) ListRecentResolvedGates(ctx context.Context, scope domain.AuthScope, spaceID string, limit int) ([]domain.Gate, error) {
	scope, err := requireScope(scope)
	if err != nil {
		return nil, err
	}
	q := b.r.WithContext(ctx).Model(&gateRow{}).
		Where("tenant_id = ? AND owner_user_id = ? AND state = ? AND resolved_at IS NOT NULL", scope.TenantID, scope.UserID, string(domain.GateStateResolved))
	if spaceID != "" {
		q = q.Where("space_id = ?", spaceID)
	}
	var rows []gateRow
	if err := q.Order("resolved_at DESC, id DESC").Limit(normalizeLimit(limit)).Find(&rows).Error; err != nil {
		return nil, b.store.classifyErr(err)
	}
	out := make([]domain.Gate, 0, len(rows))
	for _, row := range rows {
		g, err := mapGate(row)
		if err != nil {
			return nil, err
		}
		out = append(out, g)
	}
	return out, nil
}

func (b *repoBundle) DeferGate(ctx context.Context, scope domain.AuthScope, id string, deferredUntil time.Time, _ string, updatedAt time.Time) error {
	scope, err := requireScope(scope)
	if err != nil {
		return err
	}
	updates := map[string]any{
		"deferred_until": deferredUntil.UTC().UnixNano(),
		"actor_user_id":  scope.UserID,
		"updated_at":     updatedAt.UTC().UnixNano(),
	}
	res := b.w.WithContext(ctx).Model(&gateRow{}).
		Where("tenant_id = ? AND id = ? AND state = ?", scope.TenantID, id, string(domain.GateStateOpen)).
		Updates(updates)
	if res.Error != nil {
		return b.store.classifyErr(res.Error)
	}
	if res.RowsAffected == 0 {
		return fmt.Errorf("gate(%s) not open for defer: %w", id, domain.ErrAlreadyResolved)
	}
	return nil
}

func (b *repoBundle) TransitionGateState(ctx context.Context, scope domain.AuthScope, id string, from, to domain.GateState, chosenOption, note string, resolvedAt *time.Time, updatedAt time.Time) error {
	scope, err := requireScope(scope)
	if err != nil {
		return err
	}
	if err := domain.TransitionGate(from, to); err != nil {
		b.metrics.FSMConflicts.WithLabelValues("gate").Inc()
		b.metrics.FSMTransitions.WithLabelValues("gate", string(from), string(to), "invalid").Inc()
		return err
	}
	updates := map[string]any{
		"state":         string(to),
		"actor_user_id": scope.UserID,
		"updated_at":    updatedAt.UTC().UnixNano(),
	}
	if chosenOption != "" {
		updates["chosen_option"] = chosenOption
	}
	if note != "" {
		updates["decision_note"] = note
	}
	if resolvedAt != nil {
		updates["resolved_at"] = resolvedAt.UTC().UnixNano()
	}
	res := b.w.WithContext(ctx).Model(&gateRow{}).
		Where("tenant_id = ? AND id = ? AND state = ?", scope.TenantID, id, string(from)).
		Updates(updates)
	if res.Error != nil {
		return b.store.classifyErr(res.Error)
	}
	if res.RowsAffected == 0 {
		b.metrics.FSMConflicts.WithLabelValues("gate").Inc()
		return fmt.Errorf("gate(%s) already transitioned from %s: %w", id, from, domain.ErrAlreadyResolved)
	}
	b.metrics.FSMTransitions.WithLabelValues("gate", string(from), string(to), "ok").Inc()
	return nil
}

func mapGate(row gateRow) (domain.Gate, error) {
	var refs []string
	if err := unmarshalJSONString(row.EvidenceRefsJSON, &refs); err != nil {
		return domain.Gate{}, err
	}
	var opts []domain.GateOption
	if err := unmarshalJSONString(row.OptionsJSON, &opts); err != nil {
		return domain.Gate{}, err
	}
	return domain.Gate{
		ID:             row.ID,
		TenantID:       row.TenantID,
		SpaceID:        row.SpaceID,
		ThreadID:       row.ThreadID,
		MatterID:       row.MatterID,
		StepID:         row.StepID,
		RunID:          row.RunID,
		OwnerUserID:    row.OwnerUserID,
		Kind:           domain.GateKind(row.Kind),
		Priority:       domain.GatePriority(row.Priority),
		State:          domain.GateState(row.State),
		Title:          row.Title,
		Summary:        row.Summary,
		EvidenceRefs:   refs,
		Options:        opts,
		IdempotencyKey: row.IdempotencyKey,
		ChosenOption:   row.ChosenOption,
		DecisionNote:   row.DecisionNote,
		ActorUserID:    row.ActorUserID,
		DeferredUntil:  timePtrFromInt64Ptr(row.DeferredUntil),
		ExpiresAt:      timePtrFromInt64Ptr(row.ExpiresAt),
		ResolvedAt:     timePtrFromInt64Ptr(row.ResolvedAt),
		CreatedAt:      time.Unix(0, row.CreatedAt).UTC(),
		UpdatedAt:      time.Unix(0, row.UpdatedAt).UTC(),
	}, nil
}

// LatestDecisions reads at most one closed gate per child, avoiding one query per notification.
func (b *repoBundle) LatestDecisions(ctx context.Context, scope domain.AuthScope, spaceID string, matterIDs []string) (map[string]domain.Gate, error) {
	if _, err := requireScope(scope); err != nil {
		return nil, err
	}
	out := make(map[string]domain.Gate, len(matterIDs))
	if len(matterIDs) == 0 {
		return out, nil
	}
	ranked := b.r.WithContext(ctx).Model(&gateRow{}).
		Select("*, ROW_NUMBER() OVER (PARTITION BY matter_id ORDER BY resolved_at DESC, id DESC) AS position").
		Where("tenant_id = ? AND owner_user_id = ? AND space_id = ? AND matter_id IN ? AND resolved_at IS NOT NULL", scope.TenantID, scope.UserID, spaceID, matterIDs)
	var rows []gateRow
	if err := b.r.WithContext(ctx).Table("(?) AS decisions", ranked).Where("position = 1").Find(&rows).Error; err != nil {
		return nil, b.store.classifyErr(err)
	}
	for _, r := range rows {
		g, err := mapGate(r)
		if err != nil {
			return nil, err
		}
		out[g.MatterID] = g
	}
	return out, nil
}
