package sqlite

import (
	"context"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/domain"
)

func (b *repoBundle) CreateChannelInstance(ctx context.Context, inst domain.ChannelInstance) error {
	scope, err := requireScope(domain.AuthScope{TenantID: inst.TenantID, UserID: inst.OwnerUserID})
	if err != nil {
		return err
	}
	if inst.ID == "" {
		inst.ID = domain.NewID()
	}
	now := inst.CreatedAt
	if now.IsZero() {
		now = time.Now().UTC()
	}
	updated := inst.UpdatedAt
	if updated.IsZero() {
		updated = now
	}
	mode := string(inst.Mode)
	if mode == "" {
		mode = string(domain.ChannelModeManaged)
	}
	status := string(inst.Status)
	if status == "" {
		status = string(domain.ChannelStatusStopped)
	}
	cfgJSON := strings.TrimSpace(string(inst.ConfigJSON))
	if cfgJSON == "" {
		cfgJSON = "{}"
	}
	enabled := 0
	if inst.Enabled {
		enabled = 1
	}
	return b.store.classifyErr(b.w.WithContext(ctx).Create(&channelInstanceRow{
		ID:              inst.ID,
		TenantID:        scope.TenantID,
		OwnerUserID:     scope.UserID,
		PluginID:        strings.TrimSpace(inst.PluginID),
		InstanceKey:     strings.TrimSpace(inst.InstanceKey),
		DisplayName:     strings.TrimSpace(inst.DisplayName),
		AgentID:         strings.TrimSpace(inst.AgentID),
		Mode:            mode,
		Enabled:         enabled,
		ConfigJSON:      cfgJSON,
		HubTokenID:      strings.TrimSpace(inst.HubTokenID),
		Status:          status,
		LastError:       inst.LastError,
		LastHeartbeatAt: int64PtrFromTime(inst.LastHeartbeatAt),
		CreatedAt:       now.UTC().UnixNano(),
		UpdatedAt:       updated.UTC().UnixNano(),
	}).Error)
}

func (b *repoBundle) GetChannelInstance(ctx context.Context, scope domain.AuthScope, id string) (domain.ChannelInstance, error) {
	scope, err := requireScope(scope)
	if err != nil {
		return domain.ChannelInstance{}, err
	}
	var row channelInstanceRow
	if err := b.r.WithContext(ctx).
		Where("tenant_id = ? AND id = ?", scope.TenantID, id).
		First(&row).Error; err != nil {
		return domain.ChannelInstance{}, b.store.classifyErr(err)
	}
	return channelInstanceFromRow(row), nil
}

func (b *repoBundle) GetChannelInstanceByKey(ctx context.Context, scope domain.AuthScope, pluginID, instanceKey string) (domain.ChannelInstance, error) {
	scope, err := requireScope(scope)
	if err != nil {
		return domain.ChannelInstance{}, err
	}
	var row channelInstanceRow
	if err := b.r.WithContext(ctx).
		Where("tenant_id = ? AND plugin_id = ? AND instance_key = ?", scope.TenantID, pluginID, instanceKey).
		First(&row).Error; err != nil {
		return domain.ChannelInstance{}, b.store.classifyErr(err)
	}
	return channelInstanceFromRow(row), nil
}

func (b *repoBundle) ListChannelInstances(ctx context.Context, scope domain.AuthScope) ([]domain.ChannelInstance, error) {
	scope, err := requireScope(scope)
	if err != nil {
		return nil, err
	}
	var rows []channelInstanceRow
	if err := b.r.WithContext(ctx).
		Where("tenant_id = ?", scope.TenantID).
		Order("created_at ASC, id ASC").
		Find(&rows).Error; err != nil {
		return nil, b.store.classifyErr(err)
	}
	out := make([]domain.ChannelInstance, 0, len(rows))
	for _, row := range rows {
		out = append(out, channelInstanceFromRow(row))
	}
	return out, nil
}

func (b *repoBundle) UpdateChannelInstance(ctx context.Context, scope domain.AuthScope, inst domain.ChannelInstance) error {
	scope, err := requireScope(scope)
	if err != nil {
		return err
	}
	updated := inst.UpdatedAt
	if updated.IsZero() {
		updated = time.Now().UTC()
	}
	cfgJSON := strings.TrimSpace(string(inst.ConfigJSON))
	if cfgJSON == "" {
		cfgJSON = "{}"
	}
	enabled := 0
	if inst.Enabled {
		enabled = 1
	}
	res := b.w.WithContext(ctx).Model(&channelInstanceRow{}).
		Where("tenant_id = ? AND id = ?", scope.TenantID, inst.ID).
		Updates(map[string]any{
			"display_name": strings.TrimSpace(inst.DisplayName),
			"agent_id":     strings.TrimSpace(inst.AgentID),
			"mode":         string(inst.Mode),
			"enabled":      enabled,
			"config_json":  cfgJSON,
			"hub_token_id": strings.TrimSpace(inst.HubTokenID),
			"updated_at":   updated.UTC().UnixNano(),
		})
	if res.Error != nil {
		return b.store.classifyErr(res.Error)
	}
	if res.RowsAffected == 0 {
		return domain.ErrNotFound
	}
	return nil
}

func (b *repoBundle) UpdateChannelRuntimeState(ctx context.Context, scope domain.AuthScope, id string, status domain.ChannelStatus, lastErr string, heartbeatAt *time.Time) error {
	scope, err := requireScope(scope)
	if err != nil {
		return err
	}
	fields := map[string]any{
		"status":     string(status),
		"last_error": lastErr,
		"updated_at": time.Now().UTC().UnixNano(),
	}
	if heartbeatAt != nil {
		fields["last_heartbeat_at"] = heartbeatAt.UTC().UnixNano()
	}
	res := b.w.WithContext(ctx).Model(&channelInstanceRow{}).
		Where("tenant_id = ? AND id = ?", scope.TenantID, id).
		Updates(fields)
	if res.Error != nil {
		return b.store.classifyErr(res.Error)
	}
	if res.RowsAffected == 0 {
		return domain.ErrNotFound
	}
	return nil
}

func (b *repoBundle) DeleteChannelInstance(ctx context.Context, scope domain.AuthScope, id string) error {
	scope, err := requireScope(scope)
	if err != nil {
		return err
	}
	res := b.w.WithContext(ctx).
		Where("tenant_id = ? AND id = ?", scope.TenantID, id).
		Delete(&channelInstanceRow{})
	if res.Error != nil {
		return b.store.classifyErr(res.Error)
	}
	if res.RowsAffected == 0 {
		return domain.ErrNotFound
	}
	return nil
}

func channelInstanceFromRow(row channelInstanceRow) domain.ChannelInstance {
	return domain.ChannelInstance{
		ID:              row.ID,
		TenantID:        row.TenantID,
		OwnerUserID:     row.OwnerUserID,
		PluginID:        row.PluginID,
		InstanceKey:     row.InstanceKey,
		DisplayName:     row.DisplayName,
		AgentID:         row.AgentID,
		Mode:            domain.ChannelMode(row.Mode),
		Enabled:         row.Enabled != 0,
		ConfigJSON:      []byte(row.ConfigJSON),
		HubTokenID:      row.HubTokenID,
		Status:          domain.ChannelStatus(row.Status),
		LastError:       row.LastError,
		LastHeartbeatAt: timePtrFromInt64Ptr(row.LastHeartbeatAt),
		CreatedAt:       time.Unix(0, row.CreatedAt).UTC(),
		UpdatedAt:       time.Unix(0, row.UpdatedAt).UTC(),
	}
}
