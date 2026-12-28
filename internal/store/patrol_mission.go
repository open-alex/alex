package store

import (
	"context"
	"database/sql"
	"encoding/json"

	"github.com/open-alex/alex/internal/domain"
)

// A manual investigation keeps its initial counts, not a copy of the private
// messages. A later patrol can link to it even when a different turn failed.
type PatrolBaseline struct {
	Mission domain.MissionID `json:"mission_id"`
	Events  int              `json:"events"`
	Threads int              `json:"threads"`
}

const patrolMissionKey = "patrol-mission:"

// Saved investigations remain reachable when an error falls below the top
// three or its last occurrence leaves the window.
type PatrolInvestigation struct {
	Key      string               `json:"-"`
	Title    string               `json:"title"`
	Status   domain.MissionStatus `json:"status"`
	Baseline PatrolBaseline       `json:"baseline"`
}

func (s *Store) PatrolMissions(ctx context.Context) ([]PatrolInvestigation, error) {
	rows, err := s.reader.QueryContext(ctx, `SELECT substr(k.key,length(?1)+1),k.value,m.title,m.status
 FROM system_state k JOIN missions m ON m.id=json_extract(k.value,'$.mission_id')
 WHERE k.key GLOB 'patrol-mission:*' ORDER BY m.created_at DESC,m.id`, patrolMissionKey)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var list []PatrolInvestigation
	for rows.Next() {
		var r PatrolInvestigation
		var raw string
		if err := rows.Scan(&r.Key, &raw, &r.Title, &r.Status); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(raw), &r.Baseline); err != nil {
			return nil, err
		}
		list = append(list, r)
	}
	return list, rows.Err()
}

// CreatePatrolMission stores both records atomically. The unique source
// prevents duplicate missions even if two tabs confirm the same operation.
func (s *Store) CreatePatrolMission(ctx context.Context, key string, baseline PatrolBaseline, m domain.Mission, goal string, constraints, checks []string) (domain.Mission, error) {
	created, _, err := s.createMission(ctx, m, goal, constraints, checks, "owner", "", func(tx *sql.Tx, id domain.MissionID) error {
		baseline.Mission = id
		b, err := json.Marshal(baseline)
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, "INSERT INTO system_state(key,value) VALUES(?,?)", patrolMissionKey+key, string(b))
		return err
	})
	return created, err
}
