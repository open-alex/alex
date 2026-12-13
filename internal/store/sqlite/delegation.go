package sqlite

import (
	"context"
	"crypto/sha256"
	"encoding/json/v2"
	"fmt"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"gorm.io/gorm/clause"
)

const agentScope = "tenant_id=? AND owner_user_id=? AND space_id=?"

type agentRow struct {
	Retired                                                             bool
	TenantID, OwnerUserID, SpaceID, ID, Name, Endpoint, Version, Skills string
	Enabled                                                             bool
	CreatedAt                                                           int64
}

func (agentRow) TableName() string { return "external_agents" }

type deliveryRow struct {
	RemoteID                                                                 string
	TenantID, OwnerUserID, SpaceID, ID, AgentID, Digest, Body, State, Result string
	Recorded                                                                 int64
}

func (deliveryRow) TableName() string { return "agent_deliveries" }

func agentRecord(r agentRow) (domain.ExternalAgent, error) {
	var skills []string
	if err := json.Unmarshal([]byte(r.Skills), &skills); err != nil {
		return domain.ExternalAgent{}, err
	}
	return domain.ExternalAgent{ID: r.ID, Name: r.Name, Endpoint: r.Endpoint, Version: r.Version, Skills: skills, Enabled: r.Enabled, Retired: r.Retired}, nil
}

func (b *repoBundle) ExternalAgents(ctx context.Context, scope domain.AuthScope, space string) ([]domain.ExternalAgent, []domain.AgentReceipt, error) {
	if _, err := requireScope(scope); err != nil {
		return nil, nil, err
	}
	var rows []agentRow
	if err := b.r.WithContext(ctx).Where(agentScope, scope.TenantID, scope.UserID, space).Order("created_at DESC,id DESC").Find(&rows).Error; err != nil {
		return nil, nil, b.store.classifyErr(err)
	}
	var deliveries []deliveryRow
	if err := b.r.WithContext(ctx).Select("id", "agent_id", "state", "recorded", "result").Where(agentScope, scope.TenantID, scope.UserID, space).Order("recorded DESC,id DESC").Limit(50).Find(&deliveries).Error; err != nil {
		return nil, nil, b.store.classifyErr(err)
	}
	cards := make([]domain.ExternalAgent, 0, len(rows))
	for _, row := range rows {
		card, err := agentRecord(row)
		if err != nil {
			return nil, nil, err
		}
		cards = append(cards, card)
	}
	receipts := make([]domain.AgentReceipt, 0, len(deliveries))
	for _, d := range deliveries {
		receipts = append(receipts, domain.AgentReceipt{ID: d.ID, AgentID: d.AgentID, State: d.State, Result: d.Result, Recorded: time.Unix(0, d.Recorded).UTC()})
	}
	return cards, receipts, nil
}

func (b *repoBundle) GetExternalAgent(ctx context.Context, scope domain.AuthScope, space, id string) (domain.ExternalAgent, error) {
	if _, err := requireScope(scope); err != nil {
		return domain.ExternalAgent{}, err
	}
	var r agentRow
	if err := b.r.WithContext(ctx).Where(agentScope+" AND id=?", scope.TenantID, scope.UserID, space, id).Take(&r).Error; err != nil {
		return domain.ExternalAgent{}, b.store.classifyErr(err)
	}
	return agentRecord(r)
}
func (b *repoBundle) SaveExternalAgent(ctx context.Context, scope domain.AuthScope, space string, card domain.ExternalAgent) error {
	if _, err := requireScope(scope); err != nil {
		return err
	}
	skills, err := json.Marshal(card.Skills)
	if err != nil {
		return err
	}
	row := agentRow{TenantID: scope.TenantID, OwnerUserID: scope.UserID, SpaceID: space, ID: card.ID, Name: card.Name, Endpoint: card.Endpoint, Version: card.Version, Skills: string(skills), Enabled: card.Enabled, Retired: card.Retired, CreatedAt: time.Now().UnixNano()}
	upsert := clause.OnConflict{Columns: []clause.Column{{Name: "tenant_id"}, {Name: "owner_user_id"}, {Name: "space_id"}, {Name: "id"}}, DoUpdates: clause.AssignmentColumns([]string{"enabled", "retired"})}
	if err := b.w.WithContext(ctx).Clauses(upsert).Create(&row).Error; err != nil {
		return b.store.classifyErr(err)
	}
	if !card.Enabled {
		// Turning an agent back on never revives an old authorization.
		return b.store.classifyErr(b.w.WithContext(ctx).Model(&deliveryRow{}).Where(agentScope+" AND agent_id=? AND state='queued'", scope.TenantID, scope.UserID, space, card.ID).Updates(map[string]any{"state": "canceled", "body": "", "recorded": time.Now().UnixNano()}).Error)
	}
	return nil
}

func (b *repoBundle) QueueDelegation(ctx context.Context, scope domain.AuthScope, space, id, agent, text string, now time.Time) (bool, error) {
	if _, err := requireScope(scope); err != nil {
		return false, err
	}
	d := deliveryRow{TenantID: scope.TenantID, OwnerUserID: scope.UserID, SpaceID: space, ID: id, AgentID: agent, Digest: fmt.Sprintf("%x", sha256.Sum256([]byte(text))), Body: text, State: "queued", Recorded: now.UnixNano()}
	res := b.w.WithContext(ctx).Clauses(clause.OnConflict{DoNothing: true}).Create(&d)
	if res.Error != nil {
		return false, b.store.classifyErr(res.Error)
	}
	if res.RowsAffected > 0 {
		return true, nil
	}
	var old deliveryRow
	if err := b.r.WithContext(ctx).Where(agentScope+" AND id=?", scope.TenantID, scope.UserID, space, id).Take(&old).Error; err != nil {
		return false, b.store.classifyErr(err)
	}
	if old.AgentID != agent || old.Digest != d.Digest {
		return false, domain.ErrConflict
	}
	return false, nil
}

// Claim once before any network I/O. A crash after claim leaves an unknown
// result, never an automatically retried message.
func (b *repoBundle) ClaimDelegation(ctx context.Context, scope domain.AuthScope, space, id string, now time.Time) (domain.ExternalAgent, string, error) {
	var none domain.ExternalAgent
	if _, err := requireScope(scope); err != nil {
		return none, "", err
	}
	var d deliveryRow
	if err := b.r.WithContext(ctx).Where(agentScope+" AND id=?", scope.TenantID, scope.UserID, space, id).Take(&d).Error; err != nil {
		return none, "", b.store.classifyErr(err)
	}
	if d.State != "queued" {
		return none, "", nil
	}
	card, err := b.GetExternalAgent(ctx, scope, space, d.AgentID)
	if err != nil {
		return none, "", err
	}
	state := "unconfirmed"
	if !card.Enabled || now.Sub(time.Unix(0, d.Recorded)) > 5*time.Minute {
		state = "canceled"
	}
	res := b.w.WithContext(ctx).Model(&deliveryRow{}).Where(agentScope+" AND id=? AND state='queued'", scope.TenantID, scope.UserID, space, id).Updates(map[string]any{"state": state, "body": "", "recorded": now.UnixNano()})
	if res.Error != nil {
		return none, "", b.store.classifyErr(res.Error)
	}
	if res.RowsAffected != 1 || state == "canceled" {
		return none, "", nil
	}
	return card, d.Body, nil
}
func (b *repoBundle) RecordDelegation(ctx context.Context, scope domain.AuthScope, space, id, from, state, result, remoteID string, now time.Time) error {
	if _, err := requireScope(scope); err != nil {
		return err
	}
	res := b.w.WithContext(ctx).Model(&deliveryRow{}).Where(agentScope+" AND id=? AND state=?", scope.TenantID, scope.UserID, space, id, from).Updates(map[string]any{"state": state, "remote_id": remoteID, "result": result, "recorded": now.UnixNano()})
	if res.Error != nil {
		return b.store.classifyErr(res.Error)
	}
	if res.RowsAffected != 1 {
		return domain.ErrConflict
	}
	return nil
}

func (b *repoBundle) AgentTask(ctx context.Context, scope domain.AuthScope, space, agent, id string) (string, error) {
	if _, err := requireScope(scope); err != nil {
		return "", err
	}
	var row deliveryRow
	err := b.r.WithContext(ctx).Select("remote_id").Where(agentScope+" AND agent_id=? AND id=? AND state='accepted'", scope.TenantID, scope.UserID, space, agent, id).Take(&row).Error
	if err != nil {
		return "", b.store.classifyErr(err)
	}
	if row.RemoteID == "" {
		return "", domain.ErrNotFound
	}
	return row.RemoteID, nil
}
