package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"github.com/open-alex/alex/internal/domain"
)

// FiledByAlex is who put a conversation in a project when what is said there told so.
const FiledByAlex = "alex"

const projectAsked = "project-asked:" // and the conversation

// Filed is the project in which a conversation is listed. It is no more than that: where
// the work is done, what is checked there and which goal it is for go by other records.
// By the owner and without a project it stays in none.
type Filed struct {
	Project string
	By      string
}

// FiledThreads tells where these conversations were put.
func (s *Store) FiledThreads(ctx context.Context, ids []domain.ThreadID) (map[domain.ThreadID]Filed, error) {
	list, err := json.Marshal(ids)
	if err != nil {
		return nil, err
	}
	rows, err := s.reader.QueryContext(ctx, `SELECT id,project_id,project_by FROM threads WHERE project_by<>'' AND id IN (SELECT value FROM json_each(?))`, string(list))
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := map[domain.ThreadID]Filed{}
	for rows.Next() {
		var id domain.ThreadID
		var at Filed
		if err := rows.Scan(&id, &at.Project, &at.By); err != nil {
			return nil, err
		}
		out[id] = at
	}
	return out, rows.Err()
}

// TitleInProject is what a conversation is called that the owner put in a project. Without
// a thread it is one of a device that did not go through Alex.
type TitleInProject struct {
	Thread  domain.ThreadID
	Project string
	Title   string
}

// TitlesInProjects has those that he put there himself, the latest first.
func (s *Store) TitlesInProjects(ctx context.Context, most int) ([]TitleInProject, error) {
	rows, err := s.reader.QueryContext(ctx, `SELECT id,project_id,title,updated_at AS at FROM threads WHERE project_by=?1 AND project_id<>'' AND title<>''
		UNION ALL SELECT '',project_id,title,updated_at FROM device_sessions WHERE project_by=?1 AND project_id<>'' AND title<>'' ORDER BY at DESC LIMIT ?2`, ByOwner.By, most)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []TitleInProject
	for rows.Next() {
		var one TitleInProject
		var at string
		if err := rows.Scan(&one.Thread, &one.Project, &one.Title, &at); err != nil {
			return nil, err
		}
		out = append(out, one)
	}
	return out, rows.Err()
}

// InDefaultProject has the goals that are in a project only because nobody said where.
func (s *Store) InDefaultProject(ctx context.Context) (map[domain.MissionID]bool, error) {
	rows, err := s.reader.QueryContext(ctx, `SELECT mission_id FROM mission_workspace WHERE by_default=1`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := map[domain.MissionID]bool{}
	for rows.Next() {
		var id domain.MissionID
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out[id] = true
	}
	return out, rows.Err()
}

// WasFiled is where a conversation was before it was put elsewhere.
type WasFiled struct {
	ID      domain.ThreadID `json:"id"`
	Project string          `json:"project"`
	By      string          `json:"by"`
}

// FileInProject lists a conversation in a project, or in none, and tells where it was. The
// others about the same matter go along, or it would be in two places. What the owner chose
// nobody else changes, and sql.ErrNoRows says so, as it does if there is no such
// conversation or project.
func (s *Store) FileInProject(ctx context.Context, id domain.ThreadID, to Filed) (was []WasFiled, err error) {
	err = s.inOneGo(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT id,project_id,project_by FROM threads
			WHERE (id=?3 OR topic_id<>'' AND topic_id=(SELECT topic_id FROM threads WHERE id=?3)) AND (?2=?4 OR project_by<>?4)
			AND (?1='' OR EXISTS(SELECT 1 FROM projects WHERE id=?1))`, to.Project, to.By, string(id), ByOwner.By)
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var one WasFiled
			if err := rows.Scan(&one.ID, &one.Project, &one.By); err != nil {
				return err
			}
			was = append(was, one)
		}
		if err := rows.Err(); err != nil {
			return err
		}
		if len(was) == 0 {
			return sql.ErrNoRows
		}
		for _, one := range was {
			if _, err := tx.ExecContext(ctx, `UPDATE threads SET project_id=?,project_by=? WHERE id=?`, to.Project, to.By, string(one.ID)); err != nil {
				return err
			}
		}
		return nil
	})
	return was, err
}

// FileBack puts each of them where it was, and whoever had put it there. sql.ErrNoRows says
// that one of the conversations or projects is gone, and nothing has changed.
func (s *Store) FileBack(ctx context.Context, was []WasFiled) error {
	return s.inOneGo(ctx, func(tx *sql.Tx) error {
		for _, one := range was {
			res, err := tx.ExecContext(ctx, `UPDATE threads SET project_id=?1,project_by=?2 WHERE id=?3 AND (?1='' OR EXISTS(SELECT 1 FROM projects WHERE id=?1))`, one.Project, one.By, string(one.ID))
			if err != nil {
				return err
			}
			if n, err := res.RowsAffected(); err != nil || n == 0 {
				return errors.Join(err, sql.ErrNoRows)
			}
		}
		return nil
	})
}

// MovedIn is a conversation that was put in a project, and where it had been.
type MovedIn struct {
	WasFiled
	To string `json:"to"`
}

// TakeBack takes back what Alex filed by itself, and returns how many it was. The owner has
// seen it and said no, so what had been in no project is kept out of all from now on. What
// has been put elsewhere since stays there.
func (s *Store) TakeBack(ctx context.Context, moved []MovedIn) (n int, err error) {
	err = s.inOneGo(ctx, func(tx *sql.Tx) error {
		for _, one := range moved {
			res, err := tx.ExecContext(ctx, `UPDATE threads SET project_id=coalesce((SELECT id FROM projects WHERE id=?1),''),
				project_by=iif(EXISTS(SELECT 1 FROM projects WHERE id=?1),?2,?5) WHERE id=?3 AND project_id=?4 AND project_by=?6`,
				one.Project, one.By, string(one.ID), one.To, ByOwner.By, FiledByAlex)
			if err != nil {
				return err
			}
			back, err := res.RowsAffected()
			if err != nil {
				return err
			}
			n += int(back)
		}
		return nil
	})
	return n, err
}

// AskForProject reports whether to ask what project a conversation is about, and counts
// it. Upto is all that the question is made of, and none is asked twice. There are three
// for each set of projects.
func (s *Store) AskForProject(ctx context.Context, id domain.ThreadID, upto, projects string) (bool, error) {
	res, err := s.writer.ExecContext(ctx, `INSERT INTO system_state(key,value) SELECT ?1,json_object('times',1,'upto',?2,'among',?3) FROM threads WHERE id=?4 AND project_by=''
		ON CONFLICT(key) DO UPDATE SET value=json_object('times',iif(json_extract(value,'$.among')=?3,json_extract(value,'$.times')+1,1),'upto',?2,'among',?3)
		WHERE json_extract(value,'$.among')<>?3 OR json_extract(value,'$.times')<?5 AND json_extract(value,'$.upto')<>?2`, projectAsked+string(id), upto, projects, string(id), titleTries)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

// RetryProject releases only this unanswered question, never a newer one.
func (s *Store) RetryProject(ctx context.Context, id domain.ThreadID, upto, among string) {
	_, _ = s.writer.ExecContext(ctx, `UPDATE system_state SET value=json_set(value,'$.upto','','$.times',json_extract(value,'$.times')-1)
		WHERE key=? AND json_extract(value,'$.upto')=? AND json_extract(value,'$.among')=?`, projectAsked+string(id), upto, among)
}

// NoteNoProject distinguishes a confident "none" from uncertainty or silence.
func (s *Store) NoteNoProject(ctx context.Context, id domain.ThreadID, upto, among string) bool {
	res, err := s.writer.ExecContext(ctx, `UPDATE system_state SET value=json_set(value,'$.none',1)
		WHERE key=? AND json_extract(value,'$.upto')=? AND json_extract(value,'$.among')=?`, projectAsked+string(id), upto, among)
	if err != nil {
		return false
	}
	n, err := res.RowsAffected()
	return err == nil && n == 1
}

func (s *Store) FoundNoProject(ctx context.Context, id domain.ThreadID, upto, among string) bool {
	var none int
	err := s.reader.QueryRowContext(ctx, `SELECT json_extract(value,'$.none') FROM system_state
		WHERE key=? AND json_extract(value,'$.upto')=? AND json_extract(value,'$.among')=?`, projectAsked+string(id), upto, among).Scan(&none)
	return err == nil && none == 1
}

// FileDispatched applies an explicit project to the new thread alone, without
// allowing a program to refile the rest of its topic.
func (s *Store) FileDispatched(ctx context.Context, id domain.ThreadID, project string) error {
	res, err := s.writer.ExecContext(ctx, `UPDATE threads SET project_id=?1,project_by=?2 WHERE id=?3
		AND EXISTS(SELECT 1 FROM projects WHERE id=?1)`, project, ByOwner.By, id)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		return errors.Join(err, sql.ErrNoRows)
	}
	return nil
}

// ProjectMessages reads just the first request and latest answer even in long
// threads. Prefer the owner's words to a dispatch, and skip operational notices.
func (s *Store) ProjectMessages(ctx context.Context, id domain.ThreadID) (first, answer domain.Message, err error) {
	err = s.reader.QueryRowContext(ctx, `WITH eligible AS NOT MATERIALIZED (
		SELECT rowid AS n,id,sender_type,sender_id,content FROM messages
		WHERE thread_id=? AND recalled=0 AND replaced_by='' AND sender_id<>'handoff' AND content<>''
	), request AS (
		SELECT id,content FROM eligible WHERE sender_type='user' OR (sender_type='system' AND sender_id='hub-control')
		ORDER BY sender_type='user' DESC,n LIMIT 1
	), reply AS (
		SELECT id,content FROM eligible WHERE sender_type='assistant' ORDER BY n DESC LIMIT 1
	)
	SELECT request.id,request.content,coalesce(reply.id,''),coalesce(reply.content,'') FROM request LEFT JOIN reply ON true`, id).
		Scan(&first.ID, &first.Content, &answer.ID, &answer.Content)
	return first, answer, err
}
