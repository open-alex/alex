// Package history is a one-way, offline import of Alex conversations.
// No imported row belongs to a live chat, model, command or scheduling table.
package history

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

const Path = "hub/history/alex-v2.zip"
const indexLimit = 128 << 20
const fileLimit = 256 << 20

type Thread struct {
	ID      string    `json:"id"`
	Title   string    `json:"title"`
	Source  string    `json:"source"`
	State   string    `json:"state"`
	Created time.Time `json:"created_at"`
	Updated time.Time `json:"updated_at"`
	Turns   []Turn    `json:"turns"`
	Records []Record  `json:"records,omitempty"`
}
type Turn struct {
	ID        string    `json:"id"`
	Seq       int       `json:"seq"`
	User      string    `json:"user"`
	Assistant string    `json:"assistant"`
	Status    string    `json:"status"`
	At        time.Time `json:"at"`
	Files     []string  `json:"files,omitempty"`
}
type Record struct {
	Kind  string    `json:"kind"`
	State string    `json:"state"`
	Title string    `json:"title"`
	Text  string    `json:"text,omitempty"`
	At    time.Time `json:"at"`
}
type File struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Size   int64  `json:"size"`
	Digest string `json:"sha256"`
	Thread string `json:"thread,omitempty"`
}
type Archive struct {
	Format  string   `json:"format"`
	Threads []Thread `json:"threads"`
	Files   []File   `json:"files"`
	Other   []Record `json:"other,omitempty"`
	source  string
	byID    map[string]int
}
type Stats struct {
	Threads int `json:"threads"`
	Turns   int `json:"turns"`
	Files   int `json:"files"`
	Records int `json:"records"`
}

func (a *Archive) Stats() Stats {
	s := Stats{Threads: len(a.Threads), Files: len(a.Files), Records: len(a.Other)}
	for _, t := range a.Threads {
		s.Turns += len(t.Turns)
		s.Records += len(t.Records)
	}
	return s
}
func (a *Archive) Thread(id string) *Thread {
	if n, ok := a.byID[id]; ok {
		return &a.Threads[n]
	}
	return nil
}
func (a *Archive) FindFile(id string) (File, bool) {
	for _, f := range a.Files {
		if id == f.ID {
			return f, true
		}
	}
	return File{}, false
}
func (a *Archive) FileBytes(f File) ([]byte, error) {
	z, err := zip.OpenReader(a.source)
	if err != nil {
		return nil, err
	}
	defer func() { _ = z.Close() }()
	return readFile(&z.Reader, f)
}
func readFile(z *zip.Reader, f File) ([]byte, error) {
	if f.Size < 0 || f.Size > fileLimit || len(f.Digest) != 64 {
		return nil, fmt.Errorf("invalid attachment metadata")
	}
	b, err := readEntry(z, "assets/"+f.Digest, f.Size)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(b)
	if int64(len(b)) != f.Size || hex.EncodeToString(sum[:]) != f.Digest {
		return nil, fmt.Errorf("historical attachment failed integrity check")
	}
	return b, nil
}
func readEntry(z *zip.Reader, name string, limit int64) ([]byte, error) {
	r, e := z.Open(name)
	if e != nil {
		return nil, e
	}
	b, e := io.ReadAll(io.LimitReader(r, limit+1))
	if e = errors.Join(e, r.Close()); e != nil {
		return nil, e
	}
	if int64(len(b)) > limit {
		return nil, fmt.Errorf("oversize historical record")
	}
	return b, nil
}

var safeID = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,96}$`)

func Load(file string) (*Archive, error) {
	st, e := os.Lstat(file)
	if e != nil {
		return nil, e
	}
	if !st.Mode().IsRegular() {
		return nil, fmt.Errorf("history must be a regular file")
	}
	z, e := zip.OpenReader(file)
	if e != nil {
		return nil, e
	}
	defer func() { _ = z.Close() }()
	b, e := readEntry(&z.Reader, "index.json", indexLimit)
	if e != nil {
		return nil, e
	}
	a := &Archive{source: file, byID: map[string]int{}}
	if err := json.Unmarshal(b, a); err != nil {
		return nil, err
	}
	if a.Format != "alex-history-v1" {
		return nil, fmt.Errorf("unsupported archive format")
	}
	for n, t := range a.Threads {
		if !safeID.MatchString(t.ID) || a.Thread(t.ID) != nil {
			return nil, fmt.Errorf("invalid or duplicate archived thread ID")
		}
		a.byID[t.ID] = n
	}
	files := make(map[string]bool)
	for _, f := range a.Files {
		if !safeID.MatchString(f.ID) || files[f.ID] {
			return nil, fmt.Errorf("invalid or duplicate archived file ID")
		}
		if _, err := readFile(&z.Reader, f); err != nil {
			return nil, err
		}
		files[f.ID] = true
	}
	return a, nil
}

// OpenSource uses a consistent snapshot and refuses implicit creation or a
// symlink into a different home. The caller never attaches the source to a
// connection that can write to it.
func OpenSource(ctx context.Context, root string) (*sql.DB, error) {
	name, err := filepath.Abs(filepath.Join(root, "db", "alex.db"))
	if err != nil {
		return nil, err
	}
	st, err := os.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() {
		return nil, fmt.Errorf("expected an Alex Hub database")
	}
	u := url.URL{Scheme: "file", Path: name, RawQuery: "mode=ro&_pragma=query_only(1)&_pragma=busy_timeout(5000)"}
	d, err := sql.Open("sqlite", u.String())
	if err != nil {
		return nil, err
	}
	d.SetMaxOpenConns(1)
	var ok string
	if err = d.QueryRowContext(ctx, "PRAGMA quick_check").Scan(&ok); err != nil || ok != "ok" {
		_ = d.Close()
		return nil, fmt.Errorf("cannot verify source database")
	}
	return d, nil
}
func visit(ctx context.Context, tx *sql.Tx, q string, fn func(*sql.Rows) error) error {
	rows, e := tx.QueryContext(ctx, q)
	if e != nil {
		return e
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		if e = fn(rows); e != nil {
			return e
		}
	}
	return rows.Err()
}

func Import(ctx context.Context, root, home string) (Stats, error) {
	var empty Stats
	db, err := OpenSource(ctx, root)
	if err != nil {
		return empty, err
	}
	defer func() { _ = db.Close() }()
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return empty, err
	}
	defer func() { _ = tx.Rollback() }()
	var n int
	if err = tx.QueryRowContext(ctx, `SELECT count(*) FROM users WHERE role='owner'`).Scan(&n); err != nil || n != 1 {
		return empty, fmt.Errorf("a single-owner Alex v2 Hub is required")
	}
	if err = tx.QueryRowContext(ctx, `SELECT count(*) FROM threads t WHERE NOT EXISTS (SELECT 1 FROM users u WHERE u.role='owner' AND u.id=t.owner_user_id AND u.tenant_id=t.tenant_id)`).Scan(&n); err != nil || n != 0 {
		return empty, fmt.Errorf("thread ownership mismatch")
	}
	a := &Archive{Format: "alex-history-v1", byID: map[string]int{}}
	if err = visit(ctx, tx, `SELECT id,title,source_channel,state,created_at,updated_at FROM threads ORDER BY updated_at DESC,id`, func(r *sql.Rows) error {
		t := Thread{Turns: []Turn{}}
		var created, updated int64
		if e := r.Scan(&t.ID, &t.Title, &t.Source, &t.State, &created, &updated); e != nil {
			return e
		}
		t.Created = time.Unix(0, created).UTC()
		t.Updated = time.Unix(0, updated).UTC()
		t.Source, _, _ = strings.Cut(t.Source, ":")
		a.byID[t.ID] = len(a.Threads)
		a.Threads = append(a.Threads, t)
		return nil
	}); err != nil {
		return empty, err
	}
	if err = visit(ctx, tx, `SELECT t.id,t.thread_id,t.seq,t.user_text,t.assistant_text,t.status,t.created_at,coalesce(t.attachments_json,'') FROM turns t ORDER BY t.thread_id,t.seq,t.id`, func(r *sql.Rows) error {
		var tid, raw string
		var at int64
		var x Turn
		if e := r.Scan(&x.ID, &tid, &x.Seq, &x.User, &x.Assistant, &x.Status, &at, &raw); e != nil {
			return e
		}
		t := a.Thread(tid)
		if t == nil {
			return fmt.Errorf("orphaned historical turn")
		}
		x.At = time.Unix(0, at).UTC()
		var refs []struct {
			ID string `json:"artifact_id"`
		}
		if raw != "" && json.Unmarshal([]byte(raw), &refs) != nil {
			return fmt.Errorf("malformed attachment list")
		}
		for _, ref := range refs {
			if ref.ID != "" {
				x.Files = append(x.Files, ref.ID)
			}
		}
		t.Turns = append(t.Turns, x)
		return nil
	}); err != nil {
		return empty, err
	}
	// Keep historical outcomes as evidence only. No prompts, runtime metadata,
	// credentials, private tool inputs or callbacks are imported as executable state.
	for _, q := range []string{
		`SELECT thread_id,'matter',state,title,'',created_at FROM matters ORDER BY created_at,id`,
		`SELECT coalesce(nullif(r.thread_id,''),m.thread_id,''),'run',r.state,coalesce(s.name,''),coalesce(r.summary,''),r.created_at FROM runs r LEFT JOIN steps s ON s.id=r.step_id LEFT JOIN matters m ON m.id=r.matter_id ORDER BY r.created_at,r.id`,
		`SELECT coalesce(nullif(g.thread_id,''),m.thread_id,''),'decision',g.state,g.title,coalesce(g.summary,'')||CASE WHEN coalesce(g.decision_note,'')='' THEN '' ELSE char(10)||g.decision_note END,g.created_at FROM gates g LEFT JOIN matters m ON m.id=g.matter_id ORDER BY g.created_at,g.id`,
	} {
		if err = visit(ctx, tx, q, func(r *sql.Rows) error {
			var tid string
			var v Record
			var at int64
			if e := r.Scan(&tid, &v.Kind, &v.State, &v.Title, &v.Text, &at); e != nil {
				return e
			}
			v.At = time.Unix(0, at).UTC()
			if t := a.Thread(tid); t != nil {
				t.Records = append(t.Records, v)
			} else {
				a.Other = append(a.Other, v)
			}
			return nil
		}); err != nil {
			return empty, err
		}
	}
	dir := filepath.Join(home, "hub/history")
	if err = os.MkdirAll(dir, 0700); err != nil {
		return empty, err
	}
	tmp, err := os.CreateTemp(dir, ".import-*")
	if err != nil {
		return empty, err
	}
	defer func() { _ = tmp.Close(); _ = os.Remove(tmp.Name()) }()
	z := zip.NewWriter(tmp)
	reader, err := os.OpenRoot(root)
	if err != nil {
		return empty, err
	}
	defer func() { _ = reader.Close() }()
	wrote := map[string]bool{}
	if err = visit(ctx, tx, `SELECT a.id,a.name,a.size_bytes,a.sha256,a.blob_rel_path,coalesce(nullif(r.thread_id,''),m.thread_id,'') FROM artifacts a LEFT JOIN runs r ON a.run_id=r.id LEFT JOIN matters m ON m.id=a.matter_id ORDER BY a.id`, func(r *sql.Rows) error {
		var file File
		var rel string
		if e := r.Scan(&file.ID, &file.Name, &file.Size, &file.Digest, &rel, &file.Thread); e != nil {
			return e
		}
		if !fs.ValidPath(rel) || !strings.HasPrefix(rel, "blobs/artifacts/") || len(file.Digest) != 64 || file.Size < 0 || file.Size > fileLimit {
			return fmt.Errorf("invalid document path or size")
		}
		file.Name = path.Base(file.Name)
		if !wrote[file.Digest] {
			st, e := reader.Lstat(rel)
			if e != nil {
				return e
			}
			if !st.Mode().IsRegular() || st.Size() != file.Size {
				return fmt.Errorf("file changed during import")
			}
			f, e := reader.Open(rel)
			if e != nil {
				return e
			}
			defer func() { _ = f.Close() }()
			dest, e := z.Create("assets/" + file.Digest)
			if e != nil {
				return e
			}
			h := sha256.New()
			n, e := io.Copy(io.MultiWriter(dest, h), io.LimitReader(f, file.Size+1))
			if e != nil || n != file.Size || hex.EncodeToString(h.Sum(nil)) != file.Digest {
				return fmt.Errorf("source document checksum mismatch")
			}
			wrote[file.Digest] = true
		}
		a.Files = append(a.Files, file)
		return nil
	}); err != nil {
		return empty, err
	}
	w, err := z.Create("index.json")
	if err != nil {
		return empty, err
	}
	if err = json.NewEncoder(w).Encode(a); err != nil {
		return empty, err
	}
	if err = errors.Join(z.Close(), tmp.Sync(), tmp.Close()); err != nil {
		return empty, err
	}
	if err = tx.Commit(); err != nil {
		return empty, err
	}
	check, err := Load(tmp.Name())
	if err != nil {
		return empty, err
	}
	if check.Stats() != a.Stats() {
		return empty, fmt.Errorf("archive count mismatch")
	}
	dest := filepath.Join(home, Path)
	if err = os.Link(tmp.Name(), dest); err != nil {
		if !os.IsExist(err) {
			return empty, err
		}
		prior, e := Load(dest)
		if e != nil {
			return empty, e
		}
		first, e := json.Marshal(prior)
		if e != nil {
			return empty, e
		}
		second, e := json.Marshal(check)
		if e != nil {
			return empty, e
		}
		if !bytes.Equal(first, second) {
			return empty, fmt.Errorf("a different history is already installed, refusing overwrite")
		}
	}
	return a.Stats(), nil
}

type Row struct {
	ID      string    `json:"id"`
	Title   string    `json:"title"`
	Source  string    `json:"source"`
	Updated time.Time `json:"updated_at"`
	Count   int       `json:"count"`
	Match   string    `json:"match,omitempty"`
}

func (a *Archive) Rows(query string) []Row {
	q := strings.ToLower(strings.TrimSpace(query))
	match := func(s string) bool { return strings.Contains(strings.ToLower(s), q) }
	rows := []Row{}
	for i := range a.Threads {
		t := &a.Threads[i]
		row := Row{ID: t.ID, Title: t.Title, Source: t.Source, Updated: t.Updated, Count: len(t.Turns)}
		if q != "" && !match(t.Title) {
			pos := slices.IndexFunc(t.Turns, func(x Turn) bool { return match(x.User) || match(x.Assistant) })
			if pos < 0 {
				if !slices.ContainsFunc(t.Records, func(x Record) bool { return match(x.Text) || match(x.Title) }) {
					continue
				}
				row.Match = "records"
			} else {
				row.Match = t.Turns[pos].ID
			}
		}
		rows = append(rows, row)
	}
	return rows
}
