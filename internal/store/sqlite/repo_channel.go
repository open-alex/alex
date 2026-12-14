package sqlite

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"gorm.io/gorm"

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
	wlJSON := strings.TrimSpace(string(inst.AssistantWhitelistJSON))
	if wlJSON == "" {
		wlJSON = "{}"
	}
	enabled := 0
	if inst.Enabled {
		enabled = 1
	}
	ownerExt := strings.TrimSpace(inst.OwnerExternalID)
	isSysDefault := 0
	if inst.IsSystemDefault {
		if ownerExt == "" {
			return fmt.Errorf("unpaired channel instance cannot be set as system default: %w", domain.ErrInvalidInput)
		}
		isSysDefault = 1
	}
	riskAccepted := 0
	if inst.AssistantRiskAccepted {
		riskAccepted = 1
	}
	accessPolicy := domain.NormalizeChannelAccessPolicy(inst.AccessPolicy)
	execMode := domain.NormalizeAssistantExecMode(inst.AssistantExecMode)
	row := &channelInstanceRow{
		ID:                     inst.ID,
		TenantID:               scope.TenantID,
		OwnerUserID:            scope.UserID,
		PluginID:               strings.TrimSpace(inst.PluginID),
		InstanceKey:            strings.TrimSpace(inst.InstanceKey),
		DisplayName:            strings.TrimSpace(inst.DisplayName),
		MaskID:                 strings.TrimSpace(inst.MaskID),
		Mode:                   mode,
		Enabled:                enabled,
		IsSystemDefault:        isSysDefault,
		OwnerExternalID:        ownerExt,
		AccessPolicy:           string(accessPolicy),
		NonOwnerReplyText:      strings.TrimSpace(inst.NonOwnerReplyText),
		AssistantMaskID:        strings.TrimSpace(inst.AssistantMaskID),
		AssistantExecMode:      string(execMode),
		AssistantRiskAccepted:  riskAccepted,
		AssistantWhitelistJSON: wlJSON,
		ConfigJSON:             cfgJSON,
		HubTokenID:             strings.TrimSpace(inst.HubTokenID),
		Status:                 status,
		LastError:              inst.LastError,
		LastHeartbeatAt:        int64PtrFromTime(inst.LastHeartbeatAt),
		CreatedAt:              now.UTC().UnixNano(),
		UpdatedAt:              updated.UTC().UnixNano(),
	}
	if isSysDefault == 1 {
		return b.store.classifyErr(b.w.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			if err := tx.Model(&channelInstanceRow{}).
				Where("tenant_id = ? AND owner_user_id = ? AND is_system_default = 1", scope.TenantID, scope.UserID).
				Updates(map[string]any{"is_system_default": 0, "updated_at": updated.UTC().UnixNano()}).Error; err != nil {
				return err
			}
			return tx.Create(row).Error
		}))
	}
	return b.store.classifyErr(b.w.WithContext(ctx).Create(row).Error)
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

func (b *repoBundle) GetChannelInstanceByHubTokenID(ctx context.Context, scope domain.AuthScope, hubTokenID string) (domain.ChannelInstance, error) {
	scope, err := requireScope(scope)
	if err != nil {
		return domain.ChannelInstance{}, err
	}
	cleanTok := strings.TrimSpace(hubTokenID)
	if cleanTok == "" {
		return domain.ChannelInstance{}, domain.ErrNotFound
	}
	var row channelInstanceRow
	if err := b.r.WithContext(ctx).
		Where("tenant_id = ? AND hub_token_id = ? AND hub_token_id <> ''", scope.TenantID, cleanTok).
		First(&row).Error; err != nil {
		return domain.ChannelInstance{}, b.store.classifyErr(err)
	}
	return channelInstanceFromRow(row), nil
}

func (b *repoBundle) GetSystemDefaultChannelInstance(ctx context.Context, scope domain.AuthScope) (domain.ChannelInstance, bool, error) {
	scope, err := requireScope(scope)
	if err != nil {
		return domain.ChannelInstance{}, false, err
	}
	var row channelInstanceRow
	if err := b.r.WithContext(ctx).
		Where("tenant_id = ? AND owner_user_id = ? AND is_system_default = 1", scope.TenantID, scope.UserID).
		First(&row).Error; err != nil {
		classified := b.store.classifyErr(err)
		if errors.Is(classified, domain.ErrNotFound) {
			return domain.ChannelInstance{}, false, nil
		}
		return domain.ChannelInstance{}, false, classified
	}
	return channelInstanceFromRow(row), true, nil
}

func (b *repoBundle) SetSystemDefaultChannelInstance(ctx context.Context, scope domain.AuthScope, instanceID string, updatedAt time.Time) error {
	scope, err := requireScope(scope)
	if err != nil {
		return err
	}
	if updatedAt.IsZero() {
		updatedAt = time.Now().UTC()
	}
	ts := updatedAt.UTC().UnixNano()
	cleanID := strings.TrimSpace(instanceID)
	return b.store.classifyErr(b.w.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if cleanID != "" {
			var target channelInstanceRow
			if err := tx.Where("tenant_id = ? AND owner_user_id = ? AND id = ?", scope.TenantID, scope.UserID, cleanID).
				First(&target).Error; err != nil {
				return err
			}
			if strings.TrimSpace(target.OwnerExternalID) == "" {
				return fmt.Errorf("unpaired channel instance cannot be set as system default: %w", domain.ErrInvalidInput)
			}
		}
		if err := tx.Model(&channelInstanceRow{}).
			Where("tenant_id = ? AND owner_user_id = ? AND is_system_default = 1", scope.TenantID, scope.UserID).
			Updates(map[string]any{"is_system_default": 0, "updated_at": ts}).Error; err != nil {
			return err
		}
		if cleanID == "" {
			return nil
		}
		res := tx.Model(&channelInstanceRow{}).
			Where("tenant_id = ? AND owner_user_id = ? AND id = ?", scope.TenantID, scope.UserID, cleanID).
			Updates(map[string]any{"is_system_default": 1, "updated_at": ts})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return domain.ErrNotFound
		}
		return nil
	}))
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
	ts := updated.UTC().UnixNano()
	cfgJSON := strings.TrimSpace(string(inst.ConfigJSON))
	if cfgJSON == "" {
		cfgJSON = "{}"
	}
	wlJSON := strings.TrimSpace(string(inst.AssistantWhitelistJSON))
	if wlJSON == "" {
		wlJSON = "{}"
	}
	enabled := 0
	if inst.Enabled {
		enabled = 1
	}
	ownerExt := strings.TrimSpace(inst.OwnerExternalID)
	isSysDefault := 0
	if inst.IsSystemDefault {
		if ownerExt == "" {
			return fmt.Errorf("unpaired channel instance cannot be set as system default: %w", domain.ErrInvalidInput)
		}
		isSysDefault = 1
	}
	riskAccepted := 0
	if inst.AssistantRiskAccepted {
		riskAccepted = 1
	}
	accessPolicy := domain.NormalizeChannelAccessPolicy(inst.AccessPolicy)
	execMode := domain.NormalizeAssistantExecMode(inst.AssistantExecMode)
	fields := map[string]any{
		"display_name":             strings.TrimSpace(inst.DisplayName),
		"mask_id":                  strings.TrimSpace(inst.MaskID),
		"mode":                     string(inst.Mode),
		"enabled":                  enabled,
		"is_system_default":        isSysDefault,
		"owner_external_id":        ownerExt,
		"access_policy":            string(accessPolicy),
		"non_owner_reply_text":     strings.TrimSpace(inst.NonOwnerReplyText),
		"assistant_mask_id":        strings.TrimSpace(inst.AssistantMaskID),
		"assistant_exec_mode":      string(execMode),
		"assistant_risk_accepted":  riskAccepted,
		"assistant_whitelist_json": wlJSON,
		"config_json":              cfgJSON,
		"hub_token_id":             strings.TrimSpace(inst.HubTokenID),
		"updated_at":               ts,
	}
	if isSysDefault == 1 {
		return b.store.classifyErr(b.w.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			if err := tx.Model(&channelInstanceRow{}).
				Where("tenant_id = ? AND owner_user_id = ? AND id <> ? AND is_system_default = 1", scope.TenantID, scope.UserID, inst.ID).
				Updates(map[string]any{"is_system_default": 0, "updated_at": ts}).Error; err != nil {
				return err
			}
			res := tx.Model(&channelInstanceRow{}).
				Where("tenant_id = ? AND id = ?", scope.TenantID, inst.ID).
				Updates(fields)
			if res.Error != nil {
				return res.Error
			}
			if res.RowsAffected == 0 {
				return domain.ErrNotFound
			}
			return nil
		}))
	}
	res := b.w.WithContext(ctx).Model(&channelInstanceRow{}).
		Where("tenant_id = ? AND id = ?", scope.TenantID, inst.ID).
		Updates(fields)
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

func (b *repoBundle) CreateExternalAudit(ctx context.Context, scope domain.AuthScope, audit domain.ChannelExternalAudit) error {
	scope, err := requireScope(scope)
	if err != nil {
		return err
	}
	if audit.ID == "" {
		audit.ID = domain.NewID()
	}
	now := audit.CreatedAt
	if now.IsZero() {
		now = time.Now().UTC()
	}
	verdict := string(audit.Verdict)
	if verdict == "" {
		verdict = string(domain.ExternalAuditPassed)
	}
	return b.store.classifyErr(b.w.WithContext(ctx).Create(&channelExternalAuditRow{
		ID:               audit.ID,
		TenantID:         scope.TenantID,
		OwnerUserID:      scope.UserID,
		InstanceID:       strings.TrimSpace(audit.InstanceID),
		SourceChannel:    strings.TrimSpace(audit.SourceChannel),
		ChatType:         strings.TrimSpace(audit.ChatType),
		ChatID:           strings.TrimSpace(audit.ChatID),
		SenderExternalID: strings.TrimSpace(audit.SenderExternalID),
		SenderDisplay:    strings.TrimSpace(audit.SenderDisplay),
		ThreadID:         strings.TrimSpace(audit.ThreadID),
		TurnID:           strings.TrimSpace(audit.TurnID),
		ContextTurns:     audit.ContextTurns,
		UserText:         audit.UserText,
		DraftReply:       audit.DraftReply,
		FinalReply:       audit.FinalReply,
		Verdict:          verdict,
		InputReason:      audit.InputReason,
		OutputReason:     audit.OutputReason,
		InputLatencyMS:   audit.InputLatencyMS,
		OutputLatencyMS:  audit.OutputLatencyMS,
		CreatedAt:        now.UTC().UnixNano(),
	}).Error)
}

func (b *repoBundle) ListExternalAudits(ctx context.Context, scope domain.AuthScope, instanceID string, limit int) ([]domain.ChannelExternalAudit, error) {
	scope, err := requireScope(scope)
	if err != nil {
		return nil, err
	}
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	q := b.r.WithContext(ctx).Where("tenant_id = ? AND owner_user_id = ?", scope.TenantID, scope.UserID)
	if cleanInst := strings.TrimSpace(instanceID); cleanInst != "" {
		q = q.Where("instance_id = ?", cleanInst)
	}
	var rows []channelExternalAuditRow
	if err := q.Order("created_at DESC, id DESC").Limit(limit).Find(&rows).Error; err != nil {
		return nil, b.store.classifyErr(err)
	}
	out := make([]domain.ChannelExternalAudit, 0, len(rows))
	for _, row := range rows {
		out = append(out, channelExternalAuditFromRow(row))
	}
	return out, nil
}

func (b *repoBundle) ListRecentExternalContext(ctx context.Context, scope domain.AuthScope, sourceChannel, chatID, senderExternalID string, limit int) ([]domain.ChannelExternalAudit, error) {
	scope, err := requireScope(scope)
	if err != nil {
		return nil, err
	}
	if limit <= 0 || limit > 16 {
		limit = domain.DefaultJevContextTurns
	}
	q := b.r.WithContext(ctx).Where(
		"tenant_id = ? AND source_channel = ? AND chat_id = ? AND sender_external_id = ?",
		scope.TenantID, strings.TrimSpace(sourceChannel), strings.TrimSpace(chatID), strings.TrimSpace(senderExternalID),
	)
	var rows []channelExternalAuditRow
	if err := q.Order("created_at DESC, id DESC").Limit(limit).Find(&rows).Error; err != nil {
		return nil, b.store.classifyErr(err)
	}
	// Return in chronological order (oldest -> newest) for multi-turn Jev context assembly.
	slices.Reverse(rows)
	out := make([]domain.ChannelExternalAudit, 0, len(rows))
	for _, row := range rows {
		out = append(out, channelExternalAuditFromRow(row))
	}
	return out, nil
}

func channelInstanceFromRow(row channelInstanceRow) domain.ChannelInstance {
	return domain.ChannelInstance{
		ID:                     row.ID,
		TenantID:               row.TenantID,
		OwnerUserID:            row.OwnerUserID,
		PluginID:               row.PluginID,
		InstanceKey:            row.InstanceKey,
		DisplayName:            row.DisplayName,
		MaskID:                 row.MaskID,
		Mode:                   domain.ChannelMode(row.Mode),
		Enabled:                row.Enabled != 0,
		IsSystemDefault:        row.IsSystemDefault != 0,
		OwnerExternalID:        row.OwnerExternalID,
		AccessPolicy:           domain.NormalizeChannelAccessPolicy(domain.ChannelAccessPolicy(row.AccessPolicy)),
		NonOwnerReplyText:      row.NonOwnerReplyText,
		AssistantMaskID:        row.AssistantMaskID,
		AssistantExecMode:      domain.NormalizeAssistantExecMode(domain.AssistantExecMode(row.AssistantExecMode)),
		AssistantRiskAccepted:  row.AssistantRiskAccepted != 0,
		AssistantWhitelistJSON: []byte(row.AssistantWhitelistJSON),
		ConfigJSON:             []byte(row.ConfigJSON),
		HubTokenID:             row.HubTokenID,
		Status:                 domain.ChannelStatus(row.Status),
		LastError:              row.LastError,
		LastHeartbeatAt:        timePtrFromInt64Ptr(row.LastHeartbeatAt),
		CreatedAt:              time.Unix(0, row.CreatedAt).UTC(),
		UpdatedAt:              time.Unix(0, row.UpdatedAt).UTC(),
	}
}

func channelExternalAuditFromRow(row channelExternalAuditRow) domain.ChannelExternalAudit {
	return domain.ChannelExternalAudit{
		ID:               row.ID,
		TenantID:         row.TenantID,
		OwnerUserID:      row.OwnerUserID,
		InstanceID:       row.InstanceID,
		SourceChannel:    row.SourceChannel,
		ChatType:         row.ChatType,
		ChatID:           row.ChatID,
		SenderExternalID: row.SenderExternalID,
		SenderDisplay:    row.SenderDisplay,
		ThreadID:         row.ThreadID,
		TurnID:           row.TurnID,
		ContextTurns:     row.ContextTurns,
		UserText:         row.UserText,
		DraftReply:       row.DraftReply,
		FinalReply:       row.FinalReply,
		Verdict:          domain.ExternalAuditVerdict(row.Verdict),
		InputReason:      row.InputReason,
		OutputReason:     row.OutputReason,
		InputLatencyMS:   row.InputLatencyMS,
		OutputLatencyMS:  row.OutputLatencyMS,
		CreatedAt:        time.Unix(0, row.CreatedAt).UTC(),
	}
}
