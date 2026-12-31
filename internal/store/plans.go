package store

import (
	"context"
	"database/sql"
	"errors"
	"strconv"
	"time"

	"github.com/open-alex/alex/internal/domain"
)

func (s *Store) migratePlans(ctx context.Context) error {
	_, err := s.writer.ExecContext(ctx, `
 CREATE TABLE IF NOT EXISTS plans(
 id TEXT PRIMARY KEY, thread TEXT NOT NULL REFERENCES threads(id) ON DELETE CASCADE,
 title TEXT NOT NULL, UNIQUE(thread,title));
 CREATE TABLE IF NOT EXISTS plan_versions(
 plan TEXT NOT NULL REFERENCES plans(id) ON DELETE CASCADE, version INTEGER NOT NULL,
 content TEXT NOT NULL, created INTEGER NOT NULL, PRIMARY KEY(plan, version));
 CREATE TABLE IF NOT EXISTS plan_links(
 id TEXT PRIMARY KEY, digest TEXT NOT NULL UNIQUE, plan TEXT NOT NULL, version INTEGER NOT NULL,
 writable INTEGER NOT NULL, expires INTEGER NOT NULL, revoked INTEGER NOT NULL DEFAULT 0,
 FOREIGN KEY(plan,version) REFERENCES plan_versions(plan,version) ON DELETE CASCADE);
 CREATE INDEX IF NOT EXISTS plan_links_by_plan ON plan_links(plan,version);
 CREATE TABLE IF NOT EXISTS plan_notes(
 id TEXT PRIMARY KEY, link TEXT NOT NULL REFERENCES plan_links(id) ON DELETE CASCADE,
 parent TEXT NOT NULL, author TEXT NOT NULL, owner INTEGER NOT NULL, body TEXT NOT NULL,
 quote TEXT NOT NULL, anchor INTEGER NOT NULL, created INTEGER NOT NULL, resolved INTEGER NOT NULL DEFAULT 0);
 CREATE INDEX IF NOT EXISTS plan_notes_by_link ON plan_notes(link,created);`)
	if err != nil {
		return err
	}
	if err := s.ensureColumn(ctx, "plan_links", "owner_only", `ALTER TABLE plan_links ADD COLUMN owner_only INTEGER NOT NULL DEFAULT 0`); err != nil {
		return err
	}
	if err := s.ensureColumn(ctx, "plan_versions", "source_message", `ALTER TABLE plan_versions ADD COLUMN source_message TEXT NOT NULL DEFAULT ''`); err != nil {
		return err
	}
	return s.ensureColumn(ctx, "plan_versions", "format", `ALTER TABLE plan_versions ADD COLUMN format TEXT NOT NULL DEFAULT 'markdown'`)
}

type PlanHead struct {
	ID     string `json:"id,omitempty"`
	Title  string `json:"title"`
	Latest int    `json:"latest,omitempty"`
}

type PlanPage struct {
	ThreadTitle string           `json:"thread_title,omitempty"`
	Message     domain.MessageID `json:"message,omitempty"`
	Project     string           `json:"project,omitempty"`
	PlanHead
	Thread   domain.ThreadID `json:"thread,omitempty"`
	Version  int             `json:"version"`
	Format   string          `json:"format"`
	Content  string          `json:"content"`
	Created  int64           `json:"created"`
	Writable bool            `json:"writable"`
	Links    []PlanLink      `json:"links,omitempty"`
	Notes    []PlanNote      `json:"notes"`
}

type PlanLink struct {
	ID       string `json:"id"`
	Version  int    `json:"version"`
	Writable bool   `json:"writable"`
	Expires  int64  `json:"expires"`
}

type PlanNote struct {
	Version  int    `json:"-"`
	Private  bool   `json:"private,omitempty"`
	ID       string `json:"id"`
	Parent   string `json:"parent,omitempty"`
	Author   string `json:"author"`
	Owner    bool   `json:"owner"`
	Body     string `json:"body"`
	Quote    string `json:"quote,omitempty"`
	Anchor   int    `json:"anchor"`
	Created  int64  `json:"created"`
	Resolved bool   `json:"resolved"`
}

var ErrPlanConflict = errors.New("plan version changed")
var ErrPlanLimit = errors.New("review limit reached")

func (s *Store) PlansIn(ctx context.Context, thread domain.ThreadID) ([]PlanHead, error) {
	rows, err := s.reader.QueryContext(ctx, `SELECT p.id,p.title,max(v.version) FROM plans p JOIN plan_versions v ON v.plan=p.id WHERE p.thread=? GROUP BY p.id ORDER BY max(v.created) DESC`, thread)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []PlanHead{}
	for rows.Next() {
		var p PlanHead
		if err = rows.Scan(&p.ID, &p.Title, &p.Latest); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// A retry after a lost response never creates another version. Only a writer
// who has read the latest version may replace it.
func (s *Store) SavePlan(ctx context.Context, thread domain.ThreadID, id, title, body, format string, base int, source domain.MessageID, now time.Time) (PlanHead, error) {
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return PlanHead{}, err
	}
	defer func() { _ = tx.Rollback() }()
	var p PlanHead
	if id == "" {
		_, err = tx.ExecContext(ctx, `INSERT INTO plans(id,thread,title) VALUES(?,?,?) ON CONFLICT(thread,title) DO NOTHING`, domain.NewID("pln"), thread, title)
		if err != nil {
			return p, err
		}
		err = tx.QueryRowContext(ctx, `SELECT id,title FROM plans WHERE thread=? AND title=?`, thread, title).Scan(&p.ID, &p.Title)
	} else {
		err = tx.QueryRowContext(ctx, `SELECT id,title FROM plans WHERE thread=? AND id=?`, thread, id).Scan(&p.ID, &p.Title)
	}
	if err != nil {
		return p, err
	}
	var old, oldFormat string
	err = tx.QueryRowContext(ctx, `SELECT version,content,format FROM plan_versions WHERE plan=? ORDER BY version DESC LIMIT 1`, p.ID).Scan(&p.Latest, &old, &oldFormat)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return p, err
	}
	if old != body || oldFormat != format {
		if base != p.Latest {
			return p, ErrPlanConflict
		}
		p.Latest++
		if _, err = tx.ExecContext(ctx, `INSERT INTO plan_versions(plan,version,content,created,format,source_message) VALUES(?,?,?,?,?,?)`, p.ID, p.Latest, body, now.Unix(), format, source); err != nil {
			return p, err
		}
	}
	return p, tx.Commit()
}

func (s *Store) SharePlan(ctx context.Context, id, digest string, l PlanLink) error {
	res, err := s.writer.ExecContext(ctx, `INSERT INTO plan_links(id,digest,plan,version,writable,expires) SELECT ?,?,plan,version,?,? FROM plan_versions WHERE plan=? AND version=?`, l.ID, digest, l.Writable, l.Expires, id, l.Version)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err == nil && n == 0 {
		return sql.ErrNoRows
	}
	return err
}

func (s *Store) RevokePlan(ctx context.Context, id, link string) error {
	_, err := s.writer.ExecContext(ctx, `UPDATE plan_links SET revoked=1 WHERE plan=? AND id=?`, id, link)
	return err
}

func (s *Store) Plan(ctx context.Context, id string, version int, thread domain.ThreadID, now time.Time) (PlanPage, error) {
	var p PlanPage
	err := s.reader.QueryRowContext(ctx, `SELECT p.id,p.title,p.thread,(SELECT max(version) FROM plan_versions WHERE plan=p.id),v.version,v.content,v.created,v.format,t.title,v.source_message,coalesce(pr.name,'')
 FROM plans p JOIN plan_versions v ON v.plan=p.id JOIN threads t ON t.id=p.thread LEFT JOIN projects pr ON pr.id=t.project_id
 WHERE p.id=?1 AND (?2=0 OR v.version=?2) AND (?3='' OR p.thread=?3) ORDER BY v.version DESC LIMIT 1`, id, version, thread).Scan(&p.ID, &p.Title, &p.Thread, &p.Latest, &p.Version, &p.Content, &p.Created, &p.Format, &p.ThreadTitle, &p.Message, &p.Project)
	if err != nil {
		return p, err
	}
	rows, err := s.reader.QueryContext(ctx, `SELECT id,version,writable,expires FROM plan_links WHERE plan=? AND owner_only=0 AND revoked=0 AND expires>? ORDER BY rowid DESC`, id, now.Unix())
	if err != nil {
		return p, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var l PlanLink
		if err = rows.Scan(&l.ID, &l.Version, &l.Writable, &l.Expires); err != nil {
			return p, err
		}
		p.Links = append(p.Links, l)
	}
	if err = rows.Err(); err != nil {
		return p, err
	}
	return p, s.planNotes(ctx, &p, "")
}

// No owner fields, thread, other links, or later versions leave the Hub.
func (s *Store) VisitPlan(ctx context.Context, digest string, now time.Time) (PlanPage, error) {
	var p PlanPage
	var link string
	err := s.reader.QueryRowContext(ctx, `SELECT l.id,l.writable,p.title,v.version,v.content,v.created,v.format
 FROM plan_links l JOIN plan_versions v ON v.plan=l.plan AND v.version=l.version JOIN plans p ON p.id=l.plan
 WHERE l.digest=? AND l.owner_only=0 AND l.revoked=0 AND l.expires>?`, digest, now.Unix()).Scan(&link, &p.Writable, &p.Title, &p.Version, &p.Content, &p.Created, &p.Format)
	if err != nil {
		return p, err
	}
	return p, s.planNotes(ctx, &p, link)
}

func (s *Store) planNotes(ctx context.Context, p *PlanPage, link string) error {
	rows, err := s.reader.QueryContext(ctx, `SELECT n.id,n.parent,n.author,n.owner,n.body,n.quote,n.anchor,n.created,n.resolved,l.owner_only
 FROM plan_notes n JOIN plan_links l ON l.id=n.link WHERE l.version=? AND ((?2<>'' AND l.id=?2) OR (?2='' AND l.plan=?3)) ORDER BY n.rowid`, p.Version, link, p.ID)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	p.Notes = []PlanNote{}
	for rows.Next() {
		var n PlanNote
		if err = rows.Scan(&n.ID, &n.Parent, &n.Author, &n.Owner, &n.Body, &n.Quote, &n.Anchor, &n.Created, &n.Resolved, &n.Private); err != nil {
			return err
		}
		p.Notes = append(p.Notes, n)
	}
	return rows.Err()
}

// Acquire the write transaction before checking the grant so revoke and
// comment have a definite order. Replies cannot jump between links.
func (s *Store) AddPlanNote(ctx context.Context, digest, ownerPlan string, n PlanNote, now time.Time) error {
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	var link string
	if ownerPlan != "" && n.Parent == "" {
		// Private notes have a discussion scope but never a visitor capability.
		// No random token is minted, and neither read nor write accepts this scope.
		link = "private:" + ownerPlan + ":" + strconv.Itoa(n.Version)
		err = tx.QueryRowContext(ctx, `SELECT plan FROM plan_versions WHERE plan=? AND version=?`, ownerPlan, n.Version).Scan(&ownerPlan)
		if err == nil {
			_, err = tx.ExecContext(ctx, `INSERT INTO plan_links(id,digest,plan,version,writable,expires,owner_only) VALUES(?,?,?,?,0,0,1) ON CONFLICT(id) DO NOTHING`, link, link, ownerPlan, n.Version)
		}
	} else if ownerPlan != "" {
		err = tx.QueryRowContext(ctx, `SELECT l.id FROM plan_links l JOIN plan_notes n ON n.link=l.id WHERE l.plan=? AND n.id=? AND n.parent='' AND n.resolved=0`, ownerPlan, n.Parent).Scan(&link)
	} else {
		err = tx.QueryRowContext(ctx, `SELECT id FROM plan_links WHERE digest=? AND owner_only=0 AND writable=1 AND revoked=0 AND expires>?
 AND (?3='' OR EXISTS(SELECT 1 FROM plan_notes n WHERE n.id=?3 AND n.link=plan_links.id AND n.parent='' AND n.resolved=0))`, digest, now.Unix(), n.Parent).Scan(&link)
	}
	if err != nil {
		return err
	}
	var total, recent int
	if err = tx.QueryRowContext(ctx, `SELECT count(*),coalesce(sum(created>?),0) FROM plan_notes WHERE link=?`, now.Unix()-60, link).Scan(&total, &recent); err != nil {
		return err
	}
	if ownerPlan == "" && (total >= 500 || recent >= 20) {
		return ErrPlanLimit
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO plan_notes(id,link,parent,author,owner,body,quote,anchor,created) VALUES(?,?,?,?,?,?,?,?,?)`, domain.NewID("note"), link, n.Parent, n.Author, ownerPlan != "", n.Body, n.Quote, n.Anchor, now.Unix())
	if err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) ResolvePlanNote(ctx context.Context, id, note string, resolved bool) error {
	_, err := s.writer.ExecContext(ctx, `UPDATE plan_notes SET resolved=? WHERE id=? AND parent='' AND link IN (SELECT id FROM plan_links WHERE plan=?)`, resolved, note, id)
	return err
}
