package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"

	"github.com/open-alex/alex/internal/domain"
)

// A queue entry references a source. Installing these triggers deliberately
// does not enqueue the existing owner-word marks. No chat text is copied.
func (s *Store) migrateLearning(ctx context.Context) error {
	_, err := s.writer.ExecContext(ctx, `
 CREATE TABLE IF NOT EXISTS learn_sources(
 id TEXT PRIMARY KEY, message_id TEXT NOT NULL REFERENCES messages(id) ON DELETE CASCADE,
 product TEXT NOT NULL DEFAULT '', state TEXT NOT NULL DEFAULT 'pending',
 retry INTEGER NOT NULL DEFAULT 0, cursor INTEGER NOT NULL DEFAULT 0,
 history INTEGER NOT NULL DEFAULT 0);
 DROP TRIGGER IF EXISTS learn_advance;
 CREATE INDEX IF NOT EXISTS learn_due ON learn_sources(state,retry);
 CREATE INDEX IF NOT EXISTS learn_message ON learn_sources(message_id);
 CREATE TABLE IF NOT EXISTS learn_points(
 id TEXT PRIMARY KEY,source TEXT NOT NULL REFERENCES learn_sources(id) ON DELETE CASCADE,
 scope TEXT NOT NULL,thread TEXT NOT NULL,digest TEXT NOT NULL,
 start INTEGER NOT NULL, size INTEGER NOT NULL,kind TEXT NOT NULL,
 state TEXT NOT NULL, revision TEXT NOT NULL, previous TEXT NOT NULL DEFAULT '',
 used TEXT NOT NULL DEFAULT '', correction TEXT NOT NULL DEFAULT '',local INTEGER NOT NULL DEFAULT 0, UNIQUE(source,start));
 DROP TRIGGER IF EXISTS learn_revision;
 DROP TABLE IF EXISTS learn_steps; -- single questions about single sentences, no longer asked
 CREATE INDEX IF NOT EXISTS learn_scope ON learn_points(scope,state);
 CREATE TABLE IF NOT EXISTS learn_uses(session TEXT NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
 point TEXT NOT NULL, revision TEXT NOT NULL, PRIMARY KEY(session,point));
 CREATE TRIGGER IF NOT EXISTS learn_word AFTER INSERT ON system_state
 WHEN new.key GLOB 'owner-word:*' AND (new.value='web' OR new.value GLOB 'feishu *')
 BEGIN
 INSERT OR IGNORE INTO learn_sources(id,message_id)
 SELECT id,id FROM messages WHERE id=substr(new.key,12) AND sender_type='user' AND recalled=0 AND truncated=0;
 END;
 CREATE TRIGGER IF NOT EXISTS learn_recall AFTER UPDATE OF recalled,replaced_by,thread_id,content ON messages
 WHEN new.recalled<>0 OR new.replaced_by<>'' OR old.thread_id<>new.thread_id OR old.content<>new.content
 BEGIN
 DELETE FROM learn_points WHERE source IN (SELECT id FROM learn_sources WHERE message_id=old.id);
 UPDATE learn_sources SET state='withdrawn' WHERE message_id=old.id;
 END;`)
	if err != nil {
		return err
	}
	if err = s.migrateLearnPoints(ctx); err != nil {
		return err
	}
	for _, event := range []string{"INSERT", "UPDATE OF note,checked,message_id,state"} {
		name := "learn_product"
		if event != "INSERT" {
			name += "_update"
		}
		_, err = s.writer.ExecContext(ctx, `CREATE TRIGGER IF NOT EXISTS `+name+` AFTER `+event+` ON products
   WHEN new.message_id<>'' AND new.checked<>'' AND new.note<>'' AND new.state NOT IN ('draft','dropped','replaced')
   BEGIN
   INSERT OR IGNORE INTO learn_sources(id,message_id,product)
    SELECT new.id||':'||new.changed_at,m.id,new.id FROM messages m
    JOIN system_state o ON o.key='owner-word:'||m.id
    WHERE m.id=new.message_id AND m.thread_id=new.thread_id AND m.recalled=0;
   END;`)
		if err != nil {
			return err
		}
	}
	return nil
}

// A filing and an actual mission workspace can disagree. In that case
// knowledge stays within the original topic, never either entire project.
const learnProject = `CASE WHEN coalesce(mw.project_id,'')<>'' AND t.project_id<>'' AND mw.project_id<>t.project_id
 THEN '' ELSE coalesce(nullif(mw.project_id,''),t.project_id) END`
const learnWorkspace = ` LEFT JOIN mission_workspace mw ON mw.mission_id=t.mission_id
 LEFT JOIN projects proj ON proj.id=(` + learnProject + `)`
const learnScope = `coalesce('project:'||proj.id,'topic:'||t.topic_id)`

type LearnReader struct {
	Agent   domain.AgentID
	Binding string
}
type LearnSource struct {
	Reply, Subject                                                       string
	ID, Message, Thread, Topic, Scope, Project, Product, At, Body, Title string
	Cursor                                                               int
	History                                                              bool
}
type LearnPoint struct {
	Quote                                                                                                               string   // what was said, when Text has been written from it
	Words                                                                                                               []string // others that it can be found by
	Settled                                                                                                             bool     // he has decided on it, so it stays as it is
	Subject                                                                                                             string
	Original                                                                                                            string
	Local                                                                                                               bool
	ID, Source, Message, Thread, Topic, Scope, Project, Product, At, Title, Text, Kind, State, Revision, Previous, Used string
	Start, Size                                                                                                         int
}

var learnFrom = noteTables + learnWorkspace + `
 JOIN learn_sources q ON m.id=q.message_id
 LEFT JOIN products pr ON pr.id=q.product AND pr.thread_id=t.id AND pr.message_id=m.id`
var learnWhere = ` WHERE ` + noteEligible + ` AND m.truncated=0 AND m.replaced_by='' AND m.unfinished=0
 AND (q.product='' OR (pr.checked<>'' AND pr.state NOT IN ('draft','dropped','replaced') AND q.id=pr.id||':'||pr.changed_at))`

const learnBody = `CASE WHEN q.product='' THEN m.content ELSE pr.note||char(10)||pr.checked END`
const learnTime = `coalesce(pr.changed_at,m.created_at)`

func (s *Store) LearnScope(ctx context.Context, tid domain.ThreadID, who LearnReader) (string, error) {
	var scope string
	err := s.reader.QueryRowContext(ctx, `SELECT `+learnScope+` FROM threads t JOIN chats c ON c.id=t.chat_id`+learnWorkspace+` WHERE t.id=?1 AND `+noteThread, tid, who.Agent, who.Binding).Scan(&scope)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return scope, err
}

// An automatically shortened first message can itself be a superseded
// instruction. Do not carry it forward as the subject of a later correction.
func learnInput(ctx context.Context, db topicWriter, who LearnReader, id string) (v LearnSource, err error) {
	err = db.QueryRowContext(ctx, `SELECT q.id,m.id,t.id,t.topic_id,`+learnScope+`,coalesce(proj.name,''),q.product,`+learnTime+`,`+learnBody+`,t.title,q.cursor,q.history,
 CASE WHEN q.product='' THEN coalesce((SELECT a.content FROM messages a
 WHERE a.thread_id=m.thread_id AND a.rowid<m.rowid AND a.sender_type='assistant'
 AND a.recalled=0 AND a.unfinished=0 AND a.replaced_by='' AND a.truncated=0 AND a.sender_id NOT GLOB 'hub-*'
 ORDER BY a.rowid DESC LIMIT 1),'')||coalesce(' '||(SELECT value FROM system_state WHERE key='answers:'||m.id),'') ELSE '' END,
 CASE WHEN instr(m.content,rtrim(t.title,'…'))=1 OR EXISTS (
 SELECT 1 FROM messages f JOIN learn_sources l ON l.message_id=f.id AND l.product=''
 JOIN learn_points k ON k.source=l.id
 WHERE f.thread_id=t.id AND f.rowid<m.rowid AND instr(f.content,rtrim(t.title,'…'))=1)
 THEN '' ELSE t.title END`+learnFrom+learnWhere+` AND q.id=?1 AND q.state='pending'`, id, who.Agent, who.Binding).Scan(&v.ID, &v.Message, &v.Thread, &v.Topic, &v.Scope, &v.Project, &v.Product, &v.At, &v.Body, &v.Title, &v.Cursor, &v.History, &v.Reply, &v.Subject)
	v.Subject = LearnSubject(v.Subject, v.Project)
	return v, err
}
func (s *Store) LearnInput(ctx context.Context, who LearnReader, id string) (LearnSource, error) {
	return learnInput(ctx, s.reader, who, id)
}

// settled are points the owner has decided on. Before that was marked, a result was only
// ever used once he had said so, and only he put anything aside.
const settled = `(k.screened=2 OR k.correction<>'' OR k.local<>0 OR k.state='dismissed'
 OR k.state='active' AND k.screened=1 AND k.said='' AND EXISTS(SELECT 1 FROM learn_sources o WHERE o.id=k.source AND o.product<>''))`

func (s *Store) LearnPoints(ctx context.Context, who LearnReader, scope string, all bool) ([]LearnPoint, error) {
	rows, err := s.reader.QueryContext(ctx, `SELECT k.id,q.id,m.id,t.id,t.topic_id,k.scope,coalesce(proj.name,''),q.product,`+learnTime+`,t.title,
 substr(`+learnBody+`,k.start+1,k.size),k.kind,k.state,k.revision,k.previous,k.used,k.digest,k.correction,k.local,k.subject,k.said,k.words,`+settled+`
 `+learnFrom+` JOIN learn_points k ON k.source=q.id AND k.thread=t.id`+learnWhere+`
 AND k.scope=`+learnScope+` AND (?1='' OR k.scope=?1 OR k.kind='preference' AND k.state='active') AND (k.state='active' AND k.screened<>0 OR ?4)
 ORDER BY `+learnTime+` DESC,k.rowid DESC`, scope, who.Agent, who.Binding, all)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []LearnPoint{}
	for rows.Next() {
		var p LearnPoint
		var digest, said, words string
		if err := rows.Scan(&p.ID, &p.Source, &p.Message, &p.Thread, &p.Topic, &p.Scope, &p.Project, &p.Product, &p.At, &p.Title, &p.Text, &p.Kind, &p.State, &p.Revision, &p.Previous, &p.Used, &digest, &p.Original, &p.Local, &p.Subject, &said, &words, &p.Settled); err != nil {
			return nil, err
		}
		if domain.ComputeHash(p.Text) == digest {
			p.Title = RedactAndBoundPreview(p.Title, len(p.Title)+1)
			p.Project = RedactAndBoundPreview(p.Project, len(p.Project)+1)
			if p.Subject == "" {
				p.Subject = LearnSubject("", p.Project)
			}
			if said != "" {
				p.Quote, p.Text = p.Text, said
			}
			if words != "" {
				p.Words = strings.Split(words, "\n")
			}
			if p.Original != "" {
				p.Original, p.Text = p.Text, p.Original
			}
			out = append(out, p)
		}
	}
	return out, rows.Err()
}

// SaveLearned puts down all that one source came to, and that it has been read. The
// passages that were cut out of it before go, unless he has decided on them. A model
// cannot undo what he has decided in the meantime.
func (s *Store) SaveLearned(ctx context.Context, who LearnReader, in LearnSource, points []LearnPoint) error {
	return s.inOneGo(ctx, func(tx *sql.Tx) error {
		live, err := learnInput(ctx, tx, who, in.ID)
		if err != nil {
			return err
		}
		if live != in {
			return ErrChangedSince
		}
		// What only these had replaced or called into question holds again until the
		// new ones say otherwise.
		if _, err = tx.ExecContext(ctx, `UPDATE learn_points SET state='active',revision=?2||'_'||rowid WHERE state IN ('conflict','replaced')
 AND id IN (SELECT k.previous FROM learn_points k WHERE k.source=?1 AND NOT `+settled+`)`, in.ID, domain.NewID("rev")); err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, `DELETE FROM learn_points WHERE id IN (SELECT k.id FROM learn_points k WHERE k.source=? AND NOT `+settled+`)`, in.ID); err != nil {
			return err
		}
		body := []rune(in.Body)
		for _, p := range points {
			if p.Text == "" || p.Subject == "" || p.Start < 0 || p.Size <= 0 || p.Start+p.Size > len(body) || in.Product != "" && p.State != "review" {
				return ErrChangedSince
			}
			if p.Previous != "" && p.State != "review" {
				state := "replaced"
				if p.State == "conflict" {
					state = "conflict"
				}
				res, e := tx.ExecContext(ctx, `UPDATE learn_points SET state=?,revision=? WHERE id=? AND state='active' AND scope=?`, state, domain.NewID("rev"), p.Previous, in.Scope)
				if e != nil {
					return e
				}
				if n, _ := res.RowsAffected(); n != 1 {
					return ErrChangedSince
				}
			}
			// Where one of his decisions stands on the same passage, that is the entry.
			if _, err = tx.ExecContext(ctx, `INSERT OR IGNORE INTO learn_points(id,source,scope,thread,digest,start,size,kind,state,revision,previous,subject,said,words) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
				domain.NewID("point"), in.ID, in.Scope, in.Thread, domain.ComputeHash(string(body[p.Start:p.Start+p.Size])), p.Start, p.Size, p.Kind, p.State, domain.NewID("rev"), p.Previous, p.Subject, p.Text, strings.Join(p.Words, "\n")); err != nil {
				return err
			}
		}
		_, err = tx.ExecContext(ctx, `UPDATE learn_sources SET cursor=?,state='done',retry=0 WHERE id=?`, len(body), in.ID)
		return err
	})
}

func (s *Store) CorrectLearnPoint(ctx context.Context, p LearnPoint, text string, local bool) error {
	if p.State != "active" || text == "" || len([]rune(text)) > 1200 || RedactAndBoundPreview(text, len(text)+1) != text || local && (p.Project == "" || p.Kind == "preference") {
		return ErrChangedSince
	}
	if text == p.Original || p.Original == "" && text == p.Text {
		text = ""
	}
	r, e := s.writer.ExecContext(ctx, "UPDATE learn_points SET screened=2,revision=?,correction=?,local=? WHERE id=? AND revision=?", domain.NewID("rev"), text, local, p.ID, p.Revision)
	if e != nil {
		return e
	}
	if n, _ := r.RowsAffected(); n != 1 {
		return ErrChangedSince
	}
	return nil
}

func (s *Store) ReviewLearnPoint(ctx context.Context, p LearnPoint, action string) error {
	return s.inOneGo(ctx, func(tx *sql.Tx) error {
		if action == "forget" {
			// Forget the whole chain, including its duplicate evidence. Retain
			// completed source receipts so history import cannot recreate it.
			r, err := tx.ExecContext(ctx, `WITH RECURSIVE family(id) AS (SELECT id FROM learn_points WHERE id=? AND revision=?
 UNION SELECT k.id FROM learn_points k JOIN family f ON k.previous=f.id
 UNION SELECT k.previous FROM learn_points k JOIN family f ON k.id=f.id WHERE k.previous<>'')
 DELETE FROM learn_points WHERE id IN (SELECT id FROM family)`, p.ID, p.Revision)
			if err == nil {
				if n, _ := r.RowsAffected(); n == 0 {
					return ErrChangedSince
				}
			}
			return err
		}
		if action != "accept" && action != "dismiss" || p.State != "review" && p.State != "conflict" {
			return ErrChangedSince
		}
		live := "active"
		if action == "dismiss" {
			live = "dismissed"
		}
		res, err := tx.ExecContext(ctx, `UPDATE learn_points SET screened=2,state=?,revision=? WHERE id=? AND revision=?`, live, domain.NewID("rev"), p.ID, p.Revision)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n != 1 {
			return ErrChangedSince
		}
		if p.State == "conflict" || p.Previous != "" {
			other := "replaced"
			if action == "dismiss" {
				other = "active"
			}
			_, err = tx.ExecContext(ctx, `UPDATE learn_points SET screened=2,state=?,revision=? WHERE (id=? OR previous=?) AND state IN ('conflict','active')`, other, domain.NewID("rev"), p.Previous, p.ID)
		}
		return err
	})
}

// History is an explicit, bounded preview. The receipt binds the exact IDs
// and contents; changes between preview and submit require another preview.
type LearnPreview struct {
	Project, Receipt  string
	Count, Characters int
	Samples           []string
}

func (s *Store) LearningHistory(ctx context.Context, who LearnReader, project, since, receipt string) (out LearnPreview, err error) {
	err = s.inOneGo(ctx, func(tx *sql.Tx) error {
		rows, e := tx.QueryContext(ctx, `SELECT m.id,m.content,proj.name`+noteTables+learnWorkspace+`
 WHERE proj.id=?1 AND `+noteEligible+` AND m.truncated=0 AND m.replaced_by='' AND m.unfinished=0 AND m.created_at>=?4
 AND NOT EXISTS(SELECT 1 FROM learn_sources q WHERE q.message_id=m.id)
 ORDER BY m.created_at,m.id LIMIT 200`, project, who.Agent, who.Binding, since)
		if e != nil {
			return e
		}
		defer func() { _ = rows.Close() }()
		var ids, hashes []string
		for rows.Next() {
			var id, body string
			if e = rows.Scan(&id, &body, &out.Project); e != nil {
				return e
			}
			if RedactAndBoundPreview(body, len(body)+1) != body {
				continue
			}
			ids = append(ids, id)
			hashes = append(hashes, domain.ComputeHash(project, id, body))
			out.Characters += len([]rune(body))
			if len(out.Samples) < 3 {
				out.Samples = append(out.Samples, RedactAndBoundPreview(body, 180))
			}
		}
		if e = rows.Err(); e != nil {
			return e
		}
		out.Count = len(ids)
		out.Receipt = domain.ComputeHash(hashes...)
		if receipt == "" {
			return nil
		}
		if receipt != out.Receipt || len(ids) == 0 {
			return ErrChangedSince
		}
		for _, id := range ids {
			if _, e = tx.ExecContext(ctx, "INSERT INTO learn_sources(id,message_id,history) VALUES(?,?,1)", id, id); e != nil {
				return e
			}
		}
		return nil
	})
	return
}

// RecentLearnInputs is intentionally confined to the same verified scope.
// Delay cannot turn a historical import or an unreviewed result into a rule.
func (s *Store) RecentLearnInputs(ctx context.Context, who LearnReader, scope string, since string) ([]LearnPoint, error) {
	if scope == "" {
		return nil, nil
	}
	rows, err := s.reader.QueryContext(ctx, `SELECT q.id,m.id,t.id,t.topic_id,m.created_at,m.content`+learnFrom+learnWhere+`
 AND q.state='pending' AND q.product='' AND q.history=0 AND q.cursor=0
 AND `+learnScope+`=?1 AND m.created_at>=?4 AND length(m.content)<=480 ORDER BY m.rowid DESC LIMIT 5`, scope, who.Agent, who.Binding, since)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []LearnPoint
	for rows.Next() {
		var p LearnPoint
		if err = rows.Scan(&p.Source, &p.Message, &p.Thread, &p.Topic, &p.At, &p.Text); err != nil {
			return nil, err
		}
		if RedactAndBoundPreview(p.Text, len(p.Text)+1) != p.Text {
			continue
		}
		p.Kind, p.ID, p.Scope, p.Revision = "pending", "pending:"+p.Source, scope, domain.ComputeHash(scope, p.Text)
		out = append(out, p)
	}
	return out, rows.Err()
}
