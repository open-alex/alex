package sqlite

import (
	"context"
	"encoding/json/v2"
	"fmt"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/domain"
)

func (b *repoBundle) ListCapabilityProfiles(ctx context.Context, scope domain.AuthScope) ([]domain.CapabilityProfile, error) {
	scope, err := requireScope(scope)
	if err != nil {
		return nil, err
	}
	var rows []capabilityProfileRow
	if err := b.r.WithContext(ctx).
		Where("tenant_id = ?", scope.TenantID).
		Order("priority ASC, id ASC").
		Find(&rows).Error; err != nil {
		return nil, b.store.classifyErr(err)
	}
	out := make([]domain.CapabilityProfile, 0, len(rows))
	for _, r := range rows {
		out = append(out, capabilityFromRow(r))
	}
	return out, nil
}

func (b *repoBundle) GetCapabilityProfile(ctx context.Context, scope domain.AuthScope, id string) (domain.CapabilityProfile, error) {
	scope, err := requireScope(scope)
	if err != nil {
		return domain.CapabilityProfile{}, err
	}
	var row capabilityProfileRow
	if err := b.r.WithContext(ctx).
		Where("tenant_id = ? AND id = ?", scope.TenantID, strings.TrimSpace(id)).
		First(&row).Error; err != nil {
		return domain.CapabilityProfile{}, b.store.classifyErr(err)
	}
	return capabilityFromRow(row), nil
}

func (b *repoBundle) CreateCapabilityProfile(ctx context.Context, scope domain.AuthScope, p domain.CapabilityProfile) error {
	scope, err := requireScope(scope)
	if err != nil {
		return err
	}
	tags := domain.NormalizeCapabilityTags(p.Tags)
	tagsJSON, err := marshalJSONString(tags)
	if err != nil {
		return fmt.Errorf("sqlite.create_capability.tags: %w", err)
	}
	fbs := p.FallbackIDs
	if fbs == nil {
		fbs = []string{}
	}
	fbJSON, err := marshalJSONString(fbs)
	if err != nil {
		return fmt.Errorf("sqlite.create_capability.fallbacks: %w", err)
	}
	now := time.Now().UTC().UnixNano()
	created, updated := now, now
	if !p.CreatedAt.IsZero() {
		created = p.CreatedAt.UTC().UnixNano()
	}
	if !p.UpdatedAt.IsZero() {
		updated = p.UpdatedAt.UTC().UnixNano()
	}
	if p.IsDefault {
		if err := b.w.WithContext(ctx).Model(&capabilityProfileRow{}).
			Where("tenant_id = ? AND is_default = 1", scope.TenantID).
			Updates(map[string]any{"is_default": false, "updated_at": updated}).Error; err != nil {
			return b.store.classifyErr(err)
		}
	}
	row := capabilityProfileRow{
		ID:                strings.TrimSpace(p.ID),
		TenantID:          scope.TenantID,
		Name:              strings.TrimSpace(p.Name),
		NodeID:            strings.TrimSpace(p.NodeID),
		HarnessInstanceID: strings.TrimSpace(p.HarnessInstanceID),
		Model:             strings.TrimSpace(p.Model),
		ReasoningEffort:   strings.TrimSpace(p.ReasoningEffort),
		TagsJSON:          tagsJSON,
		WhenToUse:         strings.TrimSpace(p.WhenToUse),
		CostTier:          p.CostTier,
		SpeedTier:         p.SpeedTier,
		SupportsVision:    p.SupportsVision,
		FallbackIDsJSON:   fbJSON,
		Priority:          p.Priority,
		IsDefault:         p.IsDefault,
		Enabled:           p.Enabled,
		CreatedAt:         created,
		UpdatedAt:         updated,
	}
	return b.store.classifyErr(b.w.WithContext(ctx).Create(&row).Error)
}

func (b *repoBundle) UpdateCapabilityProfile(ctx context.Context, scope domain.AuthScope, p domain.CapabilityProfile) error {
	scope, err := requireScope(scope)
	if err != nil {
		return err
	}
	cleanID := strings.TrimSpace(p.ID)
	tagsJSON, err := marshalJSONString(domain.NormalizeCapabilityTags(p.Tags))
	if err != nil {
		return fmt.Errorf("sqlite.update_capability.tags: %w", err)
	}
	fbs := p.FallbackIDs
	if fbs == nil {
		fbs = []string{}
	}
	fbJSON, err := marshalJSONString(fbs)
	if err != nil {
		return fmt.Errorf("sqlite.update_capability.fallbacks: %w", err)
	}
	updated := time.Now().UTC().UnixNano()
	if !p.UpdatedAt.IsZero() {
		updated = p.UpdatedAt.UTC().UnixNano()
	}
	if p.IsDefault {
		if err := b.w.WithContext(ctx).Model(&capabilityProfileRow{}).
			Where("tenant_id = ? AND is_default = 1 AND id <> ?", scope.TenantID, cleanID).
			Updates(map[string]any{"is_default": false, "updated_at": updated}).Error; err != nil {
			return b.store.classifyErr(err)
		}
	}
	res := b.w.WithContext(ctx).Model(&capabilityProfileRow{}).
		Where("tenant_id = ? AND id = ?", scope.TenantID, cleanID).
		Updates(map[string]any{
			"name":                strings.TrimSpace(p.Name),
			"node_id":             strings.TrimSpace(p.NodeID),
			"harness_instance_id": strings.TrimSpace(p.HarnessInstanceID),
			"model":               strings.TrimSpace(p.Model),
			"reasoning_effort":    strings.TrimSpace(p.ReasoningEffort),
			"tags_json":           tagsJSON,
			"when_to_use":         strings.TrimSpace(p.WhenToUse),
			"cost_tier":           p.CostTier,
			"speed_tier":          p.SpeedTier,
			"supports_vision":     p.SupportsVision,
			"fallback_ids_json":   fbJSON,
			"priority":            p.Priority,
			"is_default":          p.IsDefault,
			"enabled":             p.Enabled,
			"updated_at":          updated,
		})
	if res.Error != nil {
		return b.store.classifyErr(res.Error)
	}
	if res.RowsAffected == 0 {
		return domain.ErrNotFound
	}
	return nil
}

func (b *repoBundle) DeleteCapabilityProfile(ctx context.Context, scope domain.AuthScope, id string) error {
	scope, err := requireScope(scope)
	if err != nil {
		return err
	}
	res := b.w.WithContext(ctx).
		Where("tenant_id = ? AND id = ?", scope.TenantID, strings.TrimSpace(id)).
		Delete(&capabilityProfileRow{})
	if res.Error != nil {
		return b.store.classifyErr(res.Error)
	}
	if res.RowsAffected == 0 {
		return domain.ErrNotFound
	}
	return nil
}

func capabilityFromRow(r capabilityProfileRow) domain.CapabilityProfile {
	var tags []string
	if err := json.Unmarshal([]byte(r.TagsJSON), &tags); err != nil {
		tags = nil
	}
	var fbs []string
	if err := json.Unmarshal([]byte(r.FallbackIDsJSON), &fbs); err != nil {
		fbs = nil
	}
	if tags == nil {
		tags = []string{}
	}
	if fbs == nil {
		fbs = []string{}
	}
	return domain.CapabilityProfile{
		ID:                r.ID,
		TenantID:          r.TenantID,
		Name:              r.Name,
		NodeID:            r.NodeID,
		HarnessInstanceID: r.HarnessInstanceID,
		Model:             r.Model,
		ReasoningEffort:   r.ReasoningEffort,
		Tags:              tags,
		WhenToUse:         r.WhenToUse,
		CostTier:          r.CostTier,
		SpeedTier:         r.SpeedTier,
		SupportsVision:    r.SupportsVision,
		FallbackIDs:       fbs,
		Priority:          r.Priority,
		IsDefault:         r.IsDefault,
		Enabled:           r.Enabled,
		CreatedAt:         time.Unix(0, r.CreatedAt).UTC(),
		UpdatedAt:         time.Unix(0, r.UpdatedAt).UTC(),
	}
}
