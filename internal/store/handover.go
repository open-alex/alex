package store

import (
	"context"
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"

	"github.com/open-alex/alex/internal/domain"
)

// Handovers returns every list of work that was handed over, by the conversation
// it was handed over in.
func (s *Store) Handovers(ctx context.Context) (map[domain.ThreadID]json.RawMessage, error) {
	kept, err := s.SystemStates(ctx, coverageKey(""))
	if err != nil {
		return nil, err
	}
	all := map[domain.ThreadID]json.RawMessage{}
	for id, raw := range kept {
		all[domain.ThreadID(id)] = json.RawMessage(raw)
	}
	return all, nil
}

// LastMessage is the latest one there is, to tell later what was said since.
func (s *Store) LastMessage(ctx context.Context) (id domain.MessageID, err error) {
	err = s.reader.QueryRowContext(ctx, `SELECT COALESCE((SELECT id FROM messages ORDER BY rowid DESC LIMIT 1), '')`).Scan(&id)
	return id, err
}

func (s *Store) HasMessage(ctx context.Context, id domain.MessageID) (there bool, err error) {
	err = s.reader.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM messages WHERE id=?)`, string(id)).Scan(&there)
	return there, err
}

// SaidBefore tells whether one message is older than another. One that is not
// there is older than none.
func (s *Store) SaidBefore(ctx context.Context, a, b domain.MessageID) (older bool, err error) {
	err = s.reader.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM messages a JOIN messages b ON b.id=? WHERE a.id=? AND a.rowid<b.rowid)`, string(b), string(a)).Scan(&older)
	return older, err
}

// OwnerSpoke tells whether the owner said something in a conversation after a
// message, or is about to because it waits there. What Alex says to go on with a
// sentence of his has the mark of that too.
func (s *Store) OwnerSpoke(ctx context.Context, tid domain.ThreadID, after domain.MessageID) (spoke bool, err error) {
	err = s.reader.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM messages m JOIN system_state o ON o.key='owner-word:'||m.id
  WHERE m.thread_id=?1 AND m.sender_type='user' AND m.rowid>COALESCE((SELECT rowid FROM messages WHERE id=?2), 0))
 OR EXISTS(SELECT 1 FROM instructions WHERE source='followup' AND status IN ('held','sending') AND json_extract(item,'$.thread_id')=?1)`, string(tid), string(after)).Scan(&spoke)
	return spoke, err
}

// StepFor finds the instruction given under a number, or the one that went on in
// its place after the device was away. sql.ErrNoRows means it was never given.
func (s *Store) StepFor(ctx context.Context, mid domain.MissionID, number string) (it MissionMailboxItem, err error) {
	var raw string
	err = s.reader.QueryRowContext(ctx, `WITH RECURSIVE line(id) AS (
 SELECT id FROM instructions WHERE source='mission' AND mission_id=?1 AND json_extract(item,'$.request_id')=?2
 UNION SELECT i.id FROM instructions i JOIN line ON i.prior_id=line.id WHERE i.mission_id=?1)
SELECT item FROM instructions WHERE id IN line ORDER BY rowid DESC LIMIT 1`, string(mid), number).Scan(&raw)
	if err == nil {
		err = json.Unmarshal([]byte(raw), &it)
	}
	return it, err
}

// CancelStep takes back an instruction that has not gone out.
func (s *Store) CancelStep(ctx context.Context, mid domain.MissionID, number, why string) error {
	now := nowRFC3339()
	_, err := s.writer.ExecContext(ctx, `UPDATE instructions SET updated_at=?,
 item=json_set(item,'$.status','cancelled','$.processed_at',?,'$.error',?)
 WHERE source='mission' AND mission_id=? AND status='pending' AND delivery='' AND json_extract(item,'$.request_id')=?`, now, now, why, string(mid), number)
	return err
}

// DirectoryHolder is the state of the turn that works in the directory a
// conversation was last at work in, if another conversation does.
func (s *Store) DirectoryHolder(ctx context.Context, tid domain.ThreadID) (status domain.SessionStatus, err error) {
	err = s.reader.QueryRowContext(ctx, `SELECT COALESCE((SELECT s.status FROM instructions i JOIN sessions s ON s.id=i.session_id
 WHERE i.status='in_flight' AND i.delivery IN ('queued','sent') AND s.thread_id<>?1 AND i.exclusive_key<>'' AND i.exclusive_key=(
  SELECT x.exclusive_key FROM sessions z JOIN instructions x ON x.session_id=z.id WHERE z.thread_id=?1 ORDER BY x.rowid DESC LIMIT 1)
 ORDER BY i.delivery='sent' DESC, i.rowid LIMIT 1), '')`, string(tid)).Scan(&status)
	return status, err
}

// HolderIn is the same for work that has no conversation yet: whoever works in one of
// the directories in which it may be done.
func (s *Store) HolderIn(ctx context.Context, at []ProjectFolder) (domain.SessionStatus, error) {
	rows, err := s.reader.QueryContext(ctx, `SELECT i.exclusive_key,s.status FROM instructions i JOIN sessions s ON s.id=i.session_id
 WHERE i.status='in_flight' AND i.delivery IN ('queued','sent') AND i.exclusive_key<>'' ORDER BY i.delivery='sent' DESC, i.rowid`)
	if err != nil {
		return "", err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var key string
		var status domain.SessionStatus
		if err = rows.Scan(&key, &status); err != nil {
			return "", err
		}
		node, root, _ := strings.Cut(key, "|") // see hub.WorkdirLockKey
		if slices.ContainsFunc(at, func(f ProjectFolder) bool {
			rel, err := filepath.Rel(root, f.Path)
			return string(f.NodeID) == node && err == nil && filepath.IsLocal(rel)
		}) {
			return status, nil
		}
	}
	return "", rows.Err()
}
