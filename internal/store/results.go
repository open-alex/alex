package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/domain"
)

// Result is one thing the owner wanted and can check off, with what was made for it. A
// conversation can bring about several, and one can take several conversations. What is made
// while a goal is set belongs to that goal, and to no other.
type Result struct {
	ID      string           `json:"id"`
	Title   string           `json:"title"`
	Summary string           `json:"summary,omitempty"`    // what is achieved, in a sentence
	Said    string           `json:"said,omitempty"`       // his own words that it began with, not a bare "go on"
	Thread  domain.ThreadID  `json:"thread_id"`            // the conversation that it began in
	Mission domain.MissionID `json:"mission_id,omitempty"` // the goal that it belongs to, if there is one
	Closed  string           `json:"closed,omitempty"`     // by his word: ResultDone or ResultDropped
	Guessed bool             `json:"-"`                    // generated for a product, not a separately named result
	Reached bool             `json:"-"`                    // the mission is completed
	Made    bool             `json:"-"`                    // something came of it
	Project string           `json:"project_id,omitempty"`
	At      time.Time        `json:"at"`
	Changed time.Time        `json:"changed_at"`

	Threads  []ResultThread `json:"threads"`
	Products []Product      `json:"products"`
}

type ResultThread struct {
	ID    domain.ThreadID `json:"id"`
	Title string          `json:"title"`
}

const (
	ResultDone    = "done"
	ResultDropped = "dropped"
)

var ErrNoResult = errors.New("no such result")

func (s *Store) migrateResults(ctx context.Context) error {
	if err := s.ensureColumn(ctx, "products", "result_id", `ALTER TABLE products ADD COLUMN result_id TEXT NOT NULL DEFAULT ''`); err != nil {
		return err
	}
	if err := s.ensureColumn(ctx, "products", "before_asset", `ALTER TABLE products ADD COLUMN before_asset TEXT NOT NULL DEFAULT ''`); err != nil {
		return err
	}
	if err := s.ensureColumn(ctx, "products", "unpushed", `ALTER TABLE products ADD COLUMN unpushed INTEGER NOT NULL DEFAULT 0`); err != nil {
		return err
	}
	// guessed is for one that nobody named: it is there because something was made, and goes
	// away when that turns out to belong to another. What is on record from before has one
	// for each conversation, as nobody can tell any more what belonged together. Which goal an
	// old one was for is known only from its products. Without one of them that says so it has none.
	_, err := s.writer.ExecContext(ctx, `
 CREATE TABLE IF NOT EXISTS results(
   id TEXT PRIMARY KEY, title TEXT NOT NULL, summary TEXT NOT NULL DEFAULT '', thread_id TEXT NOT NULL, message_id TEXT NOT NULL DEFAULT '',
   mission_id TEXT NOT NULL DEFAULT '', closed TEXT NOT NULL DEFAULT '', guessed INTEGER NOT NULL DEFAULT 0, created_at TEXT NOT NULL, changed_at TEXT NOT NULL
 );
 CREATE INDEX IF NOT EXISTS idx_results_thread ON results(thread_id);
 CREATE INDEX IF NOT EXISTS idx_products_result ON products(result_id);
 INSERT OR IGNORE INTO results(id,title,thread_id,guessed,created_at,changed_at)
  SELECT 'res_'||t.id, coalesce(nullif(t.title,''),min(p.title)), t.id, 1, min(p.created_at), max(p.changed_at)
  FROM products p JOIN threads t ON t.id=p.thread_id WHERE p.result_id='' GROUP BY t.id;
 UPDATE products SET result_id='res_'||thread_id WHERE result_id='' AND EXISTS(SELECT 1 FROM results WHERE id='res_'||products.thread_id);
 CREATE INDEX IF NOT EXISTS idx_results_mission ON results(mission_id) WHERE mission_id<>'';
 UPDATE results SET mission_id=g.goal FROM (SELECT result_id,min(mission_id) goal FROM products WHERE result_id<>'' AND mission_id<>'' GROUP BY result_id HAVING count(DISTINCT mission_id)=1) g
  WHERE results.id=g.result_id AND results.mission_id='' AND NOT EXISTS(SELECT 1 FROM system_state WHERE key='results_of_goals');
 INSERT OR IGNORE INTO system_state(key,value) VALUES('results_of_goals','1');`)
	if err != nil {
		return fmt.Errorf("create results: %w", err)
	}
	return nil
}

// NamedResult is what the executor calls the result that its products belong to.
type NamedResult struct{ ID, Title, Summary string }

// ResultFor finds the result that something made in a conversation belongs to, or begins
// one. An ID may be that of another conversation. Without a name it is the one that this
// turn is about already. It belongs to the goal of the conversation, unless it has one: what
// goes by the same title under another goal is another result.
func (s *Store) ResultFor(ctx context.Context, named NamedResult, tid domain.ThreadID, msg domain.MessageID, fallback string, now time.Time) (string, error) {
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer func() { _ = tx.Rollback() }()
	at := dueTime(now)
	var id string
	var goal domain.MissionID
	if err = tx.QueryRowContext(ctx, `SELECT mission_id FROM threads WHERE id=?`, tid).Scan(&goal); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}
	switch {
	case named.ID != "":
		err = tx.QueryRowContext(ctx, `SELECT id FROM results WHERE id=?`, named.ID).Scan(&id)
		if errors.Is(err, sql.ErrNoRows) {
			return "", ErrNoResult
		}
	case named.Title != "":
		err = tx.QueryRowContext(ctx, `SELECT id FROM results r WHERE title=?1 AND (thread_id=?2 OR EXISTS(SELECT 1 FROM products WHERE result_id=r.id AND thread_id=?2)) AND (?3='' OR mission_id IN ('',?3)) ORDER BY changed_at DESC LIMIT 1`, named.Title, tid, goal).Scan(&id)
	default:
		err = tx.QueryRowContext(ctx, `SELECT r.id FROM results r JOIN products p ON p.result_id=r.id WHERE p.thread_id=?1 AND p.message_id=?2 AND ?2<>'' ORDER BY p.changed_at DESC,p.rowid DESC LIMIT 1`, tid, msg).Scan(&id)
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}
	if id == "" && named.ID == "" { // what he set up himself, and nothing came of yet, is what this is for. It keeps his name
		err = tx.QueryRowContext(ctx, `SELECT id FROM results r WHERE mission_id=? AND `+setUp+` AND closed='' AND NOT EXISTS(SELECT 1 FROM products WHERE result_id=r.id)`, goal).Scan(&id)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return "", err
		}
		if id != "" {
			named.Title = ""
			if _, err = tx.ExecContext(ctx, `UPDATE results SET thread_id=? WHERE id=? AND thread_id=''`, tid, id); err != nil {
				return "", err
			}
		}
	}
	if id == "" {
		id = domain.NewID("res")
		title, guessed := named.Title, named.Title == ""
		if guessed {
			title = fallback
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO results(id,title,summary,thread_id,message_id,mission_id,guessed,created_at,changed_at) VALUES(?,?,?,?,?,?,?,?,?)`, id, title, named.Summary, tid, msg, goal, guessed, at, at)
	} else {
		// What goes on after he was done with it is open again.
		_, err = tx.ExecContext(ctx, `UPDATE results SET title=coalesce(nullif(?2,''),title),summary=coalesce(nullif(?3,''),summary),guessed=guessed*(?2=''),closed='',changed_at=?4,mission_id=coalesce(nullif(mission_id,''),?5) WHERE id=?1`, id, named.Title, named.Summary, at, goal)
	}
	if err != nil {
		return "", err
	}
	return id, tx.Commit()
}

// SetUpResult is for a goal that he has written down himself, before anybody is at it.
func (s *Store) SetUpResult(ctx context.Context, m domain.Mission, tid domain.ThreadID, now time.Time) error {
	at := dueTime(now)
	_, err := s.writer.ExecContext(ctx, `INSERT INTO results(id,title,thread_id,mission_id,created_at,changed_at) VALUES(?,?,?,?,?,?)`, domain.NewID("res"), m.Title, tid, m.ID, at, at)
	return err
}

// ChangeResult is his word on a result: another name, or that he is done with it.
func (s *Store) ChangeResult(ctx context.Context, id string, title, closed *string, now time.Time) error {
	res, err := s.writer.ExecContext(ctx, `UPDATE results SET title=coalesce(?2,title),guessed=guessed*(?2 IS NULL),closed=coalesce(?3,closed),changed_at=CASE WHEN ?3 IS NULL THEN changed_at ELSE ?4 END WHERE id=?1`, id, title, closed, dueTime(now))
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNoResult
	}
	return nil
}

// What is only what he set up goes out of his lists with the mission that he deletes.
const notPutAway = ` AND NOT EXISTS(SELECT 1 FROM missions m WHERE m.id=r.mission_id AND ` + missionState + `='archived' AND NOT EXISTS(SELECT 1 FROM products WHERE result_id=r.id))`

const (
	// One that he wrote down as a goal himself, before anybody was at it.
	setUp = `r.mission_id<>'' AND r.message_id=''`
	// What others brought about is not his.
	hisResults = ` FROM results r LEFT JOIN threads t ON t.id=r.thread_id WHERE (r.thread_id='' OR ` + hisOwn + `)` + notPutAway
	// His words that one began with.
	resultSaid = `coalesce((SELECT content FROM messages m WHERE m.thread_id=r.thread_id AND m.sender_type='user' AND m.sender_id<>'handoff' AND m.recalled=0 AND m.content<>'' AND coalesce(m.external_msg_id,'') NOT LIKE 'pick\_%' ESCAPE '\'
    AND m.rowid<=coalesce((SELECT rowid FROM messages WHERE id=r.message_id),(SELECT min(rowid) FROM messages WHERE thread_id=r.thread_id AND sender_type='user')) ORDER BY length(m.content)<8,m.rowid DESC LIMIT 1),'')`
	// The conversations of each: where it began, where something was made for it, and for one that he set up all that are at the goal.
	resultIn = `(SELECT id result,thread_id thread FROM results UNION SELECT r.id,t.id FROM results r JOIN threads t ON t.mission_id=r.mission_id WHERE ` + setUp + `
 UNION SELECT result_id,thread_id FROM products WHERE result_id<>'')`
)

// Results reads whole ones by their IDs, the latest first.
func (s *Store) Results(ctx context.Context, ids ...string) ([]Result, error) {
	const these = `SELECT value FROM json_each(?1)`
	return s.results(ctx, resultSaid, ` AND r.id IN (`+these+`)`, productFields, these, jsonList(ids))
}

// ResultOutlines are all of them, the latest first, to tell how far each is. The long texts
// are left out, and so are the products and the conversations of those that he has closed.
func (s *Store) ResultOutlines(ctx context.Context) ([]Result, error) {
	return s.results(ctx, `''`, ``, `'',thread_id,'','',message_id,kind,'','','','','','','','[]',0,0,0,'','',state,0,'','','','',created_at,changed_at,result_id,'',0`, `SELECT id FROM results WHERE closed=''`, `[]`)
}

// results reads his results where that holds, with these fields of the products and with
// the conversations of those that parts selects.
func (s *Store) results(ctx context.Context, said, where, fields, parts, ids string) ([]Result, error) {
	rows, err := s.reader.QueryContext(ctx, `SELECT r.id,r.title,r.summary,r.thread_id,r.mission_id,r.closed,EXISTS(SELECT 1 FROM missions m WHERE m.id=r.mission_id AND m.status='completed'),EXISTS(SELECT 1 FROM products WHERE result_id=r.id),coalesce(t.project_id,''),r.created_at,r.changed_at,`+said+hisResults+where+` ORDER BY r.changed_at DESC,r.rowid DESC`, ids)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []Result
	at := map[string]int{}
	for rows.Next() {
		var r Result
		var begun, changed string
		if err = rows.Scan(&r.ID, &r.Title, &r.Summary, &r.Thread, &r.Mission, &r.Closed, &r.Reached, &r.Made, &r.Project, &begun, &changed, &r.Said); err != nil {
			return nil, err
		}
		r.At, r.Changed, r.Said, r.Threads, r.Products = parseTime(begun), parseTime(changed), publicMessageText(r.Said), []ResultThread{}, []Product{}
		at[r.ID] = len(out)
		out = append(out, r)
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	made, err := s.products(ctx, fields, `WHERE result_id IN (`+parts+`)`, ids)
	if err != nil {
		return nil, err
	}
	for _, p := range made {
		if i, ok := at[p.Result]; ok {
			out[i].Products = append(out[i].Products, p)
		}
	}
	names, err := s.reader.QueryContext(ctx, `SELECT result,t.id,t.title FROM `+resultIn+` JOIN threads t ON t.id=thread WHERE result IN (`+parts+`) ORDER BY 2`, ids)
	if err != nil {
		return nil, err
	}
	defer func() { _ = names.Close() }()
	for names.Next() {
		var res string
		var t ResultThread
		if err = names.Scan(&res, &t.ID, &t.Title); err != nil {
			return nil, err
		}
		if i, ok := at[res]; ok {
			out[i].Threads = append(out[i].Threads, t)
		}
	}
	return out, names.Err()
}

// CountResults is how many he has. What he dropped is not on his list.
func (s *Store) CountResults(ctx context.Context) (n int, err error) {
	err = s.reader.QueryRowContext(ctx, `SELECT count(*)`+hisResults+` AND r.closed<>'dropped'`).Scan(&n)
	return n, err
}

// ResultsWith finds the ones with these words in a name, in what is said of them, in a
// commit or in his own words.
func (s *Store) ResultsWith(ctx context.Context, words string) (ids map[string]bool, err error) {
	rows, err := s.reader.QueryContext(ctx, `WITH made AS (SELECT result_id,group_concat(title||' '||note||' '||commit_id,' ') words FROM products GROUP BY result_id),
 names AS (SELECT result,group_concat(title,' ') words FROM `+resultIn+` JOIN threads ON id=thread GROUP BY result)
 SELECT r.id,r.title||' '||r.summary,`+resultSaid+`,coalesce((SELECT words FROM made WHERE result_id=r.id),'')||' '||coalesce((SELECT words FROM names WHERE result=r.id),'')`+hisResults)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	ids = map[string]bool{}
	for rows.Next() {
		var id, name, said, made string
		if err = rows.Scan(&id, &name, &said, &made); err != nil {
			return nil, err
		}
		if strings.Contains(strings.ToLower(name+" "+publicMessageText(said)+" "+made), strings.ToLower(words)) {
			ids[id] = true
		}
	}
	return ids, rows.Err()
}

// ResultsIn finds the ones that these conversations have to do with, and which of them do.
func (s *Store) ResultsIn(ctx context.Context, threads []domain.ThreadID) (map[string][]domain.ThreadID, error) {
	rows, err := s.reader.QueryContext(ctx, `SELECT result,thread FROM `+resultIn+` WHERE thread IN (SELECT value FROM json_each(?))`, jsonList(threads))
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	of := map[string][]domain.ThreadID{}
	for rows.Next() {
		var id string
		var t domain.ThreadID
		if err = rows.Scan(&id, &t); err != nil {
			return nil, err
		}
		of[id] = append(of[id], t)
	}
	return of, rows.Err()
}

// ResultsBeside names the other results that came out of the same conversations.
func (s *Store) ResultsBeside(ctx context.Context, id string) ([]ResultThread, error) {
	rows, err := s.reader.QueryContext(ctx, `WITH mine AS (SELECT thread_id FROM results WHERE id=?1 UNION SELECT thread_id FROM products WHERE result_id=?1)
 SELECT r.id,r.title FROM results r WHERE r.id<>?1 AND r.closed<>'dropped' AND (r.thread_id IN mine OR EXISTS(SELECT 1 FROM products WHERE result_id=r.id AND thread_id IN mine))`+notPutAway+` ORDER BY r.changed_at DESC LIMIT 20`, id)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []ResultThread{}
	for rows.Next() {
		var r ResultThread
		if err = rows.Scan(&r.ID, &r.Title); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}
