package sqlite

import (
	"context"
	"github.com/open-alex/alex/internal/domain"
)

// RunAudits uses a bounded set of run IDs. Never include a prompt, path, channel actor or tool payload.
func (b *repoBundle) RunAudits(ctx context.Context, scope domain.AuthScope, ids []string) ([]domain.RunAudit, error) {
	if _, err := requireScope(scope); err != nil {
		return nil, err
	}
	if len(ids) == 0 {
		return []domain.RunAudit{}, nil
	}
	var rows []domain.RunAudit
	err := b.r.WithContext(ctx).Raw(`SELECT r.id AS run_id,
 coalesce(nullif(m.source_channel,''),nullif(t.source_channel,''),'unknown') AS source,
 coalesce(p.title,'') AS project,coalesce(p.id,'') AS project_id,
 coalesce(nullif(m.title,''),nullif(t.title,''),'未命名对话') AS subject,
 coalesce(m.id,t.id) AS subject_id,CASE WHEN m.id IS NULL THEN 'thread' ELSE 'matter' END AS subject_kind,
 (SELECT count(*) FROM events e WHERE e.run_id=r.id AND e.tenant_id=r.tenant_id AND e.space_id=coalesce(m.space_id,t.space_id)
 AND e.source='node:'||r.node_id AND e.kind='run.tool_call') AS tools
 FROM runs r
 LEFT JOIN matters m ON m.id=r.matter_id AND m.tenant_id=r.tenant_id AND m.owner_user_id=?
 LEFT JOIN threads t ON t.id=r.thread_id AND t.tenant_id=r.tenant_id AND t.owner_user_id=?
 LEFT JOIN projects p ON p.id=coalesce(nullif(m.project_id,''),t.project_id) AND p.tenant_id=r.tenant_id
 AND p.space_id=coalesce(m.space_id,t.space_id) AND p.owner_user_id=?
 WHERE r.tenant_id=? AND r.id IN ? AND (m.id IS NOT NULL OR t.id IS NOT NULL)`,
		scope.UserID, scope.UserID, scope.UserID, scope.TenantID, ids).Scan(&rows).Error
	if err != nil {
		return nil, b.store.classifyErr(err)
	}
	return rows, nil
}
