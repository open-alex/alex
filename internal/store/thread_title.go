package store

import (
	"context"
	"encoding/json"

	"github.com/open-alex/alex/internal/domain"
)

const (
	namedAfter = "named-after:" // and the conversation
	titleAsked = "title-asked:" // and the conversation
	titleTries = 3
)

// byItself holds for a conversation in no mission, or in one that still goes by the same
// words and that Alex opened, for a change made there or for something that is to wait.
// What waits has a goal of its own words. One that he set is called by its goal. It is
// about threads.
const byItself = `(mission_id='' OR EXISTS(SELECT 1 FROM missions m JOIN mission_revisions r ON r.id=m.current_revision_id
	WHERE m.id=threads.mission_id AND m.title=threads.title AND (r.author_id='coordinator' OR instr(r.goal,rtrim(m.title,'.…'))<>1)))`

// AskForTitle reports whether a conversation is worth one more question for its
// title, and counts it. There are three, and none is asked twice after the same
// last message.
func (s *Store) AskForTitle(ctx context.Context, id domain.ThreadID, last domain.MessageID) (bool, error) {
	res, err := s.writer.ExecContext(ctx, `INSERT INTO system_state(key,value) SELECT ?,json_object('times',1,'upto',?) FROM threads WHERE id=? AND `+byItself+`
		ON CONFLICT(key) DO UPDATE SET value=json_object('times',json_extract(value,'$.times')+1,'upto',json_extract(excluded.value,'$.upto'))
		WHERE json_extract(value,'$.times')<? AND json_extract(value,'$.upto')<>json_extract(excluded.value,'$.upto')`, titleAsked+string(id), string(last), string(id), titleTries)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

// NameThread gives a conversation a title made of messages in it, in place of
// the one it had. What Alex opened for a change made there gets it as well. Nothing
// happens if that has changed since, if the conversation joined another mission or if
// one of the messages was taken back. It keeps its place in the list.
func (s *Store) NameThread(ctx context.Context, id domain.ThreadID, of []domain.MessageID, from, to string) (bool, error) {
	made, err := json.Marshal(of)
	if err != nil {
		return false, err
	}
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback() }()
	res, err := tx.ExecContext(ctx, `UPDATE threads SET title=? WHERE id=? AND title=? AND `+byItself+`
		AND NOT EXISTS(SELECT 1 FROM messages WHERE recalled=1 AND id IN (SELECT value FROM json_each(?)))`, to, string(id), from, string(made))
	if err != nil {
		return false, err
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		return false, err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE missions SET title=? WHERE id=(SELECT mission_id FROM threads WHERE id=?)`, to, string(id)); err != nil {
		return false, err
	}
	if _, err = tx.ExecContext(ctx, `INSERT OR REPLACE INTO system_state(key,value) VALUES(?,json_object('to',?,'of',json(?)))`, namedAfter+string(id), to, string(made)); err != nil {
		return false, err
	}
	return true, tx.Commit()
}

// NameChange calls what Alex opened for one change by the line of its commit, if it still
// goes by the words that asked for it. The first in a conversation shares the name of that.
func (s *Store) NameChange(ctx context.Context, id domain.MissionID, title string) error {
	_, err := s.writer.ExecContext(ctx, `UPDATE missions SET title=? WHERE id=?
		AND title=(SELECT goal FROM mission_revisions WHERE id=current_revision_id AND author_id='coordinator')
		AND NOT EXISTS(SELECT 1 FROM threads WHERE mission_id=missions.id AND title=missions.title)`, title, string(id))
	return err
}

// NamedAfter reports whether a conversation goes by a name made of that message.
func (s *Store) NamedAfter(ctx context.Context, id domain.ThreadID, m domain.MessageID) (named bool, err error) {
	err = s.reader.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM threads t JOIN system_state n ON n.key=? AND json_extract(n.value,'$.to')=t.title, json_each(n.value,'$.of') o
		WHERE t.id=? AND o.value=?)`, namedAfter+string(id), string(id), string(m)).Scan(&named)
	return named, err
}
