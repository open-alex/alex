package sqlite

import (
	"context"
	"encoding/json/v2"
	"time"

	"github.com/open-alex/alex/internal/domain"
)

type toolPolicyRow struct {
	TenantID, OwnerUserID, SpaceID, Key, Nodes string
	Enabled                                    bool
	Version                                    int
}

func (toolPolicyRow) TableName() string { return "tool_policies" }
func (b *repoBundle) ToolPolicies(ctx context.Context, scope domain.AuthScope, space string) ([]domain.ToolPolicy, error) {
	if _, err := requireScope(scope); err != nil {
		return nil, err
	}
	var rows []toolPolicyRow
	if err := b.r.WithContext(ctx).Where("tenant_id=? AND owner_user_id=? AND space_id=?", scope.TenantID, scope.UserID, space).Order("key ASC").Find(&rows).Error; err != nil {
		return nil, b.store.classifyErr(err)
	}
	out := make([]domain.ToolPolicy, 0, len(rows))
	for _, r := range rows {
		p := domain.ToolPolicy{Key: r.Key, Enabled: r.Enabled, Version: r.Version}
		if err := json.Unmarshal([]byte(r.Nodes), &p.Nodes); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, nil
}

func (b *repoBundle) SaveToolPolicy(ctx context.Context, scope domain.AuthScope, space string, p domain.ToolPolicy) error {
	if _, err := requireScope(scope); err != nil {
		return err
	}
	raw, err := json.Marshal(p.Nodes)
	if err != nil {
		return err
	}
	if p.Version == 0 {
		return b.store.classifyErr(b.w.WithContext(ctx).Create(&toolPolicyRow{TenantID: scope.TenantID, OwnerUserID: scope.UserID, SpaceID: space, Key: p.Key, Nodes: string(raw), Enabled: p.Enabled, Version: 1}).Error)
	}
	tx := b.w.WithContext(ctx).Model(&toolPolicyRow{}).Where("tenant_id=? AND owner_user_id=? AND space_id=? AND key=? AND version=?", scope.TenantID, scope.UserID, space, p.Key, p.Version).
		Updates(map[string]any{"enabled": p.Enabled, "nodes": string(raw), "version": p.Version + 1})
	if tx.Error != nil {
		return b.store.classifyErr(tx.Error)
	}
	if tx.RowsAffected != 1 {
		return domain.ErrConflict
	}
	return nil
}

func (b *repoBundle) RecentToolCalls(ctx context.Context, scope domain.AuthScope, space string) ([]domain.ToolReceipt, error) {
	if _, err := requireScope(scope); err != nil {
		return nil, err
	}
	var rows []struct {
		Key, Action, Node, Run, Thread string
		Succeeded                      bool
		Stamp                          int64
	}
	err := b.r.WithContext(ctx).Raw(`SELECT json_extract(e.payload_json,'$.key') AS key,json_extract(e.payload_json,'$.action') AS action,
 json_extract(e.payload_json,'$.ok') AS succeeded,e.node_id AS node,e.run_id AS run,coalesce(t.id,'') AS thread,e.occurred_at AS stamp
 FROM events e JOIN runs r ON r.id=e.run_id AND r.tenant_id=e.tenant_id AND r.node_id=e.node_id
 LEFT JOIN matters m ON m.id=r.matter_id AND m.tenant_id=e.tenant_id AND m.owner_user_id=e.actor_user_id AND m.space_id=e.space_id
 LEFT JOIN threads t ON t.id=coalesce(nullif(r.thread_id,''),m.thread_id) AND t.tenant_id=e.tenant_id AND t.owner_user_id=e.actor_user_id AND t.space_id=e.space_id
 WHERE e.tenant_id=? AND e.actor_user_id=? AND e.space_id=? AND e.kind='tool.invoked' AND e.source='gateway'
 AND e.identity=? AND (m.id IS NOT NULL OR t.id IS NOT NULL)
 ORDER BY e.occurred_at DESC,e.id DESC LIMIT 100`, scope.TenantID, scope.UserID, space, domain.IdentitySystem).Scan(&rows).Error
	if err != nil {
		return nil, b.store.classifyErr(err)
	}
	out := make([]domain.ToolReceipt, 0, len(rows))
	for _, r := range rows {
		out = append(out, domain.ToolReceipt{Key: r.Key, Action: r.Action, Node: r.Node, Run: r.Run, Thread: r.Thread, OK: r.Succeeded, At: time.Unix(0, r.Stamp).UTC()})
	}
	return out, nil
}
