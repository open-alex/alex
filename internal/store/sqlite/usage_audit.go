package sqlite

import (
	"context"
	"time"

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
	err := b.r.WithContext(ctx).Raw(`SELECT r.id AS run_id,coalesce(origin.id,t.id,'') AS thread_id,
 coalesce(nullif(m.source_channel,''),nullif(t.source_channel,''),'unknown') AS source,
 coalesce(p.title,'') AS project,coalesce(p.id,'') AS project_id,
 coalesce(nullif(m.title,''),nullif(t.title,''),
 CASE WHEN t.kind='main' AND t.source_channel='web' AND coalesce(t.origin_mask_id,'')='' THEN '总台主对话' END,
 '未命名对话') AS subject,
 coalesce(m.id,t.id) AS subject_id,CASE WHEN m.id IS NULL THEN 'thread' ELSE 'matter' END AS subject_kind,
 (SELECT count(*) FROM events e WHERE e.run_id=r.id AND e.tenant_id=r.tenant_id AND e.space_id=coalesce(m.space_id,t.space_id)
 AND e.source='node:'||r.node_id AND e.kind='run.tool_call') AS tools
 FROM runs r
 LEFT JOIN matters m ON m.id=r.matter_id AND m.tenant_id=r.tenant_id AND m.owner_user_id=?
 LEFT JOIN threads t ON t.id=r.thread_id AND t.tenant_id=r.tenant_id AND t.owner_user_id=?
 LEFT JOIN threads origin ON origin.id=m.thread_id AND origin.tenant_id=m.tenant_id AND origin.space_id=m.space_id AND origin.owner_user_id=m.owner_user_id
 LEFT JOIN projects p ON p.id=coalesce(nullif(m.project_id,''),t.project_id) AND p.tenant_id=r.tenant_id
 AND p.space_id=coalesce(m.space_id,t.space_id) AND p.owner_user_id=?
 WHERE r.tenant_id=? AND r.id IN ? AND (m.id IS NOT NULL OR t.id IS NOT NULL)`,
		scope.UserID, scope.UserID, scope.UserID, scope.TenantID, ids).Scan(&rows).Error
	if err != nil {
		return nil, b.store.classifyErr(err)
	}
	return rows, nil
}

// UsageWindow bounds the result before loading any text. An owner may
// inspect usage across spaces, never another principal's records.
func (b *repoBundle) UsageWindow(ctx context.Context, scope domain.AuthScope, space string, from, to time.Time, limit int) ([]domain.Run, error) {
	scope, err := requireScope(scope)
	if err != nil {
		return nil, err
	}
	var rows []runRow
	q := b.r.WithContext(ctx).Table("runs r").
		Select(`r.id,r.tenant_id,r.matter_id,r.thread_id,r.node_id,r.harness_instance_id,r.model,r.state,r.error_code,
 r.cache_read_tokens,r.cache_write_tokens,r.resume_requested,r.usage_basis,r.cold_retry,r.tokens_in,r.tokens_out,
 r.cost_usd,r.reported_cost,r.created_at,r.updated_at,r.started_at,r.finished_at`).
		Joins("LEFT JOIN matters m ON m.tenant_id=r.tenant_id AND m.id=r.matter_id AND m.owner_user_id=?", scope.UserID).
		Joins("LEFT JOIN threads t ON t.tenant_id=r.tenant_id AND t.id=r.thread_id AND t.owner_user_id=?", scope.UserID).
		Where("r.tenant_id=? AND r.created_at>=? AND r.created_at<?", scope.TenantID, from.UnixNano(), to.UnixNano()).
		Where("(r.matter_id IS NULL OR r.matter_id='' OR m.id IS NOT NULL) AND (r.thread_id IS NULL OR r.thread_id='' OR t.id IS NOT NULL) AND (t.id IS NOT NULL OR m.id IS NOT NULL)").
		Where("(t.id IS NULL OR m.id IS NULL OR m.space_id=t.space_id)")
	if space != "" {
		q = q.Where("coalesce(m.space_id,t.space_id)=?", space)
	}
	if err := q.Order("r.created_at DESC,r.id DESC").Limit(limit).Find(&rows).Error; err != nil {
		return nil, b.store.classifyErr(err)
	}
	out := make([]domain.Run, 0, len(rows))
	for _, r := range rows {
		out = append(out, mapRun(r))
	}
	return out, nil
}
