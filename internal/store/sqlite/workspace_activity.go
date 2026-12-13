package sqlite

import (
	"context"
	"time"

	"github.com/open-alex/alex/internal/domain"
)

// WorkspaceActivity reads the current facts in one snapshot. Join both
// conversation turns and planned steps; a step may have no thread_id on the run.
func (b *repoBundle) WorkspaceActivity(ctx context.Context, scope domain.AuthScope, space string, now time.Time) ([]domain.WorkspaceActivity, error) {
	scope, err := requireScope(scope)
	if err != nil {
		return nil, err
	}
	rows := make([]domain.WorkspaceActivity, 0)
	err = b.r.WithContext(ctx).Raw(`WITH available AS (
 SELECT t.id,t.kind,t.title,m.id AS matter_id,m.title AS matter_title,m.state AS matter_state,
 t.source_channel LIKE 'system:%' OR coalesce(m.source_channel,'') LIKE 'system:%' AS background
 FROM threads t LEFT JOIN matters m ON m.thread_id=t.id AND m.space_id=t.space_id AND m.tenant_id=t.tenant_id AND m.owner_user_id=t.owner_user_id
 WHERE t.tenant_id=? AND t.owner_user_id=? AND t.space_id=? AND coalesce(t.origin_mask_id,'')=''
 ), active AS (
 SELECT a.id,r.state,r.updated_at FROM runs r JOIN available a ON a.matter_id=r.matter_id
 WHERE r.tenant_id=? AND r.state IN ?
 UNION ALL
 SELECT a.id,r.state,r.updated_at FROM runs r JOIN available a ON a.id=r.thread_id
 WHERE r.tenant_id=? AND coalesce(r.matter_id,'')='' AND r.state IN ?
 ), approvals AS (
 SELECT distinct a.id FROM available a JOIN gates g ON (g.matter_id=a.matter_id OR (coalesce(g.matter_id,'')='' AND g.thread_id=a.id))
 WHERE g.tenant_id=? AND g.owner_user_id=? AND g.space_id=? AND g.state='open' AND (g.expires_at IS NULL OR g.expires_at>?)
 ), queued AS (
 SELECT DISTINCT thread_id AS id FROM thread_inbox WHERE tenant_id=? AND status='queued'
 )
 SELECT a.id,a.kind,coalesce(nullif(a.matter_title,''),a.title) AS title,coalesce(a.matter_state,'') AS state,
 a.background,p.id IS NOT NULL AS approval,q.id IS NOT NULL AS queued,
 coalesce(group_concat(r.state,','),'') AS phases,coalesce(max(r.updated_at),0) AS last_update,
 (SELECT state FROM runs WHERE tenant_id=? AND matter_id=a.matter_id ORDER BY created_at DESC,id DESC LIMIT 1) AS latest
 FROM available a LEFT JOIN active r ON r.id=a.id LEFT JOIN approvals p ON p.id=a.id LEFT JOIN queued q ON q.id=a.id
 WHERE p.id IS NOT NULL OR r.id IS NOT NULL OR q.id IS NOT NULL OR a.matter_state NOT IN ('done','canceled')
 GROUP BY a.id ORDER BY approval DESC,last_update DESC,a.id DESC`,
		scope.TenantID, scope.UserID, space, scope.TenantID, liveRunStates, scope.TenantID, liveRunStates, scope.TenantID, scope.UserID, space, now.UnixNano(), scope.TenantID, scope.TenantID).Scan(&rows).Error
	if err != nil {
		return nil, b.store.classifyErr(err)
	}
	return rows, nil
}
