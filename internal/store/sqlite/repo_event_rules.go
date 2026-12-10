package sqlite

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/domain"
)

func (b *repoBundle) CreateEventRule(ctx context.Context, scope domain.AuthScope, rule domain.EventAdmissionRule) error {
	scope, err := requireScope(scope)
	if err != nil {
		return err
	}
	if strings.TrimSpace(rule.Name) == "" {
		return fmt.Errorf("rule name is required: %w", domain.ErrInvalidInput)
	}
	if rule.ID == "" {
		rule.ID = domain.NewID()
	}
	if rule.SpaceID == "" {
		rule.SpaceID = domain.DefaultSpaceID
	}
	if rule.SourcePattern == "" {
		rule.SourcePattern = "*"
	}
	if rule.KindPattern == "" {
		rule.KindPattern = "*"
	}
	if rule.Admission == "" {
		rule.Admission = domain.EventAdmissionAmbient
	}
	if err := domain.ValidateEventAdmission(rule.Admission); err != nil {
		return err
	}
	if rule.Action == "" {
		rule.Action = domain.EventRuleActionObserveOnly
	}
	if err := domain.ValidateEventRuleAction(rule.Action); err != nil {
		return err
	}
	if rule.Priority == 0 {
		rule.Priority = 100
	}
	allowlist := rule.SenderAllowlist
	if allowlist == nil {
		allowlist = []string{}
	}
	allowJSON, err := marshalJSONString(allowlist)
	if err != nil {
		return fmt.Errorf("sqlite.create_event_rule.allowlist: %w", err)
	}
	owner := rule.OwnerUserID
	if owner == "" {
		owner = scope.UserID
	}
	now := time.Now().UTC()
	created := rule.CreatedAt
	if created.IsZero() {
		created = now
	}
	updated := rule.UpdatedAt
	if updated.IsZero() {
		updated = created
	}
	return b.store.classifyErr(b.w.WithContext(ctx).Create(&eventAdmissionRuleRow{
		ID:                  rule.ID,
		TenantID:            scope.TenantID,
		SpaceID:             strings.TrimSpace(rule.SpaceID),
		OwnerUserID:         owner,
		Name:                strings.TrimSpace(rule.Name),
		SourcePattern:       strings.TrimSpace(rule.SourcePattern),
		KindPattern:         strings.TrimSpace(rule.KindPattern),
		SenderAllowlistJSON: allowJSON,
		Admission:           string(rule.Admission),
		Action:              string(rule.Action),
		TargetThreadID:      strings.TrimSpace(rule.TargetThreadID),
		AgentID:             strings.TrimSpace(rule.AgentID),
		Enabled:             boolToInt(rule.Enabled),
		Priority:            rule.Priority,
		CreatedAt:           created.UTC().UnixNano(),
		UpdatedAt:           updated.UTC().UnixNano(),
	}).Error)
}

func (b *repoBundle) ListEventRules(ctx context.Context, scope domain.AuthScope) ([]domain.EventAdmissionRule, error) {
	scope, err := requireScope(scope)
	if err != nil {
		return nil, err
	}
	var rows []eventAdmissionRuleRow
	if err := b.r.WithContext(ctx).
		Where("tenant_id = ?", scope.TenantID).
		Order("priority ASC, created_at ASC, id ASC").
		Find(&rows).Error; err != nil {
		return nil, b.store.classifyErr(err)
	}
	out := make([]domain.EventAdmissionRule, 0, len(rows))
	for _, row := range rows {
		var allowlist []string
		if err := unmarshalJSONString(row.SenderAllowlistJSON, &allowlist); err != nil {
			return nil, fmt.Errorf("sqlite.list_event_rules.allowlist(%s): %w", row.ID, err)
		}
		out = append(out, domain.EventAdmissionRule{
			ID:              row.ID,
			TenantID:        row.TenantID,
			SpaceID:         row.SpaceID,
			OwnerUserID:     row.OwnerUserID,
			Name:            row.Name,
			SourcePattern:   row.SourcePattern,
			KindPattern:     row.KindPattern,
			SenderAllowlist: allowlist,
			Admission:       domain.EventAdmission(row.Admission),
			Action:          domain.EventRuleAction(row.Action),
			TargetThreadID:  row.TargetThreadID,
			AgentID:         row.AgentID,
			Enabled:         row.Enabled != 0,
			Priority:        row.Priority,
			CreatedAt:       time.Unix(0, row.CreatedAt).UTC(),
			UpdatedAt:       time.Unix(0, row.UpdatedAt).UTC(),
		})
	}
	return out, nil
}

func (b *repoBundle) DeleteEventRule(ctx context.Context, scope domain.AuthScope, id string) error {
	scope, err := requireScope(scope)
	if err != nil {
		return err
	}
	res := b.w.WithContext(ctx).
		Where("tenant_id = ? AND id = ?", scope.TenantID, strings.TrimSpace(id)).
		Delete(&eventAdmissionRuleRow{})
	if res.Error != nil {
		return b.store.classifyErr(res.Error)
	}
	if res.RowsAffected == 0 {
		return domain.ErrNotFound
	}
	return nil
}
