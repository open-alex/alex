package store

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/open-alex/alex/internal/domain"
)

// Origin tells whose idea a conversation was and which one it was opened from.
// It is written once, when the conversation begins. Those from before this
// was noted have none, and nobody guesses it for them.
type Origin struct {
	By   string          `json:"by,omitempty"`
	From domain.ThreadID `json:"from,omitempty"`
	// At is the answer in From up to which this conversation knows what was said
	// there. Without it the two only have their subject in common.
	At domain.MessageID `json:"at,omitempty"`
}

var (
	ByOwner    = Origin{By: "owner"}
	ByAlex     = Origin{By: "alex"} // work it found by itself, not work it does for the owner
	BySchedule = Origin{By: "schedule"}
	ByOther    = Origin{By: "other"}
)

var errNoOrigin = errors.New("a new conversation needs to say whose idea it was")

// Origins returns what is known about these conversations.
func (s *Store) Origins(ctx context.Context, ids []domain.ThreadID) (map[domain.ThreadID]Origin, error) {
	raw, err := json.Marshal(ids)
	if err != nil {
		return nil, err
	}
	rows, err := s.reader.QueryContext(ctx, `SELECT id, begun_by, came_from, forked_at FROM threads WHERE id IN (SELECT value FROM json_each(?))`, string(raw))
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	list := map[domain.ThreadID]Origin{}
	for rows.Next() {
		var id domain.ThreadID
		var o Origin
		if err := rows.Scan(&id, &o.By, &o.From, &o.At); err != nil {
			return nil, err
		}
		list[id] = o
	}
	return list, rows.Err()
}
