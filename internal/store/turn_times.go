package store

import (
	"context"
	"encoding/json"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

// instructions.times holds what each attempt at a turn took, the last one at the end. A
// goal's step that another executor takes over stays the same instruction, so there can
// be several. It is only written along with what becomes of the turn anyway.
const (
	TurnReady = "ready_at" // not how long but when, in Unix milliseconds: it may leave from here on
	TurnSent  = "dispatch" // from there until it is sent
)

// TurnTaking is what is known of how long the attempts at a turn took.
type TurnTaking struct {
	ID       string               `json:"turn"`
	ThreadID domain.ThreadID      `json:"thread_id"`
	NodeID   domain.NodeID        `json:"node_id"`
	Harness  string               `json:"harness"`
	Status   string               `json:"status"`
	Attempts []protocol.TurnTimes `json:"attempts"`
}

// LatestTimes lists the turns that were written down last, the latest first. A step of a
// matter is written down when it is planned, which may be long before it runs.
func (s *Store) LatestTimes(ctx context.Context, most int) ([]TurnTaking, error) {
	rows, err := s.reader.QueryContext(ctx, `SELECT i.id,coalesce(json_extract(i.item,'$.thread_id'),''),i.node_id,coalesce(s.harness,''),i.status,i.times
 FROM instructions i LEFT JOIN sessions s ON s.id=i.session_id WHERE i.times<>'' ORDER BY i.rowid DESC LIMIT ?`, most)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	list := []TurnTaking{}
	for rows.Next() {
		var t TurnTaking
		var raw string
		if err := rows.Scan(&t.ID, &t.ThreadID, &t.NodeID, &t.Harness, &t.Status, &raw); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(raw), &t.Attempts); err != nil {
			return nil, err
		}
		list = append(list, t)
	}
	return list, rows.Err()
}
