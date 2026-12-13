package sqlite

import (
	"context"
	"encoding/json/v2"
	"time"

	"github.com/open-alex/alex/internal/domain"
)

type goalRow struct {
	TenantID, OwnerUserID, SpaceID, GoalID, EntryID, RequestID, Digest, Snapshot string
	Revision                                                                     int
	CreatedAt                                                                    int64
}

func (goalRow) TableName() string { return "goal_revisions" }

const goalScope = "tenant_id = ? AND owner_user_id = ? AND space_id = ?"

func (b *repoBundle) GoalList(ctx context.Context, scope domain.AuthScope, space, id string, before int) ([]domain.GoalRevision, error) {
	if _, err := requireScope(scope); err != nil {
		return nil, err
	}
	q := b.r.WithContext(ctx).Model(&goalRow{}).Where(goalScope, scope.TenantID, scope.UserID, space)
	if id != "" {
		q = q.Where("goal_id = ?", id)
		if before > 0 {
			q = q.Where("revision < ?", before)
		}
		q = q.Order("revision DESC").Limit(50)
	} else {
		q = q.Where("NOT EXISTS (SELECT 1 FROM goal_revisions AS n WHERE n.tenant_id=goal_revisions.tenant_id AND n.owner_user_id=goal_revisions.owner_user_id AND n.space_id=goal_revisions.space_id AND n.goal_id=goal_revisions.goal_id AND n.revision>goal_revisions.revision)").Order("created_at DESC, goal_id DESC")
	}
	// The first recorded time is immutable even when the first revision
	// predates the started field or falls outside this history page.
	var rows []struct{ Snapshot, FirstRecorded string }
	if err := q.Select(`snapshot, (SELECT json_extract(origin.snapshot,'$.recorded')
 FROM goal_revisions origin WHERE origin.tenant_id=goal_revisions.tenant_id
 AND origin.owner_user_id=goal_revisions.owner_user_id AND origin.space_id=goal_revisions.space_id
 AND origin.goal_id=goal_revisions.goal_id AND origin.revision=1) AS first_recorded`).Find(&rows).Error; err != nil {
		return nil, b.store.classifyErr(err)
	}
	result := make([]domain.GoalRevision, len(rows))
	for i, row := range rows {
		if err := json.Unmarshal([]byte(row.Snapshot), &result[i]); err != nil {
			return nil, err
		}
		result[i].Started = row.FirstRecorded
	}
	return result, nil
}
func (b *repoBundle) GoalDigest(ctx context.Context, scope domain.AuthScope, space, key string) (string, error) {
	if _, err := requireScope(scope); err != nil {
		return "", err
	}
	var r goalRow
	err := b.r.WithContext(ctx).Select("digest").Where(goalScope, scope.TenantID, scope.UserID, space).Where("request_id = ?", key).Limit(1).Find(&r).Error
	return r.Digest, b.store.classifyErr(err)
}
func (b *repoBundle) AppendGoals(ctx context.Context, scope domain.AuthScope, space, key, digest string, goals []domain.GoalRevision) error {
	if _, err := requireScope(scope); err != nil {
		return err
	}
	rows := make([]goalRow, 0, len(goals))
	for _, g := range goals {
		data, err := json.Marshal(g)
		if err != nil {
			return err
		}
		var entry string
		if g.Action == "share" {
			entry = g.Entry
		}
		rows = append(rows, goalRow{EntryID: entry, TenantID: scope.TenantID, OwnerUserID: scope.UserID, SpaceID: space, RequestID: key, Digest: digest, Snapshot: string(data), GoalID: g.Id, Revision: g.Version, CreatedAt: time.Now().UnixNano()})
	}
	return b.store.classifyErr(b.w.WithContext(ctx).CreateInBatches(rows, 50).Error)
}

func (b *repoBundle) SharedGoalEntries(ctx context.Context, scope domain.AuthScope, space, id string, entries []string) ([]string, error) {
	if _, err := requireScope(scope); err != nil {
		return nil, err
	}
	var existing []string
	err := b.r.WithContext(ctx).Model(&goalRow{}).Where(goalScope, scope.TenantID, scope.UserID, space).Where("goal_id=? AND entry_id IN ?", id, entries).Pluck("entry_id", &existing).Error
	return existing, b.store.classifyErr(err)
}

// GoalDispatch reads the immutable dispatch snapshot by indexed request key.
func (b *repoBundle) GoalDispatch(ctx context.Context, scope domain.AuthScope, space, run string) (domain.GoalRevision, error) {
	var g domain.GoalRevision
	if _, err := requireScope(scope); err != nil {
		return g, err
	}
	var row goalRow
	err := b.r.WithContext(ctx).Where(goalScope, scope.TenantID, scope.UserID, space).Where("request_id = ?", "dispatch:"+run).Limit(1).Find(&row).Error
	if err != nil {
		return g, b.store.classifyErr(err)
	}
	if row.Snapshot == "" {
		return g, nil
	}
	if err := json.Unmarshal([]byte(row.Snapshot), &g); err != nil {
		return g, err
	}
	if g.RunID != run || g.Action != "dispatch" {
		return domain.GoalRevision{}, nil
	}
	return g, nil
}

// GoalImportRows finds earlier confirmations in immutable revisions, not
// just the latest title and cycle of a goal.
func (b *repoBundle) GoalImportRows(ctx context.Context, scope domain.AuthScope, space, turn string) (map[string][]int, error) {
	if _, err := requireScope(scope); err != nil {
		return nil, err
	}
	var rows []struct {
		GoalID   string
		Position int
	}
	err := b.r.WithContext(ctx).Raw(`SELECT goal_id,json_extract(snapshot,'$.import_row') AS position
 FROM goal_revisions WHERE tenant_id=? AND owner_user_id=? AND space_id=?
 AND json_extract(snapshot,'$.import_turn')=? AND json_extract(snapshot,'$.import_row') IS NOT NULL`, scope.TenantID, scope.UserID, space, turn).Scan(&rows).Error
	if err != nil {
		return nil, b.store.classifyErr(err)
	}
	items := make(map[string][]int, len(rows))
	for _, row := range rows {
		items[row.GoalID] = append(items[row.GoalID], row.Position)
	}
	return items, nil
}
