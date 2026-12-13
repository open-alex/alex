package sqlite

import (
	"context"
	"time"

	"github.com/open-alex/alex/internal/domain"
)

// goalReceiptRuns joins immutable dispatch snapshots, never a goal's latest run.
// A newer successor must not turn the predecessor's receipt back into a live one.
func (b *repoBundle) goalReceiptRuns(ctx context.Context, scope domain.AuthScope, space, main string, ids []string, out map[string]domain.RoutedReply) error {
	var rows []struct{ ID, ThreadID, RunID, State string }
	err := b.r.WithContext(ctx).Raw(`SELECT src.id,t.id AS thread_id,r.id AS run_id, '' AS state
 FROM turns src JOIN threads h ON h.id=src.thread_id AND h.tenant_id=src.tenant_id
 JOIN goal_revisions v ON v.tenant_id=h.tenant_id AND v.owner_user_id=h.owner_user_id AND v.space_id=h.space_id
 AND v.goal_id=json_extract(src.triage_meta_json,'$.goal_refs[0]')
 AND json_extract(v.snapshot,'$.receipt_id')=src.id AND json_extract(v.snapshot,'$.action')='dispatch'
 JOIN runs r ON r.tenant_id=v.tenant_id AND r.id=json_extract(v.snapshot,'$.run_id') AND v.request_id='dispatch:'||r.id AND r.step_id IS NOT NULL
 JOIN matters m ON m.id=r.matter_id AND m.id=json_extract(v.snapshot,'$.matter') AND m.tenant_id=v.tenant_id AND m.owner_user_id=v.owner_user_id AND m.space_id=v.space_id
 JOIN threads t ON t.id=m.thread_id AND t.tenant_id=h.tenant_id AND t.space_id=h.space_id AND t.owner_user_id=h.owner_user_id
 WHERE h.id=? AND h.kind='main' AND h.tenant_id=? AND h.owner_user_id=? AND h.space_id=? AND src.id IN ?
 AND src.origin='web' AND src.source_channel='web' AND coalesce(src.source_actor,'')='' AND json_valid(src.triage_meta_json)
 AND coalesce(h.origin_mask_id,'')='' AND coalesce(t.origin_mask_id,'')='' AND t.source_channel IN ('web','frontdesk')
 UNION ALL
 SELECT src.id,t.id AS thread_id,'' AS run_id,'awaiting_approval' AS state
 FROM turns src JOIN threads h ON h.id=src.thread_id AND h.tenant_id=src.tenant_id
 JOIN gates g ON g.id=json_extract(src.triage_meta_json,'$.goal_pending_gate') AND g.tenant_id=h.tenant_id AND g.owner_user_id=h.owner_user_id AND g.space_id=h.space_id
 JOIN threads t ON t.id=g.thread_id AND t.tenant_id=h.tenant_id AND t.owner_user_id=h.owner_user_id AND t.space_id=h.space_id
 WHERE h.id=? AND h.kind='main' AND h.tenant_id=? AND h.owner_user_id=? AND h.space_id=? AND src.id IN ?
 AND json_valid(src.triage_meta_json) AND src.origin='web' AND src.source_channel='web' AND coalesce(src.source_actor,'')=''
 AND g.state='open' AND g.idempotency_key LIKE 'goal-step:%' AND json_extract(g.evidence_refs_json,'$[0]')='turn:'||src.id
 AND coalesce(h.origin_mask_id,'')='' AND coalesce(t.origin_mask_id,'')='' AND t.source_channel IN ('web','frontdesk')`,
		main, scope.TenantID, scope.UserID, space, ids, main, scope.TenantID, scope.UserID, space, ids).Scan(&rows).Error
	if err != nil {
		return b.store.classifyErr(err)
	}
	for _, row := range rows {
		out[row.ID] = domain.RoutedReply{ThreadID: row.ThreadID, RunID: row.RunID, State: row.State}
	}
	return nil
}

// ExecutionHints projects the last substantive event via the indexed run timeline.
// Transport heartbeats, status writes and wall-clock duration are not progress.
func (b *repoBundle) ExecutionHints(ctx context.Context, scope domain.AuthScope, space string, ids []string) (map[string]domain.ExecutionHint, error) {
	if _, err := requireScope(scope); err != nil {
		return nil, err
	}
	out := make(map[string]domain.ExecutionHint, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	var rows []struct {
		ThreadID, RunID, State, StepID, MatterState, Activity string
		Successor                                             bool
		ActivityAt, FinishedAt                                *int64
	}
	err := b.r.WithContext(ctx).Raw(`SELECT t.id AS thread_id,r.id AS run_id,r.state,r.step_id,m.state AS matter_state,
 r.finished_at,CASE
 WHEN e.kind='run.tool_call' AND e.summary LIKE 'command_execution [%' THEN 'command'
 WHEN e.kind='run.tool_call' AND e.summary LIKE 'file_change [%' THEN 'file_change'
 WHEN e.kind='run.tool_call' AND e.summary LIKE 'mcp_tool_call [%' THEN 'tool'
 ELSE e.kind END AS activity,e.occurred_at AS activity_at,
 EXISTS(SELECT 1 FROM json_each(s.depends_on_json) dep JOIN steps prior ON prior.id=dep.value
 AND prior.tenant_id=r.tenant_id AND prior.matter_id=m.id AND prior.state='succeeded') AS successor
 FROM runs r
 LEFT JOIN matters m ON m.id=r.matter_id AND m.tenant_id=r.tenant_id AND m.owner_user_id=? AND m.space_id=?
 JOIN threads t ON t.id=coalesce(nullif(r.thread_id,''),m.thread_id) AND t.tenant_id=r.tenant_id AND t.owner_user_id=? AND t.space_id=?
 LEFT JOIN steps s ON s.id=r.step_id AND s.matter_id=m.id AND s.tenant_id=r.tenant_id
 LEFT JOIN events e ON e.id=(SELECT ev.id FROM events ev WHERE ev.tenant_id=r.tenant_id AND ev.run_id=r.id
 AND ev.space_id=t.space_id AND ev.source='node:'||r.node_id AND ev.kind IN ('run.message','run.tool_call','run.tool_result','run.artifact')
 AND (ev.kind<>'run.message' OR length(trim(ev.summary))>0)
 ORDER BY ev.occurred_at DESC,ev.id DESC LIMIT 1)
 WHERE r.tenant_id=? AND r.id IN ? AND (coalesce(r.matter_id,'')='' OR m.id IS NOT NULL)`,
		scope.UserID, space, scope.UserID, space, scope.TenantID, ids).Scan(&rows).Error
	if err != nil {
		return nil, b.store.classifyErr(err)
	}
	for _, v := range rows {
		h := domain.ExecutionHint{ThreadID: v.ThreadID, RunID: v.RunID, State: v.State, StepID: v.StepID, MatterState: v.MatterState, Activity: v.Activity, Successor: v.Successor}
		if v.ActivityAt != nil {
			h.ActivityAt = new(time.Unix(0, *v.ActivityAt).UTC())
		}
		if v.FinishedAt != nil {
			h.FinishedAt = new(time.Unix(0, *v.FinishedAt).UTC())
		}
		out[h.RunID] = h
	}
	return out, nil
}
