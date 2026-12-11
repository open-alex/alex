package sqlite

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/open-alex/alex/internal/domain"
)

func (b *repoBundle) ListSpaces(ctx context.Context, scope domain.AuthScope) ([]domain.Space, error) {
	scope, err := requireScope(scope)
	if err != nil {
		return nil, err
	}
	var rows []spaceRow
	if err := b.r.WithContext(ctx).
		Where("tenant_id = ?", scope.TenantID).
		Order("is_default DESC, created_at ASC, id ASC").
		Find(&rows).Error; err != nil {
		return nil, b.store.classifyErr(err)
	}
	out := make([]domain.Space, 0, len(rows))
	for _, r := range rows {
		sp, convErr := spaceFromRow(r)
		if convErr != nil {
			return nil, convErr
		}
		out = append(out, sp)
	}
	return out, nil
}

func (b *repoBundle) GetSpace(ctx context.Context, scope domain.AuthScope, id string) (domain.Space, error) {
	scope, err := requireScope(scope)
	if err != nil {
		return domain.Space{}, err
	}
	var row spaceRow
	if err := b.r.WithContext(ctx).
		Where("tenant_id = ? AND id = ?", scope.TenantID, strings.TrimSpace(id)).
		First(&row).Error; err != nil {
		return domain.Space{}, b.store.classifyErr(err)
	}
	return spaceFromRow(row)
}

func (b *repoBundle) GetDefaultSpace(ctx context.Context, scope domain.AuthScope) (domain.Space, bool, error) {
	scope, err := requireScope(scope)
	if err != nil {
		return domain.Space{}, false, err
	}
	var row spaceRow
	err = b.r.WithContext(ctx).
		Where("tenant_id = ? AND is_default = 1", scope.TenantID).
		First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return domain.Space{}, false, nil
	}
	if err != nil {
		return domain.Space{}, false, b.store.classifyErr(err)
	}
	sp, convErr := spaceFromRow(row)
	if convErr != nil {
		return domain.Space{}, false, convErr
	}
	return sp, true, nil
}

func (b *repoBundle) CreateSpace(ctx context.Context, scope domain.AuthScope, s domain.Space) error {
	scope, err := requireScope(scope)
	if err != nil {
		return err
	}
	reqJSON, err := marshalJSONString(s.DefaultRequires)
	if err != nil {
		return fmt.Errorf("sqlite.create_space.marshal: %w", err)
	}
	now := time.Now().UTC().UnixNano()
	created, updated := now, now
	if !s.CreatedAt.IsZero() {
		created = s.CreatedAt.UTC().UnixNano()
	}
	if !s.UpdatedAt.IsZero() {
		updated = s.UpdatedAt.UTC().UnixNano()
	}
	owner := strings.TrimSpace(s.OwnerUserID)
	if owner == "" {
		owner = scope.UserID
	}
	tone := strings.TrimSpace(s.Tone)
	if tone == "" {
		tone = domain.DefaultSpaceTone
	}
	mode := s.NodePolicyMode
	if mode == "" {
		mode = domain.NodePolicyAll
	}
	row := spaceRow{
		ID:                  strings.TrimSpace(s.ID),
		TenantID:            scope.TenantID,
		OwnerUserID:         owner,
		Name:                strings.TrimSpace(s.Name),
		Description:         strings.TrimSpace(s.Description),
		Tone:                tone,
		IsDefault:           s.IsDefault,
		NodePolicyMode:      string(mode),
		LockNodeBoundary:    s.LockNodeBoundary,
		DefaultNodeID:       strings.TrimSpace(s.DefaultNodeID),
		DefaultRequiresJSON: reqJSON,
		CreatedAt:           created,
		UpdatedAt:           updated,
	}
	return b.store.classifyErr(b.w.WithContext(ctx).Create(&row).Error)
}

func (b *repoBundle) UpdateSpace(ctx context.Context, scope domain.AuthScope, s domain.Space) error {
	scope, err := requireScope(scope)
	if err != nil {
		return err
	}
	reqJSON, err := marshalJSONString(s.DefaultRequires)
	if err != nil {
		return fmt.Errorf("sqlite.update_space.marshal: %w", err)
	}
	updated := time.Now().UTC().UnixNano()
	if !s.UpdatedAt.IsZero() {
		updated = s.UpdatedAt.UTC().UnixNano()
	}
	tone := strings.TrimSpace(s.Tone)
	if tone == "" {
		tone = domain.DefaultSpaceTone
	}
	mode := s.NodePolicyMode
	if mode == "" {
		mode = domain.NodePolicyAll
	}
	res := b.w.WithContext(ctx).Model(&spaceRow{}).
		Where("tenant_id = ? AND id = ?", scope.TenantID, strings.TrimSpace(s.ID)).
		Updates(map[string]any{
			"name":                  strings.TrimSpace(s.Name),
			"description":           strings.TrimSpace(s.Description),
			"tone":                  tone,
			"node_policy_mode":      string(mode),
			"lock_node_boundary":    s.LockNodeBoundary,
			"default_node_id":       strings.TrimSpace(s.DefaultNodeID),
			"default_requires_json": reqJSON,
			"updated_at":            updated,
		})
	if res.Error != nil {
		return b.store.classifyErr(res.Error)
	}
	if res.RowsAffected == 0 {
		return domain.ErrNotFound
	}
	return nil
}

func (b *repoBundle) SetDefaultSpace(ctx context.Context, scope domain.AuthScope, spaceID string, updatedAt time.Time) error {
	scope, err := requireScope(scope)
	if err != nil {
		return err
	}
	cleanID := strings.TrimSpace(spaceID)
	ts := updatedAt.UTC().UnixNano()
	if updatedAt.IsZero() {
		ts = time.Now().UTC().UnixNano()
	}
	var count int64
	if err := b.w.WithContext(ctx).Model(&spaceRow{}).
		Where("tenant_id = ? AND id = ?", scope.TenantID, cleanID).
		Count(&count).Error; err != nil {
		return b.store.classifyErr(err)
	}
	if count == 0 {
		return domain.ErrNotFound
	}
	if err := b.w.WithContext(ctx).Model(&spaceRow{}).
		Where("tenant_id = ? AND is_default = 1 AND id <> ?", scope.TenantID, cleanID).
		Updates(map[string]any{"is_default": 0, "updated_at": ts}).Error; err != nil {
		return b.store.classifyErr(err)
	}
	if err := b.w.WithContext(ctx).Model(&spaceRow{}).
		Where("tenant_id = ? AND id = ?", scope.TenantID, cleanID).
		Updates(map[string]any{"is_default": 1, "updated_at": ts}).Error; err != nil {
		return b.store.classifyErr(err)
	}
	return nil
}

func (b *repoBundle) DeleteSpace(ctx context.Context, scope domain.AuthScope, id string) error {
	scope, err := requireScope(scope)
	if err != nil {
		return err
	}
	res := b.w.WithContext(ctx).
		Where("tenant_id = ? AND id = ?", scope.TenantID, strings.TrimSpace(id)).
		Delete(&spaceRow{})
	if res.Error != nil {
		return b.store.classifyErr(res.Error)
	}
	if res.RowsAffected == 0 {
		return domain.ErrNotFound
	}
	return nil
}

func (b *repoBundle) ListSpaceNodeBindings(ctx context.Context, scope domain.AuthScope, spaceID string) ([]string, error) {
	scope, err := requireScope(scope)
	if err != nil {
		return nil, err
	}
	var rows []spaceNodeBindingRow
	if err := b.r.WithContext(ctx).
		Where("tenant_id = ? AND space_id = ?", scope.TenantID, strings.TrimSpace(spaceID)).
		Order("node_id ASC").
		Find(&rows).Error; err != nil {
		return nil, b.store.classifyErr(err)
	}
	out := make([]string, 0, len(rows))
	for _, r := range rows {
		out = append(out, r.NodeID)
	}
	return out, nil
}

func (b *repoBundle) ListAllSpaceNodeBindings(ctx context.Context, scope domain.AuthScope) (map[string][]string, error) {
	scope, err := requireScope(scope)
	if err != nil {
		return nil, err
	}
	var rows []spaceNodeBindingRow
	if err := b.r.WithContext(ctx).
		Where("tenant_id = ?", scope.TenantID).
		Order("space_id ASC, node_id ASC").
		Find(&rows).Error; err != nil {
		return nil, b.store.classifyErr(err)
	}
	out := make(map[string][]string)
	for _, r := range rows {
		out[r.SpaceID] = append(out[r.SpaceID], r.NodeID)
	}
	return out, nil
}

func (b *repoBundle) ReplaceSpaceNodeBindings(ctx context.Context, scope domain.AuthScope, spaceID string, nodeIDs []string, now time.Time) error {
	scope, err := requireScope(scope)
	if err != nil {
		return err
	}
	cleanSpace := strings.TrimSpace(spaceID)
	if err := b.w.WithContext(ctx).
		Where("tenant_id = ? AND space_id = ?", scope.TenantID, cleanSpace).
		Delete(&spaceNodeBindingRow{}).Error; err != nil {
		return b.store.classifyErr(err)
	}
	ts := now.UTC().UnixNano()
	if now.IsZero() {
		ts = time.Now().UTC().UnixNano()
	}
	dedup := make([]string, 0, len(nodeIDs))
	seen := make(map[string]struct{}, len(nodeIDs))
	for _, raw := range nodeIDs {
		nid := strings.TrimSpace(raw)
		if nid == "" {
			continue
		}
		if _, dup := seen[nid]; dup {
			continue
		}
		seen[nid] = struct{}{}
		dedup = append(dedup, nid)
	}
	slices.Sort(dedup)
	for _, nid := range dedup {
		row := spaceNodeBindingRow{
			TenantID:  scope.TenantID,
			SpaceID:   cleanSpace,
			NodeID:    nid,
			CreatedAt: ts,
		}
		if err := b.w.WithContext(ctx).Create(&row).Error; err != nil {
			return b.store.classifyErr(err)
		}
	}
	return nil
}

func (b *repoBundle) ListUserSpaceSubscriptions(ctx context.Context, scope domain.AuthScope) ([]domain.UserSpaceSubscription, error) {
	scope, err := requireScope(scope)
	if err != nil {
		return nil, err
	}
	var rows []userSpaceSubscriptionRow
	if err := b.r.WithContext(ctx).
		Where("tenant_id = ? AND user_id = ?", scope.TenantID, scope.UserID).
		Order("pinned DESC, sort_order ASC, created_at ASC, space_id ASC").
		Find(&rows).Error; err != nil {
		return nil, b.store.classifyErr(err)
	}
	out := make([]domain.UserSpaceSubscription, 0, len(rows))
	for _, r := range rows {
		out = append(out, spaceSubFromRow(r))
	}
	return out, nil
}

func (b *repoBundle) GetUserSpaceSubscription(ctx context.Context, scope domain.AuthScope, spaceID string) (domain.UserSpaceSubscription, bool, error) {
	scope, err := requireScope(scope)
	if err != nil {
		return domain.UserSpaceSubscription{}, false, err
	}
	var row userSpaceSubscriptionRow
	err = b.r.WithContext(ctx).
		Where("tenant_id = ? AND user_id = ? AND space_id = ?", scope.TenantID, scope.UserID, strings.TrimSpace(spaceID)).
		First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return domain.UserSpaceSubscription{}, false, nil
	}
	if err != nil {
		return domain.UserSpaceSubscription{}, false, b.store.classifyErr(err)
	}
	return spaceSubFromRow(row), true, nil
}

func (b *repoBundle) UpsertUserSpaceSubscription(ctx context.Context, scope domain.AuthScope, sub domain.UserSpaceSubscription) error {
	scope, err := requireScope(scope)
	if err != nil {
		return err
	}
	now := time.Now().UTC().UnixNano()
	created, updated := now, now
	if !sub.CreatedAt.IsZero() {
		created = sub.CreatedAt.UTC().UnixNano()
	}
	if !sub.UpdatedAt.IsZero() {
		updated = sub.UpdatedAt.UTC().UnixNano()
	}
	var lastViewed *int64
	if sub.LastViewedAt != nil && !sub.LastViewedAt.IsZero() {
		v := sub.LastViewedAt.UTC().UnixNano()
		lastViewed = &v
	}
	state := sub.State
	if state == "" {
		state = domain.SpaceSubActive
	}
	notifyMode := sub.NotifyMode
	if notifyMode == "" {
		notifyMode = domain.SpaceNotifyDeliverablesOnly
	}
	row := userSpaceSubscriptionRow{
		TenantID:     scope.TenantID,
		UserID:       scope.UserID,
		SpaceID:      strings.TrimSpace(sub.SpaceID),
		State:        string(state),
		Pinned:       sub.Pinned,
		SortOrder:    sub.SortOrder,
		NotifyMode:   string(notifyMode),
		LastViewedAt: lastViewed,
		CreatedAt:    created,
		UpdatedAt:    updated,
	}
	return b.store.classifyErr(b.w.WithContext(ctx).Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "tenant_id"}, {Name: "user_id"}, {Name: "space_id"}},
		DoUpdates: clause.AssignmentColumns([]string{
			"state", "pinned", "sort_order", "notify_mode", "last_viewed_at", "updated_at",
		}),
	}).Create(&row).Error)
}

func (b *repoBundle) GetSpaceUsageCounts(ctx context.Context, scope domain.AuthScope, spaceID string) (domain.SpaceUsageCounts, error) {
	scope, err := requireScope(scope)
	if err != nil {
		return domain.SpaceUsageCounts{}, err
	}
	cleanID := strings.TrimSpace(spaceID)
	var counts domain.SpaceUsageCounts
	if err := b.r.WithContext(ctx).Model(&projectRow{}).
		Where("tenant_id = ? AND space_id = ?", scope.TenantID, cleanID).
		Count(&counts.Projects).Error; err != nil {
		return counts, b.store.classifyErr(err)
	}
	if err := b.r.WithContext(ctx).Model(&repositoryRow{}).
		Where("tenant_id = ? AND space_id = ?", scope.TenantID, cleanID).
		Count(&counts.Repositories).Error; err != nil {
		return counts, b.store.classifyErr(err)
	}
	if err := b.r.WithContext(ctx).Model(&matterRow{}).
		Where("tenant_id = ? AND space_id = ? AND state NOT IN (?, ?)",
			scope.TenantID, cleanID, string(domain.MatterStateDone), string(domain.MatterStateCanceled)).
		Count(&counts.ActiveMatters).Error; err != nil {
		return counts, b.store.classifyErr(err)
	}
	if err := b.r.WithContext(ctx).Table("threads").
		Where("tenant_id = ? AND space_id = ? AND state <> ?", scope.TenantID, cleanID, string(domain.ThreadStateArchived)).
		Count(&counts.OpenThreads).Error; err != nil {
		return counts, b.store.classifyErr(err)
	}
	var agentIDs []string
	if err := b.r.WithContext(ctx).Table("agent_profiles").
		Where("tenant_id = ? AND space_id = ?", scope.TenantID, cleanID).
		Pluck("id", &agentIDs).Error; err != nil {
		return counts, b.store.classifyErr(err)
	}
	counts.Agents = int64(len(agentIDs))
	agentSet := make(map[string]struct{}, len(agentIDs))
	for _, aid := range agentIDs {
		agentSet[aid] = struct{}{}
	}
	var channels []struct {
		AgentID    string `gorm:"column:agent_id"`
		ConfigJSON string `gorm:"column:config_json"`
	}
	if err := b.r.WithContext(ctx).Table("channel_instances").
		Select("agent_id, config_json").
		Where("tenant_id = ?", scope.TenantID).
		Find(&channels).Error; err != nil {
		return counts, b.store.classifyErr(err)
	}
	for _, ch := range channels {
		if ch.AgentID != "" {
			if _, ok := agentSet[strings.TrimSpace(ch.AgentID)]; ok {
				counts.ChannelInstances++
				continue
			}
		}
		raw := ch.ConfigJSON
		if strings.TrimSpace(raw) == "" {
			continue
		}
		var cfg map[string]any
		if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
			continue
		}
		if ds, ok := cfg["default_space_id"].(string); ok && strings.TrimSpace(ds) == cleanID {
			counts.ChannelInstances++
			continue
		}
		if aid, ok := cfg["agent_id"].(string); ok && aid != "" {
			if _, matched := agentSet[strings.TrimSpace(aid)]; matched {
				counts.ChannelInstances++
				continue
			}
		}
		if aid, ok := cfg["default_agent_id"].(string); ok && aid != "" {
			if _, matched := agentSet[strings.TrimSpace(aid)]; matched {
				counts.ChannelInstances++
			}
		}
	}
	return counts, nil
}

func spaceFromRow(r spaceRow) (domain.Space, error) {
	req := make(map[string]string)
	if strings.TrimSpace(r.DefaultRequiresJSON) != "" && strings.TrimSpace(r.DefaultRequiresJSON) != "null" {
		if err := json.Unmarshal([]byte(r.DefaultRequiresJSON), &req); err != nil {
			return domain.Space{}, fmt.Errorf("sqlite.space.unmarshal_requires %q: %w", r.ID, err)
		}
	}
	tone := r.Tone
	if tone == "" {
		tone = domain.DefaultSpaceTone
	}
	mode := domain.NodePolicyMode(r.NodePolicyMode)
	if mode == "" {
		mode = domain.NodePolicyAll
	}
	return domain.Space{
		ID:               r.ID,
		TenantID:         r.TenantID,
		OwnerUserID:      r.OwnerUserID,
		Name:             r.Name,
		Description:      r.Description,
		Tone:             tone,
		IsDefault:        r.IsDefault,
		NodePolicyMode:   mode,
		LockNodeBoundary: r.LockNodeBoundary,
		DefaultNodeID:    r.DefaultNodeID,
		DefaultRequires:  req,
		CreatedAt:        time.Unix(0, r.CreatedAt).UTC(),
		UpdatedAt:        time.Unix(0, r.UpdatedAt).UTC(),
	}, nil
}

func spaceSubFromRow(r userSpaceSubscriptionRow) domain.UserSpaceSubscription {
	var lastViewed *time.Time
	if r.LastViewedAt != nil {
		t := time.Unix(0, *r.LastViewedAt).UTC()
		lastViewed = &t
	}
	return domain.UserSpaceSubscription{
		TenantID:     r.TenantID,
		UserID:       r.UserID,
		SpaceID:      r.SpaceID,
		State:        domain.SpaceSubscriptionState(r.State),
		Pinned:       r.Pinned,
		SortOrder:    r.SortOrder,
		NotifyMode:   domain.SpaceNotifyMode(r.NotifyMode),
		LastViewedAt: lastViewed,
		CreatedAt:    time.Unix(0, r.CreatedAt).UTC(),
		UpdatedAt:    time.Unix(0, r.UpdatedAt).UTC(),
	}
}
