package sqlite

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/open-alex/alex/internal/domain"
)

func (b *repoBundle) EnsureDefaultTenantAndOwner(ctx context.Context) error {
	now := time.Now().UTC().UnixNano()
	if err := b.w.WithContext(ctx).Clauses(clause.OnConflict{DoNothing: true}).Create(&tenantRow{
		ID:        domain.DefaultTenantID,
		Name:      "Default",
		CreatedAt: now,
	}).Error; err != nil {
		return fmt.Errorf("sqlite.ensure_tenant: %w", b.store.classifyErr(err))
	}
	if err := b.w.WithContext(ctx).Clauses(clause.OnConflict{DoNothing: true}).Create(&userRow{
		ID:        domain.DefaultOwnerUserID,
		TenantID:  domain.DefaultTenantID,
		Username:  "owner",
		Role:      "owner",
		CreatedAt: now,
	}).Error; err != nil {
		return fmt.Errorf("sqlite.ensure_user: %w", b.store.classifyErr(err))
	}
	var existing spaceRow
	findErr := b.w.WithContext(ctx).
		Where("tenant_id = ?", domain.DefaultTenantID).
		Order("is_default DESC, CASE WHEN id = 'personal' THEN 0 WHEN id = 'default' THEN 1 ELSE 2 END ASC, created_at ASC, id ASC").
		First(&existing).Error
	defaultSpaceID := domain.SeedDefaultSpaceID
	switch {
	case errors.Is(findErr, gorm.ErrRecordNotFound):
		// Brand-new installation: seed one neutral default space without overwriting on restart.
		seed := spaceRow{
			ID:                  domain.SeedDefaultSpaceID,
			TenantID:            domain.DefaultTenantID,
			OwnerUserID:         domain.DefaultOwnerUserID,
			Name:                "默认空间",
			Description:         "",
			Tone:                domain.DefaultSpaceTone,
			IsDefault:           true,
			NodePolicyMode:      string(domain.NodePolicyAll),
			LockNodeBoundary:    false,
			DefaultRequiresJSON: "{}",
			CreatedAt:           now,
			UpdatedAt:           now,
		}
		if err := b.w.WithContext(ctx).Clauses(clause.OnConflict{DoNothing: true}).Create(&seed).Error; err != nil {
			return fmt.Errorf("sqlite.ensure_default_space: %w", b.store.classifyErr(err))
		}
	case findErr != nil:
		return fmt.Errorf("sqlite.ensure_default_space.query: %w", b.store.classifyErr(findErr))
	default:
		defaultSpaceID = existing.ID
		if !existing.IsDefault {
			if err := b.w.WithContext(ctx).Model(&spaceRow{}).
				Where("tenant_id = ? AND id = ?", domain.DefaultTenantID, existing.ID).
				Update("is_default", 1).Error; err != nil {
				return fmt.Errorf("sqlite.ensure_default_space.mark: %w", b.store.classifyErr(err))
			}
		}
	}
	sub := userSpaceSubscriptionRow{
		TenantID:   domain.DefaultTenantID,
		UserID:     domain.DefaultOwnerUserID,
		SpaceID:    defaultSpaceID,
		State:      string(domain.SpaceSubActive),
		Pinned:     false,
		SortOrder:  0,
		NotifyMode: string(domain.SpaceNotifyDeliverablesOnly),
		CreatedAt:  now,
		UpdatedAt:  now,
	}
	if err := b.w.WithContext(ctx).Clauses(clause.OnConflict{DoNothing: true}).Create(&sub).Error; err != nil {
		return fmt.Errorf("sqlite.ensure_default_space_sub: %w", b.store.classifyErr(err))
	}
	var capCount int64
	if err := b.w.WithContext(ctx).Model(&capabilityProfileRow{}).
		Where("tenant_id = ?", domain.DefaultTenantID).
		Count(&capCount).Error; err != nil {
		return fmt.Errorf("sqlite.ensure_default_capabilities.count: %w", b.store.classifyErr(err))
	}
	if capCount == 0 {
		defaults := []capabilityProfileRow{
			{
				ID:                "general-multimodal",
				TenantID:          domain.DefaultTenantID,
				Name:              "通用与多模态",
				HarnessInstanceID: "agy",
				TagsJSON:          `["general","docs","design","multimodal","ops"]`,
				WhenToUse:         "日常问答、文档撰写、方案设计、跨节点协调以及包含图片/视频的输入。",
				CostTier:          "medium",
				SpeedTier:         "fast",
				SupportsVision:    true,
				FallbackIDsJSON:   `["deep-coding","strict-review"]`,
				Priority:          100,
				IsDefault:         true,
				Enabled:           true,
				CreatedAt:         now,
				UpdatedAt:         now,
			},
			{
				ID:                "deep-coding",
				TenantID:          domain.DefaultTenantID,
				Name:              "深度研发与重构",
				HarnessInstanceID: "claude-code",
				TagsJSON:          `["coding","refactor","debug","backend","frontend"]`,
				WhenToUse:         "多文件功能实现、复杂 Bug 排查与代码重构。",
				CostTier:          "high",
				SpeedTier:         "medium",
				SupportsVision:    true,
				FallbackIDsJSON:   `["strict-review","general-multimodal"]`,
				Priority:          110,
				IsDefault:         false,
				Enabled:           true,
				CreatedAt:         now,
				UpdatedAt:         now,
			},
			{
				ID:                "strict-review",
				TenantID:          domain.DefaultTenantID,
				Name:              "严谨审查与测试",
				HarnessInstanceID: "codex",
				TagsJSON:          `["review","security","test","audit"]`,
				WhenToUse:         "代码审查、边界用例补齐、安全与回归核查。",
				CostTier:          "medium",
				SpeedTier:         "medium",
				SupportsVision:    false,
				FallbackIDsJSON:   `["deep-coding","general-multimodal"]`,
				Priority:          120,
				IsDefault:         false,
				Enabled:           true,
				CreatedAt:         now,
				UpdatedAt:         now,
			},
		}
		if err := b.w.WithContext(ctx).Clauses(clause.OnConflict{DoNothing: true}).Create(&defaults).Error; err != nil {
			return fmt.Errorf("sqlite.ensure_default_capabilities: %w", b.store.classifyErr(err))
		}
	}
	return nil
}

func (b *repoBundle) UpsertSpace(ctx context.Context, scope domain.AuthScope, s domain.Space) error {
	scope, err := requireScope(scope)
	if err != nil {
		return err
	}
	reqJSON, err := marshalJSONString(s.DefaultRequires)
	if err != nil {
		return fmt.Errorf("sqlite.upsert_space.marshal: %w", err)
	}
	now := time.Now().UTC().UnixNano()
	created, updated := now, now
	if !s.CreatedAt.IsZero() {
		created = s.CreatedAt.UTC().UnixNano()
	}
	if !s.UpdatedAt.IsZero() {
		updated = s.UpdatedAt.UTC().UnixNano()
	}
	owner := s.OwnerUserID
	if owner == "" {
		owner = scope.UserID
	}
	tone := s.Tone
	if tone == "" {
		tone = domain.DefaultSpaceTone
	}
	mode := s.NodePolicyMode
	if mode == "" {
		mode = domain.NodePolicyAll
	}
	row := spaceRow{
		ID:                  s.ID,
		TenantID:            scope.TenantID,
		OwnerUserID:         owner,
		Name:                s.Name,
		Description:         s.Description,
		Tone:                tone,
		IsDefault:           s.IsDefault,
		NodePolicyMode:      string(mode),
		LockNodeBoundary:    s.LockNodeBoundary,
		DefaultRequiresJSON: reqJSON,
		CreatedAt:           created,
		UpdatedAt:           updated,
	}
	return b.store.classifyErr(b.w.WithContext(ctx).Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "tenant_id"}, {Name: "id"}},
		DoUpdates: clause.AssignmentColumns([]string{"name", "description", "tone", "default_requires_json", "updated_at"}),
	}).Create(&row).Error)
}

func (b *repoBundle) CreateProject(ctx context.Context, scope domain.AuthScope, p domain.Project) error {
	scope, err := requireScope(scope)
	if err != nil {
		return err
	}
	if p.ID == "" {
		p.ID = domain.NewID()
	}
	slug := p.Slug
	if slug == "" {
		slug = p.ID
	}
	status := p.Status
	if status == "" {
		status = domain.ProjectStatusActive
	}
	mode := p.NodePolicyMode
	if mode == "" {
		mode = domain.NodePolicyInherit
	}
	req := p.DefaultRequires
	if req == nil {
		req = map[string]string{}
	}
	reqJSON, err := marshalJSONString(req)
	if err != nil {
		return err
	}
	owner := p.OwnerUserID
	if owner == "" {
		owner = scope.UserID
	}
	now := time.Now().UTC().UnixNano()
	created, updated := now, now
	if !p.CreatedAt.IsZero() {
		created = p.CreatedAt.UTC().UnixNano()
	}
	if !p.UpdatedAt.IsZero() {
		updated = p.UpdatedAt.UTC().UnixNano()
	}
	return b.store.classifyErr(b.w.WithContext(ctx).Create(&projectRow{
		ID:                  p.ID,
		TenantID:            scope.TenantID,
		SpaceID:             p.SpaceID,
		OwnerUserID:         owner,
		Slug:                slug,
		Title:               p.Title,
		Description:         p.Description,
		BrainPath:           p.BrainPath,
		Status:              string(status),
		NodePolicyMode:      string(mode),
		DefaultRequiresJSON: reqJSON,
		CreatedAt:           created,
		UpdatedAt:           updated,
	}).Error)
}

func (b *repoBundle) CreateMatter(ctx context.Context, scope domain.AuthScope, m domain.Matter) error {
	scope, err := requireScope(scope)
	if err != nil {
		return err
	}
	if m.ID == "" {
		m.ID = domain.NewID()
	}
	if m.SpaceID == "" {
		m.SpaceID = domain.DefaultSpaceID
	}
	if m.State == "" {
		m.State = domain.MatterStateIntake
	}
	if m.Mode == "" {
		m.Mode = domain.MatterModeAuto
	}
	if m.SourceChannel == "" {
		m.SourceChannel = "web"
	}
	packJSON, err := marshalJSONString(m.ContextPack)
	if err != nil {
		return fmt.Errorf("sqlite.create_matter.marshal_pack: %w", err)
	}
	tools := m.AllowedTools
	if tools == nil {
		tools = []string{}
	}
	toolsJSON, err := marshalJSONString(tools)
	if err != nil {
		return fmt.Errorf("sqlite.create_matter.marshal_tools: %w", err)
	}
	now := time.Now().UTC().UnixNano()
	created, updated := now, now
	if !m.CreatedAt.IsZero() {
		created = m.CreatedAt.UTC().UnixNano()
	}
	if !m.UpdatedAt.IsZero() {
		updated = m.UpdatedAt.UTC().UnixNano()
	}
	return b.store.classifyErr(b.w.WithContext(ctx).Create(&matterRow{
		ID:                     m.ID,
		TenantID:               scope.TenantID,
		SpaceID:                m.SpaceID,
		ProjectID:              m.ProjectID,
		ParentMatterID:         m.ParentMatterID,
		RootMatterID:           m.RootMatterID,
		ThreadID:               m.ThreadID,
		OriginThreadID:         m.OriginThreadID,
		OriginTurnID:           m.OriginTurnID,
		OwnerUserID:            scope.UserID,
		Kind:                   string(m.Kind),
		Mode:                   string(m.Mode),
		State:                  string(m.State),
		Title:                  m.Title,
		SourceChannel:          m.SourceChannel,
		SourceActor:            m.SourceActor,
		SourceRef:              m.SourceRef,
		DedupKey:               m.DedupKey,
		ContextPackJSON:        packJSON,
		VisibilityCeiling:      string(m.VisibilityCeiling),
		Audience:               string(m.Audience),
		ReadOnlyLocked:         m.ReadOnlyLocked,
		AllowedToolsRestricted: m.AllowedToolsRestricted,
		AllowedToolsJSON:       toolsJSON,
		MaxBudgetUSD:           m.MaxBudgetUSD,
		SpentUSD:               m.SpentUSD,
		CreatedAt:              created,
		UpdatedAt:              updated,
	}).Error)
}

func (b *repoBundle) GetMatter(ctx context.Context, scope domain.AuthScope, id string) (domain.Matter, error) {
	scope, err := requireScope(scope)
	if err != nil {
		return domain.Matter{}, err
	}
	var row matterRow
	if err := b.r.WithContext(ctx).Where("tenant_id = ? AND owner_user_id = ? AND id = ?", scope.TenantID, scope.UserID, id).First(&row).Error; err != nil {
		return domain.Matter{}, b.store.classifyErr(err)
	}
	return mapMatter(row)
}

func (b *repoBundle) GetMatterByThread(ctx context.Context, scope domain.AuthScope, threadID string) (domain.Matter, bool, error) {
	scope, err := requireScope(scope)
	if err != nil {
		return domain.Matter{}, false, err
	}
	if threadID == "" {
		return domain.Matter{}, false, nil
	}
	var row matterRow
	err = b.r.WithContext(ctx).Where("tenant_id = ? AND owner_user_id = ? AND thread_id = ?", scope.TenantID, scope.UserID, threadID).First(&row).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return domain.Matter{}, false, nil
		}
		return domain.Matter{}, false, b.store.classifyErr(err)
	}
	m, mapErr := mapMatter(row)
	return m, mapErr == nil, mapErr
}

func (b *repoBundle) ListMattersByIDs(ctx context.Context, scope domain.AuthScope, ids []string) (map[string]domain.Matter, error) {
	scope, err := requireScope(scope)
	if err != nil {
		return nil, err
	}
	out := make(map[string]domain.Matter, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	var rows []matterRow
	if err := b.r.WithContext(ctx).
		Where("tenant_id = ? AND owner_user_id = ? AND id IN ?", scope.TenantID, scope.UserID, ids).
		Limit(maxSafeListRows).
		Find(&rows).Error; err != nil {
		return nil, b.store.classifyErr(err)
	}
	for _, row := range rows {
		m, mapErr := mapMatter(row)
		if mapErr != nil {
			return nil, mapErr
		}
		out[row.ID] = m
	}
	return out, nil
}

func (b *repoBundle) ListMattersByThreads(ctx context.Context, scope domain.AuthScope, threadIDs []string) (map[string]domain.Matter, error) {
	scope, err := requireScope(scope)
	if err != nil {
		return nil, err
	}
	out := make(map[string]domain.Matter)
	if len(threadIDs) == 0 {
		return out, nil
	}
	var rows []matterRow
	if err := b.r.WithContext(ctx).
		Where("tenant_id = ? AND owner_user_id = ? AND thread_id IN ?", scope.TenantID, scope.UserID, threadIDs).
		Limit(maxSafeListRows).
		Find(&rows).Error; err != nil {
		return nil, b.store.classifyErr(err)
	}
	for _, row := range rows {
		m, mapErr := mapMatter(row)
		if mapErr != nil {
			return nil, mapErr
		}
		out[row.ThreadID] = m
	}
	return out, nil
}

func (b *repoBundle) ListMattersByOriginThread(ctx context.Context, scope domain.AuthScope, originThreadID string) ([]domain.Matter, error) {
	scope, err := requireScope(scope)
	if err != nil {
		return nil, err
	}
	if originThreadID == "" {
		return nil, nil
	}
	var rows []matterRow
	if err := b.r.WithContext(ctx).
		Where("tenant_id = ? AND origin_thread_id = ?", scope.TenantID, originThreadID).
		Order("created_at ASC, id ASC").
		Limit(200).
		Find(&rows).Error; err != nil {
		return nil, b.store.classifyErr(err)
	}
	out := make([]domain.Matter, 0, len(rows))
	for _, row := range rows {
		m, mErr := mapMatter(row)
		if mErr != nil {
			return nil, mErr
		}
		out = append(out, m)
	}
	return out, nil
}

func (b *repoBundle) ListMatters(ctx context.Context, scope domain.AuthScope, filter domain.MatterFilter) ([]domain.Matter, error) {
	scope, err := requireScope(scope)
	if err != nil {
		return nil, err
	}
	q := b.r.WithContext(ctx).Model(&matterRow{}).Where("tenant_id = ? AND owner_user_id = ?", scope.TenantID, scope.UserID)
	if filter.Before != "" {
		var mark matterRow
		if err := b.r.WithContext(ctx).Select("id", "created_at").Where("tenant_id = ? AND owner_user_id = ? AND id = ?", scope.TenantID, scope.UserID, filter.Before).First(&mark).Error; err != nil {
			return nil, b.store.classifyErr(err)
		}
		q = q.Where("(created_at,id) < (?,?)", mark.CreatedAt, mark.ID)
	}
	if len(filter.SourceThreads) > 0 {
		q = q.Where("(thread_id IN ? OR origin_thread_id IN ?)", filter.SourceThreads, filter.SourceThreads)
	}
	if filter.SpaceID != "" {
		q = q.Where("space_id = ?", filter.SpaceID)
	}
	if filter.ProjectID != "" {
		q = q.Where("project_id = ?", filter.ProjectID)
	}
	if filter.State != "" {
		q = q.Where("state = ?", string(filter.State))
	}
	var rows []matterRow
	if err := q.Order("created_at DESC, id DESC").Limit(normalizeLimit(filter.Limit)).Find(&rows).Error; err != nil {
		return nil, b.store.classifyErr(err)
	}
	out := make([]domain.Matter, 0, len(rows))
	for _, row := range rows {
		m, err := mapMatter(row)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, nil
}

func (b *repoBundle) FindActiveByDedupKey(ctx context.Context, scope domain.AuthScope, dedupKey string) (domain.Matter, bool, error) {
	if dedupKey == "" {
		return domain.Matter{}, false, nil
	}
	scope, err := requireScope(scope)
	if err != nil {
		return domain.Matter{}, false, err
	}
	var row matterRow
	err = b.r.WithContext(ctx).
		Where("tenant_id = ? AND dedup_key = ? AND state NOT IN ?", scope.TenantID, dedupKey, []string{string(domain.MatterStateDone), string(domain.MatterStateCanceled)}).
		Order("created_at DESC").
		First(&row).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return domain.Matter{}, false, nil
		}
		return domain.Matter{}, false, b.store.classifyErr(err)
	}
	m, err := mapMatter(row)
	if err != nil {
		return domain.Matter{}, false, err
	}
	return m, true, nil
}

func (b *repoBundle) TransitionMatterState(ctx context.Context, scope domain.AuthScope, id string, from, to domain.MatterState, updatedAt time.Time) error {
	return b.updateMatterState(ctx, scope, id, from, to, updatedAt, domain.TransitionMatter)
}

func (b *repoBundle) MoveMatterState(ctx context.Context, scope domain.AuthScope, id string, from, to domain.MatterState, updatedAt time.Time) error {
	return b.updateMatterState(ctx, scope, id, from, to, updatedAt, domain.MoveMatter)
}

func (b *repoBundle) updateMatterState(
	ctx context.Context,
	scope domain.AuthScope,
	id string,
	from, to domain.MatterState,
	updatedAt time.Time,
	validate func(from, to domain.MatterState) error,
) error {
	scope, err := requireScope(scope)
	if err != nil {
		return err
	}
	if err := validate(from, to); err != nil {
		b.metrics.FSMConflicts.WithLabelValues("matter").Inc()
		b.metrics.FSMTransitions.WithLabelValues("matter", string(from), string(to), "invalid").Inc()
		return err
	}
	res := b.w.WithContext(ctx).Model(&matterRow{}).
		Where("tenant_id = ? AND id = ? AND state = ?", scope.TenantID, id, string(from)).
		Updates(map[string]any{
			"state":      string(to),
			"updated_at": updatedAt.UTC().UnixNano(),
		})
	if res.Error != nil {
		return b.store.classifyErr(res.Error)
	}
	if res.RowsAffected == 0 {
		b.metrics.FSMConflicts.WithLabelValues("matter").Inc()
		return fmt.Errorf("matter(%s) state mismatch for %s->%s: %w", id, from, to, domain.ErrConflict)
	}
	b.metrics.FSMTransitions.WithLabelValues("matter", string(from), string(to), "ok").Inc()
	return nil
}

func (b *repoBundle) UpdateContextPack(ctx context.Context, scope domain.AuthScope, id string, pack domain.ContextPack, updatedAt time.Time) error {
	scope, err := requireScope(scope)
	if err != nil {
		return err
	}
	raw, err := marshalJSONString(pack)
	if err != nil {
		return fmt.Errorf("sqlite.update_context_pack.marshal: %w", err)
	}
	res := b.w.WithContext(ctx).Model(&matterRow{}).
		Where("tenant_id = ? AND id = ?", scope.TenantID, id).
		Updates(map[string]any{
			"context_pack_json": raw,
			"updated_at":        updatedAt.UTC().UnixNano(),
		})
	if res.Error != nil {
		return b.store.classifyErr(res.Error)
	}
	if res.RowsAffected == 0 {
		return domain.ErrNotFound
	}
	return nil
}

func (b *repoBundle) AddMatterSpent(ctx context.Context, scope domain.AuthScope, id string, deltaUSD float64, updatedAt time.Time) error {
	if deltaUSD == 0 {
		return nil
	}
	scope, err := requireScope(scope)
	if err != nil {
		return err
	}
	res := b.w.WithContext(ctx).Model(&matterRow{}).
		Where("tenant_id = ? AND id = ?", scope.TenantID, id).
		Updates(map[string]any{
			"spent_usd":  gorm.Expr("spent_usd + ?", deltaUSD),
			"updated_at": updatedAt.UTC().UnixNano(),
		})
	if res.Error != nil {
		return b.store.classifyErr(res.Error)
	}
	if res.RowsAffected == 0 {
		return domain.ErrNotFound
	}
	return nil
}

func (b *repoBundle) UpdateMatterBudget(ctx context.Context, scope domain.AuthScope, id string, maxBudgetUSD float64, updatedAt time.Time) error {
	scope, err := requireScope(scope)
	if err != nil {
		return err
	}
	res := b.w.WithContext(ctx).Model(&matterRow{}).
		Where("tenant_id = ? AND id = ?", scope.TenantID, id).
		Updates(map[string]any{
			"max_budget_usd": maxBudgetUSD,
			"updated_at":     updatedAt.UTC().UnixNano(),
		})
	if res.Error != nil {
		return b.store.classifyErr(res.Error)
	}
	if res.RowsAffected == 0 {
		return domain.ErrNotFound
	}
	return nil
}

func (b *repoBundle) UpdateMatterTitle(ctx context.Context, scope domain.AuthScope, id, title string, updatedAt time.Time) error {
	scope, err := requireScope(scope)
	if err != nil {
		return err
	}
	res := b.w.WithContext(ctx).Model(&matterRow{}).
		Where("tenant_id = ? AND id = ?", scope.TenantID, id).
		Updates(map[string]any{
			"title":      strings.TrimSpace(title),
			"updated_at": updatedAt.UTC().UnixNano(),
		})
	if res.Error != nil {
		return b.store.classifyErr(res.Error)
	}
	if res.RowsAffected == 0 {
		return domain.ErrNotFound
	}
	return nil
}

func mapMatter(row matterRow) (domain.Matter, error) {
	var pack domain.ContextPack
	if err := unmarshalJSONString(row.ContextPackJSON, &pack); err != nil {
		return domain.Matter{}, fmt.Errorf("sqlite.map_matter(%s).unmarshal_pack: %w", row.ID, err)
	}
	var allowedTools []string
	if strings.TrimSpace(row.AllowedToolsJSON) != "" {
		if err := unmarshalJSONString(row.AllowedToolsJSON, &allowedTools); err != nil {
			return domain.Matter{}, fmt.Errorf("sqlite.map_matter(%s).unmarshal_tools: %w", row.ID, err)
		}
	}
	return domain.Matter{
		ID:                     row.ID,
		TenantID:               row.TenantID,
		SpaceID:                row.SpaceID,
		ProjectID:              row.ProjectID,
		ParentMatterID:         row.ParentMatterID,
		RootMatterID:           row.RootMatterID,
		ThreadID:               row.ThreadID,
		OriginThreadID:         row.OriginThreadID,
		OriginTurnID:           row.OriginTurnID,
		OwnerUserID:            row.OwnerUserID,
		Kind:                   domain.MatterKind(row.Kind),
		Mode:                   domain.MatterMode(row.Mode),
		State:                  domain.MatterState(row.State),
		Title:                  row.Title,
		SourceChannel:          row.SourceChannel,
		SourceActor:            row.SourceActor,
		SourceRef:              row.SourceRef,
		DedupKey:               row.DedupKey,
		ContextPack:            pack,
		VisibilityCeiling:      domain.Visibility(row.VisibilityCeiling),
		Audience:               domain.Audience(row.Audience),
		ReadOnlyLocked:         row.ReadOnlyLocked,
		AllowedToolsRestricted: row.AllowedToolsRestricted,
		AllowedTools:           allowedTools,
		MaxBudgetUSD:           row.MaxBudgetUSD,
		SpentUSD:               row.SpentUSD,
		CreatedAt:              time.Unix(0, row.CreatedAt).UTC(),
		UpdatedAt:              time.Unix(0, row.UpdatedAt).UTC(),
	}, nil
}
