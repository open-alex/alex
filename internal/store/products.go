package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

// Product is something that a conversation has made and the owner can look at.
type Product struct {
	Excluded  bool                `json:"-"` // the current live batch was checked and did not contain this commit
	Untracked bool                `json:"-"` // no tool that releases has ever had anything of its repository
	ID        string              `json:"id"`
	Thread    domain.ThreadID     `json:"thread_id"`
	Mission   domain.MissionID    `json:"mission_id,omitempty"`
	Result    string              `json:"result_id,omitempty"`
	Session   domain.SessionID    `json:"session_id,omitempty"`
	Message   domain.MessageID    `json:"message_id,omitempty"` // of his, which it was made for
	Kind      string              `json:"kind"`
	Title     string              `json:"title"`
	Note      string              `json:"note,omitempty"`
	Commit    string              `json:"commit,omitempty"`
	URL       string              `json:"url,omitempty"`
	Path      string              `json:"path,omitempty"`
	Node      domain.NodeID       `json:"node_id,omitempty"`
	Repo      string              `json:"repository,omitempty"`
	Files     []protocol.TurnFile `json:"files,omitempty"`
	Count     int                 `json:"file_count,omitempty"`
	Added     int                 `json:"added,omitempty"`
	Removed   int                 `json:"removed,omitempty"`
	Asset     string              `json:"asset_id,omitempty"`        // the copy of the file
	Before    string              `json:"before_asset_id,omitempty"` // of a picture, the same view before the change
	Media     string              `json:"content_type,omitempty"`
	State     string              `json:"state"`
	Known     bool                `json:"known"`              // Alex found the state out, nobody just said so
	Unpushed  bool                `json:"unpushed,omitempty"` // no remote of its repository had the commit when the device was asked
	Version   string              `json:"version,omitempty"`
	Reason    string              `json:"reason,omitempty"` // why it did not go live
	Checked   string              `json:"checked,omitempty"`
	Unchecked string              `json:"unchecked,omitempty"`
	At        time.Time           `json:"at"`
	Changed   time.Time           `json:"changed_at"`
}

const (
	ProductCommitted = "committed" // and nothing is known of it going live
	ProductReplaced  = "replaced"  // by a later one
)

func (s *Store) migrateProducts(ctx context.Context) error {
	// What a conversation made is found by where it is, or by its title if it is nowhere.
	// The commits that were waited for before this table was there are in it from the start.
	_, err := s.writer.ExecContext(ctx, `
 CREATE TABLE IF NOT EXISTS milestone_reports(
   mission_id TEXT PRIMARY KEY REFERENCES missions(id) ON DELETE CASCADE, items TEXT NOT NULL
 );
 CREATE TABLE IF NOT EXISTS products(
   id TEXT PRIMARY KEY, thread_id TEXT NOT NULL, mission_id TEXT NOT NULL DEFAULT '', session_id TEXT NOT NULL DEFAULT '', message_id TEXT NOT NULL DEFAULT '',
   place TEXT NOT NULL, kind TEXT NOT NULL, title TEXT NOT NULL, note TEXT NOT NULL DEFAULT '',
   commit_id TEXT NOT NULL DEFAULT '', url TEXT NOT NULL DEFAULT '', path TEXT NOT NULL DEFAULT '', node_id TEXT NOT NULL DEFAULT '', repository TEXT NOT NULL DEFAULT '',
   files_json TEXT NOT NULL DEFAULT '[]', file_count INTEGER NOT NULL DEFAULT 0, added INTEGER NOT NULL DEFAULT 0, removed INTEGER NOT NULL DEFAULT 0,
   asset_id TEXT NOT NULL DEFAULT '', content_type TEXT NOT NULL DEFAULT '',
   state TEXT NOT NULL, known INTEGER NOT NULL DEFAULT 0, version TEXT NOT NULL DEFAULT '', reason TEXT NOT NULL DEFAULT '',
   checked TEXT NOT NULL DEFAULT '', unchecked TEXT NOT NULL DEFAULT '', created_at TEXT NOT NULL, changed_at TEXT NOT NULL,
   UNIQUE(thread_id, place)
 );
 CREATE TABLE IF NOT EXISTS product_release_misses(
   product_id TEXT NOT NULL, commit_id TEXT NOT NULL, node_id TEXT NOT NULL, repository TEXT NOT NULL,
   board TEXT NOT NULL, tip TEXT NOT NULL,
   PRIMARY KEY(product_id,commit_id,node_id,repository,board,tip)
 );
 CREATE INDEX IF NOT EXISTS idx_products_live_mission ON products(mission_id) WHERE known=1 AND state='live' AND commit_id<>'';
 CREATE INDEX IF NOT EXISTS idx_products_commit ON products(commit_id) WHERE commit_id<>'';
 INSERT OR IGNORE INTO products(id,thread_id,mission_id,place,kind,title,commit_id,node_id,repository,state,known,created_at,changed_at)
 SELECT 'prd_'||t.id, json_extract(t.schedule_expr,'$.thread_id'), t.mission_id, lower(json_extract(t.schedule_expr,'$.commit')), 'code',
   CASE WHEN coalesce(json_extract(t.schedule_expr,'$.subject'),'')='' OR json_extract(t.schedule_expr,'$.subject') LIKE 'Merge %' THEN h.title ELSE json_extract(t.schedule_expr,'$.subject') END, lower(json_extract(t.schedule_expr,'$.commit')),
   coalesce(json_extract(t.schedule_expr,'$.node_id'),''), coalesce(json_extract(t.schedule_expr,'$.repository'),''), 'committed', 1, t.created_at, t.created_at
 FROM (SELECT id,mission_id,CASE WHEN json_valid(schedule_expr) THEN schedule_expr ELSE '{}' END schedule_expr,
   coalesce(nullif(last_run_at,''),next_run_at) created_at FROM triggers WHERE kind='condition') t
 JOIN threads h ON h.id=json_extract(t.schedule_expr,'$.thread_id')
 WHERE json_extract(t.schedule_expr,'$.kind') IN ('git','release') AND coalesce(json_extract(t.schedule_expr,'$.commit'),'')<>''
   AND NOT EXISTS(SELECT 1 FROM system_state WHERE key='products_from_waits');
 INSERT OR IGNORE INTO system_state(key,value) VALUES('products_from_waits','1');`)
	if err != nil {
		return fmt.Errorf("create products: %w", err)
	}
	// Old negatives only ruled out ancestry. They cannot exclude a port.
	return s.ensureColumn(ctx, "product_release_misses", "patch_checked",
		`ALTER TABLE product_release_misses ADD COLUMN patch_checked INTEGER NOT NULL DEFAULT 0`)
}

const productFields = `id,thread_id,mission_id,session_id,message_id,kind,title,note,commit_id,url,path,node_id,repository,files_json,file_count,added,removed,asset_id,content_type,state,known,version,reason,checked,unchecked,created_at,changed_at,result_id,before_asset,unpushed`

// place is what tells one product of a conversation from another.
func (p Product) place() string {
	for _, at := range []string{p.Commit, p.URL, p.Path} {
		if at != "" {
			return at
		}
	}
	return "title:" + p.Title
}

// SaveProduct puts a product on record, or brings the one of the same place up to date.
// What is known of how far it is stays: whoever calls it a second time does not know better.
func (s *Store) SaveProduct(ctx context.Context, p Product, replaces string) error {
	files, err := json.Marshal(p.Files)
	if err != nil {
		return err
	}
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	at := dueTime(p.At)
	if p.Commit != "" {
		// A short wait can be expanded when the device identifies the commit.
		// Its prefix receipt is not proof for the full ID. The board will
		// be consulted again after registration, using this exact ID.
		if _, err = tx.ExecContext(ctx, `UPDATE OR IGNORE products SET commit_id=?1,place=?1,state='committed',known=0,version='',reason=''
 WHERE thread_id=?2 AND length(commit_id)>=7 AND length(commit_id) NOT IN (40,64) AND commit_id<>?1 AND ?1 LIKE commit_id||'%'
 AND state NOT IN ('replaced','dropped')`, p.Commit, p.Thread); err != nil {
			return err
		}
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO products(`+productFields+`,place) VALUES(?1,?2,?3,?4,?5,?6,?7,?8,?9,?10,?11,?12,?13,?14,?15,?16,?17,?18,?19,?20,?21,?22,?23,?24,?25,?26,?26,?28,?29,?30,?27)
 ON CONFLICT(thread_id,place) DO UPDATE SET mission_id=excluded.mission_id,session_id=excluded.session_id,message_id=excluded.message_id,kind=excluded.kind,title=excluded.title,
  note=coalesce(nullif(excluded.note,''),note),url=coalesce(nullif(excluded.url,''),url),node_id=coalesce(nullif(excluded.node_id,''),node_id),repository=coalesce(nullif(excluded.repository,''),repository),
  files_json=CASE WHEN excluded.file_count>0 THEN excluded.files_json ELSE files_json END,added=CASE WHEN excluded.file_count>0 THEN excluded.added ELSE added END,
  removed=CASE WHEN excluded.file_count>0 THEN excluded.removed ELSE removed END,file_count=max(excluded.file_count,file_count*(excluded.file_count=0)),
  asset_id=coalesce(nullif(excluded.asset_id,''),asset_id),content_type=coalesce(nullif(excluded.content_type,''),content_type),
  state=CASE WHEN known=1 AND excluded.state='committed' AND state<>'replaced' THEN state ELSE excluded.state END,
  known=CASE WHEN known=1 AND excluded.state='committed' THEN 1 ELSE excluded.known END,
  checked=coalesce(nullif(excluded.checked,''),checked),unchecked=excluded.unchecked,result_id=coalesce(nullif(excluded.result_id,''),result_id),before_asset=coalesce(nullif(excluded.before_asset,''),before_asset),unpushed=excluded.unpushed,changed_at=excluded.changed_at`,
		p.ID, p.Thread, p.Mission, p.Session, p.Message, p.Kind, p.Title, p.Note, p.Commit, p.URL, p.Path, p.Node, p.Repo, string(files), p.Count, p.Added, p.Removed,
		p.Asset, p.Media, p.State, p.Known, p.Version, p.Reason, p.Checked, p.Unchecked, at, p.place(), p.Result, p.Before, p.Unpushed); err != nil {
		return err
	}
	if replaces != "" {
		if _, err = tx.ExecContext(ctx, `UPDATE products SET state='replaced',changed_at=? WHERE thread_id=? AND title=? AND place<>?`, at, p.Thread, replaces, p.place()); err != nil {
			return err
		}
	}
	// The same thing in another commit is another try at it. What went live stays.
	if p.Commit != "" {
		if _, err = tx.ExecContext(ctx, `UPDATE products SET state='replaced',changed_at=? WHERE thread_id=? AND kind='code' AND title=? AND place<>? AND state NOT IN ('live','dropped')`, at, p.Thread, p.Title, p.place()); err != nil {
			return err
		}
	}
	// One that nobody named is of no use once what was made belongs to another.
	if _, err = tx.ExecContext(ctx, `DELETE FROM results WHERE guessed=1 AND thread_id=? AND NOT EXISTS(SELECT 1 FROM products WHERE result_id=results.id)`, p.Thread); err != nil {
		return err
	}
	return tx.Commit()
}

// ProductAt is what the one of this place is known by. It keeps the number it had first.
func (s *Store) ProductAt(ctx context.Context, p Product) (id string, err error) {
	err = s.writer.QueryRowContext(ctx, `SELECT id FROM products WHERE thread_id=? AND place=?`, p.Thread, p.place()).Scan(&id)
	return id, err
}

// WaitedCommit puts a commit on record that a conversation waits for. If what it made is
// there already, in better words, nothing changes.
func (s *Store) WaitedCommit(ctx context.Context, p Product) error {
	var there bool
	if err := s.writer.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM products WHERE thread_id=?1 AND commit_id<>'' AND (commit_id LIKE ?2||'%' OR ?2 LIKE commit_id||'%'))`, p.Thread, p.Commit).Scan(&there); err != nil || there {
		return err
	}
	var err error
	if p.Result, err = s.ResultFor(ctx, NamedResult{}, p.Thread, p.Message, p.Title, p.At); err != nil {
		return err
	}
	p.Kind, p.State, p.Known = "code", ProductCommitted, true
	return s.SaveProduct(ctx, p, "")
}

// ProductsIn lists what a conversation has made, the latest first.
func (s *Store) ProductsIn(ctx context.Context, tid domain.ThreadID) ([]Product, error) {
	return s.products(ctx, productFields, `WHERE thread_id=?`, tid)
}

// GetProduct reads one that belongs to him.
func (s *Store) GetProduct(ctx context.Context, id string) (Product, error) {
	list, err := s.products(ctx, productFields, `WHERE id=? AND thread_id IN (SELECT id FROM threads t WHERE `+hisOwn+`)`, id)
	if err == nil && len(list) == 0 {
		err = sql.ErrNoRows
	}
	if err != nil {
		return Product{}, err
	}
	return list[0], nil
}

func (s *Store) products(ctx context.Context, fields, where string, args ...any) ([]Product, error) {
	rows, err := s.reader.QueryContext(ctx, `SELECT `+fields+` FROM products `+where+` ORDER BY state IN ('replaced','dropped'),changed_at DESC,rowid DESC`, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []Product
	for rows.Next() {
		var p Product
		var files, at, changed string
		if err = rows.Scan(&p.ID, &p.Thread, &p.Mission, &p.Session, &p.Message, &p.Kind, &p.Title, &p.Note, &p.Commit, &p.URL, &p.Path, &p.Node, &p.Repo, &files, &p.Count, &p.Added, &p.Removed,
			&p.Asset, &p.Media, &p.State, &p.Known, &p.Version, &p.Reason, &p.Checked, &p.Unchecked, &at, &changed, &p.Result, &p.Before, &p.Unpushed); err != nil {
			return nil, err
		}
		if err = json.Unmarshal([]byte(files), &p.Files); err != nil {
			return nil, err
		}
		p.At, p.Changed = parseTime(at), parseTime(changed)
		out = append(out, p)
	}
	return out, rows.Err()
}

// Release is how far the tool that releases changes says a commit is.
type Release struct{ Commit, State, Version, Reason string }

// FollowReleases takes over how far commits are, and names the conversations for which
// that is news.
func (s *Store) FollowReleases(ctx context.Context, list []Release, now time.Time, conflicts ...ReleaseCheckout) (moved []domain.ThreadID, err error) {
	other, err := json.Marshal(conflicts)
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	var results []string
	for _, r := range list { // the latest word on a commit comes first
		r.Commit = strings.ToLower(r.Commit)
		// A failed attempt cannot undo evidence that the same change shipped.
		live, recorded := seen[r.Commit]
		if len(r.Commit) < 7 || recorded && (live || r.State != "live") {
			continue
		}
		seen[r.Commit] = r.State == "live"
		rows, err := s.writer.QueryContext(ctx, `UPDATE products SET state=?1,known=1,version=?2,reason=?3,changed_at=?4
 WHERE commit_id<>'' AND length(commit_id)>=7 AND (commit_id=?5 OR (length(commit_id) NOT IN (40,64) AND ?5 LIKE commit_id||'%'))
 AND state NOT IN ('replaced','dropped') AND (state<>'live' OR ?1='live') AND (state<>?1 OR version<>?2 OR reason<>?3)
 AND NOT EXISTS (SELECT 1 FROM json_each(?6) c WHERE json_extract(c.value,'$.Node')=products.node_id
 AND json_extract(c.value,'$.Repo')=products.repository) RETURNING thread_id,result_id`,
			r.State, r.Version, r.Reason, dueTime(now), r.Commit, string(other))
		if err != nil {
			return moved, err
		}
		for rows.Next() {
			var tid domain.ThreadID
			var res string
			if err = rows.Scan(&tid, &res); err != nil {
				break
			}
			moved, results = append(moved, tid), append(results, res)
		}
		if err = errors.Join(err, rows.Err(), rows.Close()); err != nil {
			return moved, err
		}
	}
	if len(results) > 0 {
		raw, _ := json.Marshal(results)
		_, err = s.writer.ExecContext(ctx, `UPDATE results SET changed_at=?1 WHERE id IN (SELECT value FROM json_each(?2))`, dueTime(now), string(raw))
	}
	return moved, err
}

// LeaveQueue corrects what still waits for a release although no board lists it any longer: it
// was taken out. Where nobody can look the commit up, as it is only known from a wait, a later
// one of that conversation has taken its place. None of it is news, so neither time moves.
func (s *Store) LeaveQueue(ctx context.Context, listed []string) (moved []domain.ThreadID, err error) {
	raw, err := json.Marshal(listed)
	if err != nil {
		return nil, err
	}
	rows, err := s.writer.QueryContext(ctx, `UPDATE products SET known=1,version='',reason='',
 state=CASE WHEN repository='' AND EXISTS(SELECT 1 FROM products x WHERE x.thread_id=products.thread_id AND x.commit_id<>''
  AND x.rowid>products.rowid AND x.state NOT IN ('replaced','dropped')) THEN 'replaced' ELSE 'committed' END
 WHERE state IN ('queued','checking') AND known=1 AND commit_id<>''
 AND NOT EXISTS(SELECT 1 FROM json_each(?) b WHERE b.value LIKE commit_id||'%' OR commit_id LIKE b.value||'%') RETURNING thread_id`, string(raw))
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var tid domain.ThreadID
		if err = rows.Scan(&tid); err != nil {
			return moved, err
		}
		moved = append(moved, tid)
	}
	return moved, rows.Err()
}

// ReleaseCheckout identifies a checkout known to belong to another repository.
type ReleaseCheckout struct {
	Node domain.NodeID
	Repo string
}

// RecordInclusions applies a publisher's explicit original commit list. Never
// match a prefix, move an old result to the top, or replace a live receipt.
// Older products sometimes have no checkout information at all.
func (s *Store) RecordInclusions(ctx context.Context, versions map[string]string, conflicts []ReleaseCheckout) ([]domain.ThreadID, error) {
	ids, err := json.Marshal(versions)
	if err != nil {
		return nil, err
	}
	other, err := json.Marshal(conflicts)
	if err != nil {
		return nil, err
	}
	// Include the partial index predicate so SQLite looks up each original
	// once instead of scanning the entire receipt list for every product.
	rows, err := s.writer.QueryContext(ctx, `UPDATE products SET state='live',known=1,version=i.value,reason=''
 FROM json_each(?1) i WHERE products.commit_id<>'' AND products.commit_id=i.key AND length(products.commit_id) IN (40,64)
 AND state IN ('committed','queued','checking','failed','held')
 AND NOT EXISTS (SELECT 1 FROM json_each(?2) c WHERE json_extract(c.value,'$.Node')=products.node_id
 AND json_extract(c.value,'$.Repo')=products.repository) RETURNING thread_id`, string(ids), string(other))
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var moved []domain.ThreadID
	for rows.Next() {
		var tid domain.ThreadID
		if err := rows.Scan(&tid); err != nil {
			return moved, err
		}
		moved = append(moved, tid)
	}
	return moved, rows.Err()
}

const releaseCandidate = `state IN ('committed','failed','held')`

// ReleaseCandidates omits only conclusive misses for this exact published
// commit. An RPC failure, or a different version, must allow another look.
func (s *Store) ReleaseCandidates(ctx context.Context, board, tip string) ([]Product, error) {
	rows, err := s.reader.QueryContext(ctx, `SELECT id,thread_id,commit_id,node_id,repository FROM products p
 WHERE `+releaseCandidate+` AND commit_id<>'' AND node_id<>'' AND repository<>''
 AND NOT EXISTS (SELECT 1 FROM product_release_misses m WHERE m.product_id=p.id AND m.commit_id=p.commit_id
 AND m.node_id=p.node_id AND m.repository=p.repository AND m.board=? AND m.tip=? AND m.patch_checked=1) ORDER BY p.rowid DESC`, board, tip)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var list []Product
	for rows.Next() {
		var p Product
		if err := rows.Scan(&p.ID, &p.Thread, &p.Commit, &p.Node, &p.Repo); err != nil {
			return nil, err
		}
		list = append(list, p)
	}
	return list, rows.Err()
}

// RecordInRelease never overwrites a later direct receipt or a replacement
// made while the device was looking. The product keeps its own commit.
func (s *Store) RecordInRelease(ctx context.Context, p Product, board, tip, version string, included bool) (bool, error) {
	if !included {
		res, err := s.writer.ExecContext(ctx, `INSERT INTO product_release_misses
 (product_id,commit_id,node_id,repository,board,tip,patch_checked) SELECT id,commit_id,node_id,repository,?,?,1 FROM products
 WHERE id=? AND commit_id=? AND node_id=? AND repository=? AND `+releaseCandidate+`
 ON CONFLICT DO UPDATE SET patch_checked=1 WHERE patch_checked=0`, board, tip, p.ID, p.Commit, p.Node, p.Repo)
		if err != nil {
			return false, err
		}
		n, err := res.RowsAffected()
		return n > 0, err
	}
	// Finding out that a commit went out with a batch changes nothing about the
	// matter, so neither time moves: it would put old matters on top as new.
	res, err := s.writer.ExecContext(ctx, `UPDATE products SET state='live',known=1,version=?,reason=''
 WHERE id=? AND commit_id=? AND node_id=? AND repository=? AND `+releaseCandidate,
		version, p.ID, p.Commit, p.Node, p.Repo)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}
