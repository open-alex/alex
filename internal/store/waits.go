package store

import (
	"context"
	"time"

	"github.com/open-alex/alex/internal/domain"
)

// What work waits for is a trigger of the kind condition, and it stays on record for good
// once that has come. So nobody reads all of them to tell how things stand: he asks for
// those still open and for the ones he has a use for.

// waitEnded also holds for one that ended before a restore, which turns off all of them.
const waitEnded = `(coalesce(last_run_at,'')<>'' OR enabled=0 AND paused_by_restore=0)`

const waitThread = `CASE WHEN json_valid(schedule_expr) THEN coalesce(json_extract(schedule_expr,'$.thread_id'),'') ELSE '' END`
const waitKind = `CASE WHEN json_valid(schedule_expr) THEN coalesce(json_extract(schedule_expr,'$.kind'),'') ELSE '' END`

// OpenWaits lists what has not come yet, and what each of these missions has waited for
// last. The latest comes first.
func (s *Store) OpenWaits(ctx context.Context, missions []domain.MissionID) ([]domain.Trigger, error) {
	return s.triggers(ctx, `WHERE kind='condition' AND (NOT `+waitEnded+` OR id IN (SELECT max(id) FROM triggers
 WHERE kind='condition' AND mission_id<>'' AND mission_id IN (SELECT value FROM json_each(?)) GROUP BY mission_id)) ORDER BY id DESC`, jsonList(missions))
}

// WaitsOf lists the ended waits of these missions and conversations.
func (s *Store) WaitsOf(ctx context.Context, missions []domain.MissionID, threads []domain.ThreadID) ([]domain.Trigger, error) {
	return s.triggers(ctx, `WHERE kind='condition' AND `+waitEnded+` AND (mission_id<>'' AND mission_id IN (SELECT value FROM json_each(?))
 OR `+waitThread+` IN (SELECT value FROM json_each(?))) ORDER BY id DESC`, jsonList(missions), jsonList(threads))
}

// WaitPage lists ended waits, the latest first: all of them, or those of one mission or one
// conversation. The next page is the one before the last of them.
func (s *Store) WaitPage(ctx context.Context, mission domain.MissionID, thread domain.ThreadID, before domain.TriggerID, limit int) ([]domain.Trigger, error) {
	return s.triggers(ctx, `WHERE kind='condition' AND `+waitEnded+` AND (?1='' OR mission_id=?1) AND (?2='' OR `+waitThread+`=?2)
 AND (?3='' OR id<?3) ORDER BY id DESC LIMIT ?4`, mission, thread, before, limit)
}

// EndedWaits is how many there are.
func (s *Store) EndedWaits(ctx context.Context) (n int, err error) {
	err = s.reader.QueryRowContext(ctx, `SELECT count(*) FROM triggers WHERE kind='condition' AND `+waitEnded).Scan(&n)
	return n, err
}

// CommitWait is that a mission waits or has waited for a commit to get into a branch, or
// for a release, which names no commit here.
type CommitWait struct {
	Mission domain.MissionID
	Release bool
	Commit  string
}

// CommitWaits lists each of them once.
func (s *Store) CommitWaits(ctx context.Context) (all []CommitWait, err error) {
	rows, err := s.reader.QueryContext(ctx, `SELECT DISTINCT mission_id, kind='release', CASE kind WHEN 'git' THEN hash ELSE '' END FROM (
 SELECT mission_id, `+waitKind+` AS kind, coalesce(json_extract(CASE WHEN json_valid(schedule_expr) THEN schedule_expr END,'$.commit'),'') AS hash
 FROM triggers WHERE kind='condition') WHERE kind IN ('git','release')`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var w CommitWait
		if err := rows.Scan(&w.Mission, &w.Release, &w.Commit); err != nil {
			return nil, err
		}
		all = append(all, w)
	}
	return all, rows.Err()
}

// LookAtWaits has these waits looked at now rather than at their next minute, and tells
// whether any is to be. It writes nothing else, as another look at one may be under way.
func (s *Store) LookAtWaits(ctx context.Context, ids []domain.TriggerID, now time.Time) (any bool, err error) {
	res, err := s.writer.ExecContext(ctx, `UPDATE triggers SET next_run_at=?1 WHERE id IN (SELECT value FROM json_each(?2))
 AND kind='condition' AND enabled=1 AND paused_by_restore=0 AND julianday(next_run_at)>julianday(?1)`, dueTime(now), jsonList(ids))
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// MissionsNamed reads what a list shows of these missions, without their earlier versions.
func (s *Store) MissionsNamed(ctx context.Context, ids []domain.MissionID) ([]domain.Mission, error) {
	return s.queryMissions(ctx, `WHERE id IN (SELECT value FROM json_each(?))`, jsonList(ids))
}

// ThreadsNamed reads these conversations.
func (s *Store) ThreadsNamed(ctx context.Context, ids []domain.ThreadID) ([]domain.Thread, error) {
	return s.queryThreads(ctx, `SELECT `+threadColumns+` FROM threads WHERE id IN (SELECT value FROM json_each(?))`, jsonList(ids))
}

// StatesNamed is what is kept under these keys.
func (s *Store) StatesNamed(ctx context.Context, keys []string) (map[string]string, error) {
	rows, err := s.reader.QueryContext(ctx, `SELECT key, value FROM system_state WHERE key IN (SELECT value FROM json_each(?))`, jsonList(keys))
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	all := map[string]string{}
	for rows.Next() {
		var key, value string
		if err := rows.Scan(&key, &value); err != nil {
			return nil, err
		}
		all[key] = value
	}
	return all, rows.Err()
}
