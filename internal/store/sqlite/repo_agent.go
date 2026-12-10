package sqlite

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/domain"
)

func (b *repoBundle) CreateAgentProfile(ctx context.Context, scope domain.AuthScope, profile domain.AgentProfile) error {
	scope, err := requireScope(scope)
	if err != nil {
		return err
	}
	if err := domain.ValidateAgentID(profile.ID); err != nil {
		return err
	}
	if profile.Role == "" {
		profile.Role = domain.AgentRoleRouter
	}
	if err := domain.ValidateAgentRole(profile.Role); err != nil {
		return err
	}
	if strings.TrimSpace(profile.Name) == "" {
		return fmt.Errorf("agent name is required: %w", domain.ErrInvalidInput)
	}
	if profile.SpaceID == "" {
		profile.SpaceID = domain.DefaultSpaceID
	}
	owner := profile.OwnerUserID
	if owner == "" {
		owner = scope.UserID
	}
	selectorJSON, err := marshalJSONString(profile.Selector)
	if err != nil {
		return fmt.Errorf("sqlite.create_agent.selector: %w", err)
	}
	tools := profile.AllowedTools
	if tools == nil {
		tools = []string{}
	}
	toolsJSON, err := marshalJSONString(tools)
	if err != nil {
		return fmt.Errorf("sqlite.create_agent.allowed_tools: %w", err)
	}
	now := time.Now().UTC()
	created := profile.CreatedAt
	if created.IsZero() {
		created = now
	}
	updated := profile.UpdatedAt
	if updated.IsZero() {
		updated = created
	}
	return b.store.classifyErr(b.w.WithContext(ctx).Create(&agentProfileRow{
		ID:                     strings.TrimSpace(profile.ID),
		TenantID:               scope.TenantID,
		SpaceID:                strings.TrimSpace(profile.SpaceID),
		OwnerUserID:            owner,
		Name:                   strings.TrimSpace(profile.Name),
		Role:                   string(profile.Role),
		Description:            strings.TrimSpace(profile.Description),
		DefaultHarness:         strings.TrimSpace(profile.DefaultHarness),
		DefaultModel:           strings.TrimSpace(profile.DefaultModel),
		DefaultEffort:          strings.TrimSpace(profile.DefaultEffort),
		DefaultNodeID:          strings.TrimSpace(profile.DefaultNodeID),
		DefaultWorkdir:         strings.TrimSpace(profile.DefaultWorkdir),
		DelegateWorkerID:       strings.TrimSpace(profile.DelegateWorkerID),
		SelectorJSON:           selectorJSON,
		AllowedToolsRestricted: boolToInt(profile.AllowedToolsRestricted),
		AllowedToolsJSON:       toolsJSON,
		ReadOnlyDefault:        boolToInt(profile.ReadOnlyDefault),
		Enabled:                boolToInt(profile.Enabled),
		CreatedAt:              created.UTC().UnixNano(),
		UpdatedAt:              updated.UTC().UnixNano(),
	}).Error)
}

func (b *repoBundle) GetAgentProfile(ctx context.Context, scope domain.AuthScope, id string) (domain.AgentProfile, error) {
	scope, err := requireScope(scope)
	if err != nil {
		return domain.AgentProfile{}, err
	}
	var row agentProfileRow
	if err := b.r.WithContext(ctx).
		Where("tenant_id = ? AND id = ?", scope.TenantID, strings.TrimSpace(id)).
		First(&row).Error; err != nil {
		return domain.AgentProfile{}, b.store.classifyErr(err)
	}
	return mapAgentProfile(row)
}

func (b *repoBundle) ListAgentProfiles(ctx context.Context, scope domain.AuthScope, spaceID string) ([]domain.AgentProfile, error) {
	scope, err := requireScope(scope)
	if err != nil {
		return nil, err
	}
	q := b.r.WithContext(ctx).Model(&agentProfileRow{}).Where("tenant_id = ?", scope.TenantID)
	if clean := strings.TrimSpace(spaceID); clean != "" {
		q = q.Where("space_id = ?", clean)
	}
	var rows []agentProfileRow
	if err := q.Order("created_at ASC, id ASC").Find(&rows).Error; err != nil {
		return nil, b.store.classifyErr(err)
	}
	out := make([]domain.AgentProfile, 0, len(rows))
	for _, row := range rows {
		item, mapErr := mapAgentProfile(row)
		if mapErr != nil {
			return nil, mapErr
		}
		out = append(out, item)
	}
	return out, nil
}

func (b *repoBundle) UpdateAgentProfile(ctx context.Context, scope domain.AuthScope, profile domain.AgentProfile) error {
	scope, err := requireScope(scope)
	if err != nil {
		return err
	}
	if err := domain.ValidateAgentRole(profile.Role); err != nil {
		return err
	}
	if strings.TrimSpace(profile.Name) == "" {
		return fmt.Errorf("agent name is required: %w", domain.ErrInvalidInput)
	}
	selectorJSON, err := marshalJSONString(profile.Selector)
	if err != nil {
		return fmt.Errorf("sqlite.update_agent.selector: %w", err)
	}
	tools := profile.AllowedTools
	if tools == nil {
		tools = []string{}
	}
	toolsJSON, err := marshalJSONString(tools)
	if err != nil {
		return fmt.Errorf("sqlite.update_agent.allowed_tools: %w", err)
	}
	updatedAt := profile.UpdatedAt
	if updatedAt.IsZero() {
		updatedAt = time.Now().UTC()
	}
	res := b.w.WithContext(ctx).Model(&agentProfileRow{}).
		Where("tenant_id = ? AND id = ?", scope.TenantID, strings.TrimSpace(profile.ID)).
		Updates(map[string]any{
			"space_id":                 strings.TrimSpace(profile.SpaceID),
			"name":                     strings.TrimSpace(profile.Name),
			"role":                     string(profile.Role),
			"description":              strings.TrimSpace(profile.Description),
			"default_harness":          strings.TrimSpace(profile.DefaultHarness),
			"default_model":            strings.TrimSpace(profile.DefaultModel),
			"default_effort":           strings.TrimSpace(profile.DefaultEffort),
			"default_node_id":          strings.TrimSpace(profile.DefaultNodeID),
			"default_workdir":          strings.TrimSpace(profile.DefaultWorkdir),
			"delegate_worker_id":       strings.TrimSpace(profile.DelegateWorkerID),
			"selector_json":            selectorJSON,
			"allowed_tools_restricted": boolToInt(profile.AllowedToolsRestricted),
			"allowed_tools_json":       toolsJSON,
			"readonly_default":         boolToInt(profile.ReadOnlyDefault),
			"enabled":                  boolToInt(profile.Enabled),
			"updated_at":               updatedAt.UTC().UnixNano(),
		})
	if res.Error != nil {
		return b.store.classifyErr(res.Error)
	}
	if res.RowsAffected == 0 {
		return domain.ErrNotFound
	}
	return nil
}

func (b *repoBundle) DeleteAgentProfile(ctx context.Context, scope domain.AuthScope, id string) error {
	scope, err := requireScope(scope)
	if err != nil {
		return err
	}
	res := b.w.WithContext(ctx).
		Where("tenant_id = ? AND id = ?", scope.TenantID, strings.TrimSpace(id)).
		Delete(&agentProfileRow{})
	if res.Error != nil {
		return b.store.classifyErr(res.Error)
	}
	if res.RowsAffected == 0 {
		return domain.ErrNotFound
	}
	return nil
}

func mapAgentProfile(row agentProfileRow) (domain.AgentProfile, error) {
	var selector domain.NodeSelector
	if err := unmarshalJSONString(row.SelectorJSON, &selector); err != nil {
		return domain.AgentProfile{}, fmt.Errorf("sqlite.map_agent.selector: %w", err)
	}
	var tools []string
	if err := unmarshalJSONString(row.AllowedToolsJSON, &tools); err != nil {
		return domain.AgentProfile{}, fmt.Errorf("sqlite.map_agent.allowed_tools: %w", err)
	}
	return domain.AgentProfile{
		ID:                     row.ID,
		TenantID:               row.TenantID,
		SpaceID:                row.SpaceID,
		OwnerUserID:            row.OwnerUserID,
		Name:                   row.Name,
		Role:                   domain.AgentRole(row.Role),
		Description:            row.Description,
		DefaultHarness:         row.DefaultHarness,
		DefaultModel:           row.DefaultModel,
		DefaultEffort:          row.DefaultEffort,
		DefaultNodeID:          row.DefaultNodeID,
		DefaultWorkdir:         row.DefaultWorkdir,
		DelegateWorkerID:       row.DelegateWorkerID,
		Selector:               selector,
		AllowedToolsRestricted: row.AllowedToolsRestricted != 0,
		AllowedTools:           tools,
		ReadOnlyDefault:        row.ReadOnlyDefault != 0,
		Enabled:                row.Enabled != 0,
		CreatedAt:              time.Unix(0, row.CreatedAt).UTC(),
		UpdatedAt:              time.Unix(0, row.UpdatedAt).UTC(),
	}, nil
}
