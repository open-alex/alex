package store

import (
	"context"
	"database/sql"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

// ImportedLine is something said in a registered session, and its place in it.
type ImportedLine struct {
	N int `json:"n"`
	protocol.SpokenLine
}

// WordsToImport lists the sessions of a device that went on since they were
// imported, or never were, the latest first.
func (s *Store) WordsToImport(ctx context.Context, node domain.NodeID) (list []protocol.DeviceSession, err error) {
	rows, err := s.reader.QueryContext(ctx, `SELECT source,session_id,updated_at FROM device_sessions WHERE node_id=? AND words_of<>updated_at ORDER BY updated_at DESC`, node)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var one protocol.DeviceSession
		var updated string
		if err = rows.Scan(&one.Source, &one.ID, &updated); err != nil {
			return nil, err
		}
		one.Updated = parseTime(updated)
		list = append(list, one)
	}
	return list, rows.Err()
}

// SaveSessionWords puts what was said in the place of what was here. Without any
// lines it only notes why there are none, and what was imported before stays.
func (s *Store) SaveSessionWords(ctx context.Context, node domain.NodeID, of protocol.DeviceSession, said []protocol.SpokenLine, note string) error {
	return s.inOneGo(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE device_sessions SET words_of=?,words_note=? WHERE node_id=? AND source=? AND session_id=?`, timeText(of.Updated), note, node, of.Source, of.ID)
		if err != nil || len(said) == 0 {
			return err
		}
		if n, err := res.RowsAffected(); err != nil || n == 0 { // it is not registered any more
			return err
		}
		if _, err = tx.ExecContext(ctx, `DELETE FROM device_session_words WHERE node_id=? AND source=? AND session_id=?`, node, of.Source, of.ID); err != nil {
			return err
		}
		put, err := tx.PrepareContext(ctx, `INSERT INTO device_session_words(node_id,source,session_id,n,mine,at,text) VALUES(?,?,?,?,?,?,?)`)
		if err != nil {
			return err
		}
		defer func() { _ = put.Close() }()
		for i, line := range said {
			if _, err = put.ExecContext(ctx, node, of.Source, of.ID, i+1, line.Mine, timeText(line.At), line.Text); err != nil {
				return err
			}
		}
		return nil
	})
}

// SessionWords gives the last lines before a place, or the last of all, from old to new.
func (s *Store) SessionWords(ctx context.Context, node domain.NodeID, source, id string, before, limit int) ([]ImportedLine, error) {
	list := []ImportedLine{}
	rows, err := s.reader.QueryContext(ctx, `SELECT * FROM (SELECT n,mine,at,text FROM device_session_words WHERE node_id=?1 AND source=?2 AND session_id=?3 AND (?4<=0 OR n<?4) ORDER BY n DESC LIMIT ?5) ORDER BY n`, node, source, id, before, limit)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var one ImportedLine
		var at string
		if err = rows.Scan(&one.N, &one.Mine, &at, &one.Text); err != nil {
			return nil, err
		}
		one.At = parseTime(at)
		list = append(list, one)
	}
	return list, rows.Err()
}
