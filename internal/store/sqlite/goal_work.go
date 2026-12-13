package sqlite

import (
	"context"
	"encoding/json/v2"
	"time"

	"github.com/open-alex/alex/internal/domain"
)

// GoalWork projects only the first source and the current linked matter. Rank
// gates separately so joins cannot multiply runs or count a shared gate twice.
func (b *repoBundle) GoalWork(ctx context.Context, scope domain.AuthScope, space string, links map[string]string, now time.Time) (map[string]domain.GoalWork, error) {
	if _, err := requireScope(scope); err != nil {
		return nil, err
	}
	out := make(map[string]domain.GoalWork, len(links))
	if len(links) == 0 {
		return out, nil
	}
	raw, err := json.Marshal(links)
	if err != nil {
		return nil, err
	}
	var rows []struct {
		ActiveStates                                                                                     string
		GoalID, OriginThread, OriginEntry, MatterThread, MatterState, RunID, StepID, RunState, GateState string
		PendingGates                                                                                     int
		Successor                                                                                        bool
		GateAt, CreatedAt, FinishedAt                                                                    *int64
	}
	err = b.r.WithContext(ctx).Raw(`WITH selected AS (
 SELECT v.goal_id, j.value AS matter_id, json_extract(v.snapshot,'$.thread') AS origin,
 json_extract(v.snapshot,'$.entry') AS entry
 FROM json_each(?) j JOIN goal_revisions v ON v.goal_id=j.key AND v.revision=1
 WHERE v.tenant_id=? AND v.owner_user_id=? AND v.space_id=?
 ), linked AS (
 SELECT m.id,m.state,m.thread_id FROM matters m JOIN threads t ON t.id=m.thread_id
 AND t.tenant_id=m.tenant_id AND t.space_id=m.space_id AND t.owner_user_id=m.owner_user_id
 WHERE m.tenant_id=? AND m.owner_user_id=? AND m.space_id=? AND coalesce(t.origin_mask_id,'')=''
 AND t.source_channel IN ('web','frontdesk') AND m.id IN (SELECT matter_id FROM selected)
 ), active AS (
 SELECT r.matter_id,json_group_array(r.state ORDER BY r.created_at,r.id) AS active_states
 FROM runs r JOIN linked m ON m.id=r.matter_id WHERE r.tenant_id=? AND r.state IN ?
 AND (coalesce(r.thread_id,'')='' OR r.thread_id=m.thread_id) GROUP BY r.matter_id
 ), decisions AS (
 SELECT g.matter_id,g.updated_at,
 CASE WHEN g.state='open' AND g.expires_at<=? THEN 'expired' ELSE g.state END AS gate_state,
 sum(CASE WHEN g.state='resolving' OR (g.state='open' AND (g.expires_at IS NULL OR g.expires_at>?)) THEN 1 ELSE 0 END)
 OVER (PARTITION BY g.matter_id) AS pending_gates,
 row_number() OVER (PARTITION BY g.matter_id ORDER BY g.updated_at DESC,g.id DESC) AS rank
 FROM gates g JOIN linked m ON m.id=g.matter_id
 WHERE g.tenant_id=? AND g.owner_user_id=? AND g.space_id=?
 )
 SELECT v.goal_id,o.id AS origin_thread,CASE WHEN o.id IS NOT NULL THEN v.entry END AS origin_entry,
 m.thread_id AS matter_thread,m.state AS matter_state,a.active_states,
 r.id AS run_id,r.state AS run_state,r.step_id,r.created_at,r.finished_at,
 EXISTS(SELECT 1 FROM json_each(s.depends_on_json) d JOIN steps prev ON prev.id=d.value
 AND prev.tenant_id=r.tenant_id AND prev.matter_id=m.id AND prev.state='succeeded') AS successor,
 g.gate_state,g.updated_at AS gate_at,g.pending_gates
 FROM selected v LEFT JOIN threads o ON o.id=v.origin AND o.tenant_id=? AND o.owner_user_id=? AND o.space_id=? AND coalesce(o.origin_mask_id,'')=''
 LEFT JOIN linked m ON m.id=v.matter_id
 LEFT JOIN active a ON a.matter_id=m.id
 LEFT JOIN runs r ON r.id=(SELECT x.id FROM runs x WHERE x.tenant_id=? AND x.matter_id=m.id
 AND (coalesce(x.thread_id,'')='' OR x.thread_id=m.thread_id)
 ORDER BY x.created_at DESC,x.id DESC LIMIT 1)
 LEFT JOIN steps s ON s.id=r.step_id AND s.tenant_id=r.tenant_id AND s.matter_id=m.id
 LEFT JOIN decisions g ON g.matter_id=m.id AND g.rank=1`,
		string(raw), scope.TenantID, scope.UserID, space, scope.TenantID, scope.UserID, space, scope.TenantID, liveRunStates, now.UnixNano(), now.UnixNano(),
		scope.TenantID, scope.UserID, space, scope.TenantID, scope.UserID, space, scope.TenantID).Scan(&rows).Error
	if err != nil {
		return nil, b.store.classifyErr(err)
	}
	for _, row := range rows {
		work := domain.GoalWork{OriginThread: row.OriginThread, OriginEntry: row.OriginEntry, MatterThread: row.MatterThread, MatterState: row.MatterState, GateState: row.GateState, PendingGates: row.PendingGates, GateAt: timePtrFromInt64Ptr(row.GateAt), RunCreatedAt: timePtrFromInt64Ptr(row.CreatedAt)}
		if row.ActiveStates != "" {
			if err := json.Unmarshal([]byte(row.ActiveStates), &work.ActiveRunStates); err != nil {
				return nil, err
			}
		}
		if row.RunID != "" {
			work.Execution = &domain.ExecutionHint{ThreadID: row.MatterThread, RunID: row.RunID, State: row.RunState, StepID: row.StepID, MatterState: row.MatterState, Successor: row.Successor, FinishedAt: timePtrFromInt64Ptr(row.FinishedAt)}
		}
		out[row.GoalID] = work
	}
	return out, nil
}
