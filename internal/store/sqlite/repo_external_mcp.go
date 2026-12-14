package sqlite

import (
	"context"
	"errors"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/open-alex/alex/internal/domain"
)

func (b *repoBundle) UpsertExternalMCPServer(ctx context.Context, scope domain.AuthScope, srv domain.ExternalMCPServer) error {
	scope, err := requireScope(scope)
	if err != nil {
		return err
	}
	name := strings.TrimSpace(srv.Name)
	policyKey := strings.TrimSpace(srv.PolicyKey)
	if name == "" || policyKey == "" {
		return domain.ErrInvalidInput
	}
	if srv.ID == "" {
		srv.ID = domain.NewID()
	}
	owner := strings.TrimSpace(srv.OwnerUserID)
	if owner == "" {
		owner = scope.UserID
	}
	args := srv.Args
	if args == nil {
		args = []string{}
	}
	argsJSON, err := marshalJSONString(args)
	if err != nil {
		return err
	}
	now := time.Now().UTC()
	created := srv.CreatedAt
	if created.IsZero() {
		created = now
	}
	updated := srv.UpdatedAt
	if updated.IsZero() {
		updated = now
	}
	row := externalMCPServerRow{
		ID:              srv.ID,
		TenantID:        scope.TenantID,
		OwnerUserID:     owner,
		Name:            name,
		PolicyKey:       policyKey,
		URL:             strings.TrimSpace(srv.URL),
		Command:         strings.TrimSpace(srv.Command),
		ArgsJSON:        argsJSON,
		BearerSecretRef: strings.TrimSpace(srv.BearerSecretRef),
		ToolsSHA256:     strings.TrimSpace(srv.ToolsSHA256),
		ExternalSafe:    boolToInt(srv.ExternalSafe),
		CreatedAt:       created.UTC().UnixNano(),
		UpdatedAt:       updated.UTC().UnixNano(),
	}
	return b.store.classifyErr(b.w.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var prev externalMCPServerRow
		prevErr := tx.Where("tenant_id = ? AND name = ?", scope.TenantID, name).First(&prev).Error
		if prevErr != nil && !errors.Is(prevErr, gorm.ErrRecordNotFound) {
			return prevErr
		}
		if err := tx.Clauses(clause.OnConflict{
			Columns: []clause.Column{{Name: "tenant_id"}, {Name: "name"}},
			DoUpdates: clause.AssignmentColumns([]string{
				"id",
				"owner_user_id",
				"policy_key",
				"url",
				"command",
				"args_json",
				"bearer_secret_ref",
				"tools_sha256",
				"external_safe",
				"updated_at",
			}),
		}).Create(&row).Error; err != nil {
			return err
		}
		if prevErr == nil && prev.PolicyKey != "" && prev.PolicyKey != policyKey {
			if err := tx.Where("tenant_id = ? AND key = ?", scope.TenantID, prev.PolicyKey).Delete(&toolPolicyRow{}).Error; err != nil {
				return err
			}
		}
		return nil
	}))
}

func (b *repoBundle) GetExternalMCPServer(ctx context.Context, scope domain.AuthScope, name string) (domain.ExternalMCPServer, error) {
	scope, err := requireScope(scope)
	if err != nil {
		return domain.ExternalMCPServer{}, err
	}
	var row externalMCPServerRow
	if err := b.r.WithContext(ctx).
		Where("tenant_id = ? AND name = ?", scope.TenantID, strings.TrimSpace(name)).
		First(&row).Error; err != nil {
		return domain.ExternalMCPServer{}, b.store.classifyErr(err)
	}
	return mapExternalMCPServer(row)
}

func (b *repoBundle) ListAllExternalMCPServers(ctx context.Context) ([]domain.ExternalMCPServer, error) {
	var rows []externalMCPServerRow
	if err := b.r.WithContext(ctx).
		Order("tenant_id ASC, name ASC").
		Limit(maxSafeListRows).
		Find(&rows).Error; err != nil {
		return nil, b.store.classifyErr(err)
	}
	out := make([]domain.ExternalMCPServer, 0, len(rows))
	for _, row := range rows {
		srv, mErr := mapExternalMCPServer(row)
		if mErr != nil {
			return nil, mErr
		}
		out = append(out, srv)
	}
	return out, nil
}

func (b *repoBundle) DeleteExternalMCPServer(ctx context.Context, scope domain.AuthScope, name string) error {
	scope, err := requireScope(scope)
	if err != nil {
		return err
	}
	cleanName := strings.TrimSpace(name)
	return b.store.classifyErr(b.w.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var row externalMCPServerRow
		if err := tx.Where("tenant_id = ? AND name = ?", scope.TenantID, cleanName).First(&row).Error; err != nil {
			return err
		}
		res := tx.Where("tenant_id = ? AND name = ?", scope.TenantID, cleanName).Delete(&externalMCPServerRow{})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return gorm.ErrRecordNotFound
		}
		if row.PolicyKey != "" {
			if err := tx.Where("tenant_id = ? AND key = ?", scope.TenantID, row.PolicyKey).Delete(&toolPolicyRow{}).Error; err != nil {
				return err
			}
		}
		return nil
	}))
}

func mapExternalMCPServer(row externalMCPServerRow) (domain.ExternalMCPServer, error) {
	var args []string
	if err := unmarshalJSONString(row.ArgsJSON, &args); err != nil {
		return domain.ExternalMCPServer{}, err
	}
	return domain.ExternalMCPServer{
		ID:              row.ID,
		TenantID:        row.TenantID,
		OwnerUserID:     row.OwnerUserID,
		Name:            row.Name,
		PolicyKey:       row.PolicyKey,
		URL:             row.URL,
		Command:         row.Command,
		Args:            args,
		BearerSecretRef: row.BearerSecretRef,
		ToolsSHA256:     row.ToolsSHA256,
		ExternalSafe:    row.ExternalSafe != 0,
		CreatedAt:       time.Unix(0, row.CreatedAt).UTC(),
		UpdatedAt:       time.Unix(0, row.UpdatedAt).UTC(),
	}, nil
}
