package sqlite

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/domain"
)

func (b *repoBundle) CreateChannelMask(ctx context.Context, scope domain.AuthScope, mask domain.ChannelMask) error {
	scope, err := requireScope(scope)
	if err != nil {
		return err
	}
	if err := domain.ValidateMaskID(mask.ID); err != nil {
		return err
	}
	name := strings.TrimSpace(mask.DisplayName)
	if name == "" {
		return fmt.Errorf("mask display_name is required: %w", domain.ErrInvalidInput)
	}
	vis := mask.Visibility
	if vis == "" {
		vis = domain.VisibilityPrivate
	}
	if err := domain.ValidateMaskVisibility(vis); err != nil {
		return err
	}
	owner := strings.TrimSpace(mask.OwnerUserID)
	if owner == "" {
		owner = scope.UserID
	}
	tools := domain.NormalizeMaskTools(mask.AllowedTools)
	toolsJSON, err := marshalJSONString(tools)
	if err != nil {
		return fmt.Errorf("sqlite.create_mask.allowed_tools: %w", err)
	}
	restricted := mask.AllowedToolsRestricted || len(tools) > 0
	now := time.Now().UTC()
	created := mask.CreatedAt
	if created.IsZero() {
		created = now
	}
	updated := mask.UpdatedAt
	if updated.IsZero() {
		updated = created
	}
	return b.store.classifyErr(b.w.WithContext(ctx).Create(&channelMaskRow{
		ID:                     strings.TrimSpace(mask.ID),
		TenantID:               scope.TenantID,
		OwnerUserID:            owner,
		DisplayName:            name,
		Description:            strings.TrimSpace(mask.Description),
		Visibility:             string(vis),
		ReadOnlyDefault:        boolToInt(mask.ReadOnlyDefault),
		AllowedToolsRestricted: boolToInt(restricted),
		AllowedToolsJSON:       toolsJSON,
		DefaultSpaceID:         strings.TrimSpace(mask.DefaultSpaceID),
		DefaultCapabilityID:    strings.TrimSpace(mask.DefaultCapabilityID),
		PassRulesToSteps:       boolToInt(mask.PassRulesToSteps),
		Enabled:                boolToInt(mask.Enabled),
		CreatedAt:              created.UTC().UnixNano(),
		UpdatedAt:              updated.UTC().UnixNano(),
	}).Error)
}

func (b *repoBundle) GetChannelMask(ctx context.Context, scope domain.AuthScope, id string) (domain.ChannelMask, error) {
	scope, err := requireScope(scope)
	if err != nil {
		return domain.ChannelMask{}, err
	}
	var row channelMaskRow
	if err := b.r.WithContext(ctx).
		Where("tenant_id = ? AND id = ?", scope.TenantID, strings.TrimSpace(id)).
		First(&row).Error; err != nil {
		return domain.ChannelMask{}, b.store.classifyErr(err)
	}
	return mapChannelMask(row)
}

func (b *repoBundle) ListChannelMasks(ctx context.Context, scope domain.AuthScope) ([]domain.ChannelMask, error) {
	scope, err := requireScope(scope)
	if err != nil {
		return nil, err
	}
	var rows []channelMaskRow
	if err := b.r.WithContext(ctx).
		Where("tenant_id = ?", scope.TenantID).
		Order("created_at ASC, id ASC").
		Find(&rows).Error; err != nil {
		return nil, b.store.classifyErr(err)
	}
	out := make([]domain.ChannelMask, 0, len(rows))
	for _, row := range rows {
		item, mapErr := mapChannelMask(row)
		if mapErr != nil {
			return nil, mapErr
		}
		out = append(out, item)
	}
	return out, nil
}

func (b *repoBundle) UpdateChannelMask(ctx context.Context, scope domain.AuthScope, mask domain.ChannelMask) error {
	scope, err := requireScope(scope)
	if err != nil {
		return err
	}
	name := strings.TrimSpace(mask.DisplayName)
	if name == "" {
		return fmt.Errorf("mask display_name is required: %w", domain.ErrInvalidInput)
	}
	vis := mask.Visibility
	if vis == "" {
		vis = domain.VisibilityPrivate
	}
	if err := domain.ValidateMaskVisibility(vis); err != nil {
		return err
	}
	tools := domain.NormalizeMaskTools(mask.AllowedTools)
	toolsJSON, err := marshalJSONString(tools)
	if err != nil {
		return fmt.Errorf("sqlite.update_mask.allowed_tools: %w", err)
	}
	updatedAt := mask.UpdatedAt
	if updatedAt.IsZero() {
		updatedAt = time.Now().UTC()
	}
	res := b.w.WithContext(ctx).Model(&channelMaskRow{}).
		Where("tenant_id = ? AND id = ?", scope.TenantID, strings.TrimSpace(mask.ID)).
		Updates(map[string]any{
			"display_name":             name,
			"description":              strings.TrimSpace(mask.Description),
			"visibility":               string(vis),
			"readonly_default":         boolToInt(mask.ReadOnlyDefault),
			"allowed_tools_restricted": boolToInt(mask.AllowedToolsRestricted),
			"allowed_tools_json":       toolsJSON,
			"default_space_id":         strings.TrimSpace(mask.DefaultSpaceID),
			"default_capability_id":    strings.TrimSpace(mask.DefaultCapabilityID),
			"pass_rules_to_steps":      boolToInt(mask.PassRulesToSteps),
			"enabled":                  boolToInt(mask.Enabled),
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

func (b *repoBundle) DeleteChannelMask(ctx context.Context, scope domain.AuthScope, id string) error {
	scope, err := requireScope(scope)
	if err != nil {
		return err
	}
	clean := strings.TrimSpace(id)
	// Clear references on channel instances and per-chat bindings atomically alongside delete.
	if err := b.w.WithContext(ctx).Model(&channelInstanceRow{}).
		Where("tenant_id = ? AND mask_id = ?", scope.TenantID, clean).
		Update("mask_id", "").Error; err != nil {
		return b.store.classifyErr(err)
	}
	if err := b.w.WithContext(ctx).Model(&channelBindingRow{}).
		Where("tenant_id = ? AND mask_id_override = ?", scope.TenantID, clean).
		Update("mask_id_override", "").Error; err != nil {
		return b.store.classifyErr(err)
	}
	res := b.w.WithContext(ctx).
		Where("tenant_id = ? AND id = ?", scope.TenantID, clean).
		Delete(&channelMaskRow{})
	if res.Error != nil {
		return b.store.classifyErr(res.Error)
	}
	if res.RowsAffected == 0 {
		return domain.ErrNotFound
	}
	return nil
}

func mapChannelMask(row channelMaskRow) (domain.ChannelMask, error) {
	var tools []string
	if strings.TrimSpace(row.AllowedToolsJSON) != "" {
		if err := unmarshalJSONString(row.AllowedToolsJSON, &tools); err != nil {
			return domain.ChannelMask{}, fmt.Errorf("sqlite.map_mask.allowed_tools: %w", err)
		}
	}
	vis := domain.Visibility(row.Visibility)
	if vis == "" {
		vis = domain.VisibilityPrivate
	}
	return domain.ChannelMask{
		ID:                     row.ID,
		TenantID:               row.TenantID,
		OwnerUserID:            row.OwnerUserID,
		DisplayName:            row.DisplayName,
		Description:            row.Description,
		Visibility:             vis,
		ReadOnlyDefault:        row.ReadOnlyDefault != 0,
		AllowedToolsRestricted: row.AllowedToolsRestricted != 0,
		AllowedTools:           domain.NormalizeMaskTools(tools),
		DefaultSpaceID:         row.DefaultSpaceID,
		DefaultCapabilityID:    row.DefaultCapabilityID,
		PassRulesToSteps:       row.PassRulesToSteps != 0,
		Enabled:                row.Enabled != 0,
		CreatedAt:              time.Unix(0, row.CreatedAt).UTC(),
		UpdatedAt:              time.Unix(0, row.UpdatedAt).UTC(),
	}, nil
}
