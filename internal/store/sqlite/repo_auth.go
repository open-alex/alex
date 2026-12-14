package sqlite

import (
	"context"
	"strings"
	"time"

	"gorm.io/gorm"

	"github.com/open-alex/alex/internal/domain"
)

func (b *repoBundle) CreateAccessToken(ctx context.Context, rec domain.AccessTokenRecord) error {
	if rec.ID == "" {
		rec.ID = domain.NewID()
	}
	scopesJSON, err := marshalJSONString(rec.Scopes)
	if err != nil {
		return err
	}
	created := rec.CreatedAt
	if created.IsZero() {
		created = time.Now().UTC()
	}
	row := &accessTokenRow{
		ID:               rec.ID,
		TenantID:         rec.TenantID,
		UserID:           rec.UserID,
		Name:             rec.Name,
		TokenHash:        rec.TokenHash,
		ScopesJSON:       scopesJSON,
		AllowedToolsJSON: "[]",
		ExpiresAt:        int64PtrFromTime(rec.ExpiresAt),
		RevokedAt:        int64PtrFromTime(rec.RevokedAt),
		CreatedAt:        created.UTC().UnixNano(),
	}
	if rec.RunCapability != nil {
		tools := rec.RunCapability.AllowedTools
		if tools == nil {
			tools = []string{}
		}
		toolsJSON, tErr := marshalJSONString(tools)
		if tErr != nil {
			return tErr
		}
		row.RunID = strings.TrimSpace(rec.RunCapability.RunID)
		row.ThreadID = strings.TrimSpace(rec.RunCapability.ThreadID)
		row.TurnID = strings.TrimSpace(rec.RunCapability.TurnID)
		row.MatterID = strings.TrimSpace(rec.RunCapability.MatterID)
		row.SpaceID = strings.TrimSpace(rec.RunCapability.SpaceID)
		row.MaskID = strings.TrimSpace(rec.RunCapability.MaskID)
		row.Visibility = string(rec.RunCapability.Visibility)
		row.AllowedToolsRestricted = boolToInt(rec.RunCapability.AllowedToolsRestricted)
		row.AllowedToolsJSON = toolsJSON
	}
	return b.store.classifyErr(b.w.WithContext(ctx).Create(row).Error)
}

func (b *repoBundle) GetAccessTokenByID(ctx context.Context, scope domain.AuthScope, tokenID string) (domain.AccessTokenRecord, error) {
	scope, err := requireScope(scope)
	if err != nil {
		return domain.AccessTokenRecord{}, err
	}
	var row accessTokenRow
	if err := b.r.WithContext(ctx).
		Where("tenant_id = ? AND user_id = ? AND id = ?", scope.TenantID, scope.UserID, strings.TrimSpace(tokenID)).
		First(&row).Error; err != nil {
		return domain.AccessTokenRecord{}, b.store.classifyErr(err)
	}
	return accessTokenFromRow(row)
}

func (b *repoBundle) GetAccessTokenByHash(ctx context.Context, tokenHash string) (domain.AccessTokenRecord, error) {
	var row accessTokenRow
	if err := b.r.WithContext(ctx).Where("token_hash = ?", tokenHash).First(&row).Error; err != nil {
		return domain.AccessTokenRecord{}, b.store.classifyErr(err)
	}
	return accessTokenFromRow(row)
}

func (b *repoBundle) ListAccessTokens(ctx context.Context, scope domain.AuthScope, includeEphemeral bool, limit int) ([]domain.AccessTokenRecord, error) {
	scope, err := requireScope(scope)
	if err != nil {
		return nil, err
	}
	if limit <= 0 || limit > maxSafeListRows {
		limit = 500
	}
	q := b.r.WithContext(ctx).Where("tenant_id = ? AND user_id = ?", scope.TenantID, scope.UserID)
	if !includeEphemeral {
		q = q.Where("name NOT LIKE 'run-mcp:%'")
	}
	var rows []accessTokenRow
	if err := q.Order("created_at DESC, id DESC").Limit(limit).Find(&rows).Error; err != nil {
		return nil, b.store.classifyErr(err)
	}
	out := make([]domain.AccessTokenRecord, 0, len(rows))
	for _, row := range rows {
		rec, convErr := accessTokenFromRow(row)
		if convErr != nil {
			return nil, convErr
		}
		out = append(out, rec)
	}
	return out, nil
}

func (b *repoBundle) PurgeExpiredEphemeralAccessTokens(ctx context.Context, scope domain.AuthScope, olderThan time.Time, limit int) (int64, error) {
	scope, err := requireScope(scope)
	if err != nil {
		return 0, err
	}
	if limit <= 0 || limit > maxSafeListRows {
		limit = 500
	}
	cutoffNS := olderThan.UTC().UnixNano()
	res := b.w.WithContext(ctx).Exec(`
		DELETE FROM access_tokens
		WHERE id IN (
			SELECT id FROM access_tokens
			WHERE tenant_id = ?
			  AND name LIKE 'run-mcp:%'
			  AND (
				(revoked_at IS NOT NULL AND revoked_at <= ?)
				OR (expires_at IS NOT NULL AND expires_at <= ?)
			  )
			  AND NOT EXISTS (
				SELECT 1 FROM sessions s WHERE s.access_token_id = access_tokens.id
			  )
			ORDER BY created_at ASC
			LIMIT ?
		)
	`, scope.TenantID, cutoffNS, cutoffNS, limit)
	if res.Error != nil {
		return 0, b.store.classifyErr(res.Error)
	}
	return res.RowsAffected, nil
}

func (b *repoBundle) RevokeAccessToken(ctx context.Context, scope domain.AuthScope, tokenID string, revokedAt time.Time) (int64, error) {
	scope, err := requireScope(scope)
	if err != nil {
		return 0, err
	}
	nowNS := revokedAt.UTC().UnixNano()
	var cascaded int64
	err = b.w.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		res := tx.Model(&accessTokenRow{}).
			Where("tenant_id = ? AND user_id = ? AND id = ? AND revoked_at IS NULL", scope.TenantID, scope.UserID, tokenID).
			Updates(map[string]any{"revoked_at": nowNS})
		if res.Error != nil {
			return b.store.classifyErr(res.Error)
		}
		if res.RowsAffected == 0 {
			return domain.ErrNotFound
		}
		sessRes := tx.Model(&sessionRow{}).
			Where("tenant_id = ? AND access_token_id = ? AND revoked_at IS NULL", scope.TenantID, tokenID).
			Updates(map[string]any{"revoked_at": nowNS})
		if sessRes.Error != nil {
			return b.store.classifyErr(sessRes.Error)
		}
		cascaded = sessRes.RowsAffected
		return nil
	})
	return cascaded, err
}

func (b *repoBundle) RevokeAccessTokenByRunID(ctx context.Context, scope domain.AuthScope, runID string, revokedAt time.Time) (int64, error) {
	scope, err := requireScope(scope)
	if err != nil {
		return 0, err
	}
	cleanRunID := strings.TrimSpace(runID)
	if cleanRunID == "" {
		return 0, nil
	}
	res := b.w.WithContext(ctx).Model(&accessTokenRow{}).
		Where("tenant_id = ? AND run_id = ? AND revoked_at IS NULL", scope.TenantID, cleanRunID).
		Updates(map[string]any{"revoked_at": revokedAt.UTC().UnixNano()})
	if res.Error != nil {
		return 0, b.store.classifyErr(res.Error)
	}
	return res.RowsAffected, nil
}

func (b *repoBundle) RevokeTerminalRunAccessTokens(ctx context.Context, scope domain.AuthScope, revokedAt time.Time) (int64, error) {
	scope, err := requireScope(scope)
	if err != nil {
		return 0, err
	}
	res := b.w.WithContext(ctx).Exec(`
		UPDATE access_tokens
		SET revoked_at = ?
		WHERE tenant_id = ? AND revoked_at IS NULL
		  AND (
			(run_id = '' AND name LIKE 'run-mcp:%')
			OR (
				run_id <> ''
				AND (
					NOT EXISTS (SELECT 1 FROM runs r WHERE r.tenant_id = access_tokens.tenant_id AND r.id = access_tokens.run_id)
					OR EXISTS (
						SELECT 1 FROM runs r
						WHERE r.tenant_id = access_tokens.tenant_id AND r.id = access_tokens.run_id
						  AND r.state IN (?, ?, ?, ?, ?)
					)
				)
			)
		  )
	`,
		revokedAt.UTC().UnixNano(),
		scope.TenantID,
		string(domain.RunStateSucceeded),
		string(domain.RunStateFailedQuota),
		string(domain.RunStateFailedTransient),
		string(domain.RunStateFailedFatal),
		string(domain.RunStateCanceled),
	)
	if res.Error != nil {
		return 0, b.store.classifyErr(res.Error)
	}
	return res.RowsAffected, nil
}

func accessTokenFromRow(row accessTokenRow) (domain.AccessTokenRecord, error) {
	var scopes []string
	if err := unmarshalJSONString(row.ScopesJSON, &scopes); err != nil {
		return domain.AccessTokenRecord{}, err
	}
	var runCap *domain.RunMCPCapability
	if strings.TrimSpace(row.RunID) != "" {
		var allowedTools []string
		rawTools := strings.TrimSpace(row.AllowedToolsJSON)
		if rawTools != "" {
			if err := unmarshalJSONString(rawTools, &allowedTools); err != nil {
				return domain.AccessTokenRecord{}, err
			}
		}
		runCap = &domain.RunMCPCapability{
			RunID:                  row.RunID,
			ThreadID:               row.ThreadID,
			TurnID:                 row.TurnID,
			MatterID:               row.MatterID,
			SpaceID:                row.SpaceID,
			MaskID:                 row.MaskID,
			Visibility:             domain.Visibility(row.Visibility),
			AllowedToolsRestricted: row.AllowedToolsRestricted != 0,
			AllowedTools:           allowedTools,
		}
	}
	return domain.AccessTokenRecord{
		ID:            row.ID,
		TenantID:      row.TenantID,
		UserID:        row.UserID,
		Name:          row.Name,
		TokenHash:     row.TokenHash,
		Scopes:        scopes,
		RunCapability: runCap,
		ExpiresAt:     timePtrFromInt64Ptr(row.ExpiresAt),
		RevokedAt:     timePtrFromInt64Ptr(row.RevokedAt),
		CreatedAt:     time.Unix(0, row.CreatedAt).UTC(),
	}, nil
}

func (b *repoBundle) CreateSession(ctx context.Context, rec domain.SessionRecord) error {
	if rec.ID == "" {
		rec.ID = domain.NewID()
	}
	created := rec.CreatedAt
	if created.IsZero() {
		created = time.Now().UTC()
	}
	var tokenIDPtr *string
	if tid := strings.TrimSpace(rec.AccessTokenID); tid != "" {
		tokenIDPtr = &tid
	}
	return b.store.classifyErr(b.w.WithContext(ctx).Create(&sessionRow{
		ID:            rec.ID,
		TenantID:      rec.TenantID,
		UserID:        rec.UserID,
		AccessTokenID: tokenIDPtr,
		SessionHash:   rec.SessionHash,
		CSRFToken:     rec.CSRFToken,
		UserAgent:     rec.UserAgent,
		ClientIP:      rec.ClientIP,
		ExpiresAt:     rec.ExpiresAt.UTC().UnixNano(),
		RevokedAt:     int64PtrFromTime(rec.RevokedAt),
		CreatedAt:     created.UTC().UnixNano(),
	}).Error)
}

func (b *repoBundle) GetSessionByHash(ctx context.Context, sessionHash string) (domain.SessionRecord, error) {
	var row sessionRow
	if err := b.r.WithContext(ctx).Where("session_hash = ?", sessionHash).First(&row).Error; err != nil {
		return domain.SessionRecord{}, b.store.classifyErr(err)
	}
	return sessionFromRow(row), nil
}

func (b *repoBundle) ListSessions(ctx context.Context, scope domain.AuthScope) ([]domain.SessionRecord, error) {
	scope, err := requireScope(scope)
	if err != nil {
		return nil, err
	}
	var rows []sessionRow
	if err := b.r.WithContext(ctx).
		Where("tenant_id = ? AND user_id = ?", scope.TenantID, scope.UserID).
		Order("created_at DESC, id DESC").
		Limit(500).
		Find(&rows).Error; err != nil {
		return nil, b.store.classifyErr(err)
	}
	out := make([]domain.SessionRecord, 0, len(rows))
	for _, row := range rows {
		out = append(out, sessionFromRow(row))
	}
	return out, nil
}

func sessionFromRow(row sessionRow) domain.SessionRecord {
	var tokenID string
	if row.AccessTokenID != nil {
		tokenID = *row.AccessTokenID
	}
	return domain.SessionRecord{
		ID:            row.ID,
		TenantID:      row.TenantID,
		UserID:        row.UserID,
		AccessTokenID: tokenID,
		SessionHash:   row.SessionHash,
		CSRFToken:     row.CSRFToken,
		UserAgent:     row.UserAgent,
		ClientIP:      row.ClientIP,
		ExpiresAt:     time.Unix(0, row.ExpiresAt).UTC(),
		RevokedAt:     timePtrFromInt64Ptr(row.RevokedAt),
		CreatedAt:     time.Unix(0, row.CreatedAt).UTC(),
	}
}

func (b *repoBundle) RevokeSession(ctx context.Context, sessionHash string, revokedAt time.Time) error {
	res := b.w.WithContext(ctx).Model(&sessionRow{}).
		Where("session_hash = ? AND revoked_at IS NULL", sessionHash).
		Updates(map[string]any{"revoked_at": revokedAt.UTC().UnixNano()})
	if res.Error != nil {
		return b.store.classifyErr(res.Error)
	}
	if res.RowsAffected == 0 {
		return domain.ErrNotFound
	}
	return nil
}

func (b *repoBundle) RevokeSessionByID(ctx context.Context, scope domain.AuthScope, sessionID string, revokedAt time.Time) error {
	scope, err := requireScope(scope)
	if err != nil {
		return err
	}
	res := b.w.WithContext(ctx).Model(&sessionRow{}).
		Where("tenant_id = ? AND user_id = ? AND id = ? AND revoked_at IS NULL", scope.TenantID, scope.UserID, sessionID).
		Updates(map[string]any{"revoked_at": revokedAt.UTC().UnixNano()})
	if res.Error != nil {
		return b.store.classifyErr(res.Error)
	}
	if res.RowsAffected == 0 {
		return domain.ErrNotFound
	}
	return nil
}

func (b *repoBundle) RevokeAllSessions(ctx context.Context, scope domain.AuthScope, exceptSessionHash string, revokedAt time.Time) (int64, error) {
	scope, err := requireScope(scope)
	if err != nil {
		return 0, err
	}
	q := b.w.WithContext(ctx).Model(&sessionRow{}).
		Where("tenant_id = ? AND user_id = ? AND revoked_at IS NULL", scope.TenantID, scope.UserID)
	if strings.TrimSpace(exceptSessionHash) != "" {
		q = q.Where("session_hash <> ?", exceptSessionHash)
	}
	res := q.Updates(map[string]any{"revoked_at": revokedAt.UTC().UnixNano()})
	if res.Error != nil {
		return 0, b.store.classifyErr(res.Error)
	}
	return res.RowsAffected, nil
}

func (b *repoBundle) CreatePairingToken(ctx context.Context, rec domain.PairingToken) error {
	if rec.ID == "" {
		rec.ID = domain.NewID()
	}
	created := rec.CreatedAt
	if created.IsZero() {
		created = time.Now().UTC()
	}
	return b.store.classifyErr(b.w.WithContext(ctx).Create(&pairingTokenRow{
		ID:         rec.ID,
		TenantID:   rec.TenantID,
		UserID:     rec.UserID,
		TokenHash:  rec.TokenHash,
		NodeName:   rec.NodeName,
		ExpiresAt:  rec.ExpiresAt.UTC().UnixNano(),
		ConsumedAt: int64PtrFromTime(rec.ConsumedAt),
		CreatedAt:  created.UTC().UnixNano(),
	}).Error)
}

func (b *repoBundle) ConsumePairingToken(ctx context.Context, tokenHash string, now time.Time) (domain.PairingToken, error) {
	nowNS := now.UTC().UnixNano()
	res := b.w.WithContext(ctx).Model(&pairingTokenRow{}).
		Where("token_hash = ? AND consumed_at IS NULL AND expires_at >= ?", tokenHash, nowNS).
		Updates(map[string]any{"consumed_at": nowNS})
	if res.Error != nil {
		return domain.PairingToken{}, b.store.classifyErr(res.Error)
	}
	if res.RowsAffected == 0 {
		return domain.PairingToken{}, domain.ErrUnauthorized
	}
	var row pairingTokenRow
	if err := b.w.WithContext(ctx).Where("token_hash = ?", tokenHash).First(&row).Error; err != nil {
		return domain.PairingToken{}, b.store.classifyErr(err)
	}
	return domain.PairingToken{
		ID:         row.ID,
		TenantID:   row.TenantID,
		UserID:     row.UserID,
		TokenHash:  row.TokenHash,
		NodeName:   row.NodeName,
		ExpiresAt:  time.Unix(0, row.ExpiresAt).UTC(),
		ConsumedAt: timePtrFromInt64Ptr(row.ConsumedAt),
		CreatedAt:  time.Unix(0, row.CreatedAt).UTC(),
	}, nil
}

func (b *repoBundle) SaveNodeCredential(ctx context.Context, cred domain.NodeCredential) error {
	if cred.ID == "" {
		cred.ID = domain.NewID()
	}
	created := cred.CreatedAt
	if created.IsZero() {
		created = time.Now().UTC()
	}
	return b.store.classifyErr(b.w.WithContext(ctx).Create(&nodeCredentialRow{
		ID:        cred.ID,
		TenantID:  cred.TenantID,
		NodeID:    cred.NodeID,
		PublicKey: cred.PublicKey,
		TokenHash: cred.TokenHash,
		RevokedAt: int64PtrFromTime(cred.RevokedAt),
		CreatedAt: created.UTC().UnixNano(),
	}).Error)
}

func (b *repoBundle) GetNodeCredentialByHash(ctx context.Context, tokenHash string) (domain.NodeCredential, error) {
	var row nodeCredentialRow
	if err := b.r.WithContext(ctx).Where("token_hash = ?", tokenHash).First(&row).Error; err != nil {
		return domain.NodeCredential{}, b.store.classifyErr(err)
	}
	return domain.NodeCredential{
		ID:        row.ID,
		TenantID:  row.TenantID,
		NodeID:    row.NodeID,
		PublicKey: row.PublicKey,
		TokenHash: row.TokenHash,
		RevokedAt: timePtrFromInt64Ptr(row.RevokedAt),
		CreatedAt: time.Unix(0, row.CreatedAt).UTC(),
	}, nil
}

func (b *repoBundle) RevokeNodeCredential(ctx context.Context, scope domain.AuthScope, nodeID string, revokedAt time.Time) error {
	scope, err := requireScope(scope)
	if err != nil {
		return err
	}
	res := b.w.WithContext(ctx).Model(&nodeCredentialRow{}).
		Where("tenant_id = ? AND node_id = ? AND revoked_at IS NULL", scope.TenantID, nodeID).
		Updates(map[string]any{"revoked_at": revokedAt.UTC().UnixNano()})
	if res.Error != nil {
		return b.store.classifyErr(res.Error)
	}
	if res.RowsAffected == 0 {
		return domain.ErrNotFound
	}
	return nil
}

func (b *repoBundle) ListRevokedNodeIDs(ctx context.Context, scope domain.AuthScope) (map[string]bool, error) {
	scope, err := requireScope(scope)
	if err != nil {
		return nil, err
	}
	type credAgg struct {
		NodeID      string
		ActiveCount int64
		TotalCount  int64
	}
	var rows []credAgg
	if err := b.r.WithContext(ctx).Table("node_credentials").
		Select("node_id, SUM(CASE WHEN revoked_at IS NULL THEN 1 ELSE 0 END) AS active_count, COUNT(*) AS total_count").
		Where("tenant_id = ?", scope.TenantID).
		Group("node_id").
		Scan(&rows).Error; err != nil {
		return nil, b.store.classifyErr(err)
	}
	out := make(map[string]bool, len(rows))
	for _, r := range rows {
		if r.TotalCount > 0 && r.ActiveCount == 0 {
			out[r.NodeID] = true
		}
	}
	return out, nil
}
