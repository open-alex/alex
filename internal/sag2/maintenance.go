package sag2

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"
)

const undoWindow = 24 * time.Hour
const pendingChange = ".pending-revision.json"

// Keep both versions in Markdown. The small redo record is private, skipped by
// indexing and normally exists only while replacing two files. Reopening after
// an interrupted write finishes the same change before serving queries.
type replacement struct {
	OldPath string
	OldText string
	NewPath string
	NewText string
}

func safeParents(dir, rel string) error {
	current := dir
	for _, part := range strings.Split(filepath.ToSlash(filepath.Dir(rel)), "/") {
		if part == "." {
			continue
		}
		if part == ".." || part == "" {
			return errors.New("invalid knowledge directory")
		}
		current = filepath.Join(current, part)
		st, err := os.Lstat(current)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil || !st.IsDir() {
			return errors.New("unsafe knowledge directory")
		}
	}
	return nil
}

func (r replacement) apply(dir string) error {
	for _, f := range []struct{ path, text string }{{r.OldPath, r.OldText}, {r.NewPath, r.NewText}} {
		if !fs.ValidPath(f.path) || !strings.HasSuffix(f.path, ".md") || strings.HasPrefix(f.path, ".") {
			return errors.New("invalid knowledge revision path")
		}
		if err := safeParents(dir, f.path); err != nil {
			return err
		}
		if err := atomicWriteFile(filepath.Join(dir, f.path), []byte(f.text), 0600); err != nil {
			return err
		}
	}
	return nil
}

func (idx *Index) ready() error {
	if _, err := os.Lstat(filepath.Join(idx.knowledgeDir, pendingChange)); !errors.Is(err, os.ErrNotExist) {
		return errors.New("knowledge revision pending recovery")
	}
	return nil
}

func removeIndexedDoc(ctx context.Context, tx *sql.Tx, id string) error {
	for _, stmt := range []string{
		"DELETE FROM sag2_chunks_fts WHERE doc_id=?1",
		"DELETE FROM sag2_chunks WHERE doc_id=?1",
		"DELETE FROM sag2_links WHERE src_doc_id=?1 OR dst_doc_id=?1",
		"DELETE FROM sag2_docs WHERE id=?1",
		"DELETE FROM sag2_expiry WHERE doc_id=?1",
	} {
		if _, err := tx.ExecContext(ctx, stmt, id); err != nil {
			return err
		}
	}
	return nil
}

func (idx *Index) recoverReplacement(ctx context.Context) error {
	marker := filepath.Join(idx.knowledgeDir, pendingChange)
	raw, err := os.ReadFile(marker)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var r replacement
	if err = json.Unmarshal(raw, &r); err != nil {
		return err
	}
	before := ParseMarkdown(r.OldText, "", "")
	after := ParseMarkdown(r.NewText, "", "")
	if before.Status != "superseded" || before.SupersededBy != after.ID || before.AgentID != after.AgentID || r.NewPath != docPath(after) || before.ID == after.ID {
		return errors.New("invalid knowledge recovery record")
	}
	if err = r.apply(idx.knowledgeDir); err != nil {
		return err
	}
	if _, err = idx.Rebuild(ctx); err != nil {
		return err
	}
	if err = idx.record(ctx, before.ID, "supersede", revision(before)); err != nil {
		return err
	}
	if err = idx.record(ctx, after.ID, "write", revision(after)); err != nil {
		return err
	}
	return os.Remove(marker)
}

// Never replace unrelated entries just because two snippets share vocabulary.
func sameSubject(old, next Document) bool {
	return old.AgentID == next.AgentID && old.Kind == next.Kind && old.TrustOrigin == next.TrustOrigin && (old.Status == "active" || old.Status == "expired") &&
		old.VisibilityRank == next.VisibilityRank && strings.TrimSpace(old.Title) == strings.TrimSpace(next.Title) && old.SourceRef == next.SourceRef
}

// source is the file that has the previous version now. Unless that keeps its ID,
// it is not where it goes.
func (idx *Index) persistReplacement(source string, previous, next Document) error {
	for _, path := range []string{source, previous.Path} {
		if err := safeParents(idx.knowledgeDir, path); err != nil {
			return err
		}
	}
	raw, err := os.ReadFile(filepath.Join(idx.knowledgeDir, source))
	if err != nil {
		return err
	}
	// Edit only lifecycle fields. Preserve custom frontmatter and the original
	// body, including headings, aliases and links that are not understood here.
	text := strings.ReplaceAll(string(raw), "\r\n", "\n")
	front, body, ok := strings.Cut(strings.TrimPrefix(text, "---\n"), "\n---\n")
	if !ok || !strings.HasPrefix(text, "---\n") { // written by hand
		front, body, _ = strings.Cut(strings.TrimPrefix(RenderMarkdown(previous), "---\n"), "\n---\n")
	}
	fields := []string{"---"}
	for _, line := range strings.Split(front, "\n") {
		k, _, _ := strings.Cut(line, ":")
		if !slices.Contains([]string{"id", "agent_id", "status", "superseded_by", "updated_at"}, k) {
			fields = append(fields, line)
		}
	}
	fields = append(fields, "id: "+previous.ID, "agent_id: "+previous.AgentID, "updated_at: "+previous.UpdatedAt, "status: superseded", "superseded_by: "+next.ID, "---", body)
	change := replacement{previous.Path, strings.Join(fields, "\n"), next.Path, RenderMarkdown(next)}
	data, err := json.Marshal(change)
	if err != nil {
		return err
	}
	if err = atomicWriteFile(filepath.Join(idx.knowledgeDir, pendingChange), data, 0600); err != nil {
		return err
	}
	return change.apply(idx.knowledgeDir)
}

// Correct requires the caller's last observed revision. A concurrent change
// cannot turn an edit into an unrelated new memory.
func (idx *Index) Correct(ctx context.Context, agent, id, version, body string) (Document, error) {
	return idx.Revise(ctx, agent, id, version, body, nil)
}
func (idx *Index) Revise(ctx context.Context, agent, id, version, body string, until *string) (Document, error) {
	idx.mutate.Lock()
	defer idx.mutate.Unlock()
	doc, err := idx.ReadDoc(ctx, id, domain.VisibilityPrivate)
	if err != nil || !owned(doc, agent) || revision(doc) != version || (doc.Status != "active" && doc.Status != "expired") || strings.TrimSpace(body) == "" {
		return Document{}, say.Errorf("记录已变化，请重新加载")
	}
	body = protocol.Scrub(body)
	if strings.TrimSpace(body) == doc.Body && (until == nil || doc.ValidUntil == *until) {
		return doc, nil
	}
	if until != nil {
		doc.ValidUntil = *until
	}
	doc.Status = "active"
	doc.ID = ""
	doc.Body = strings.TrimSpace(body)
	doc.Links = nil
	next, _, err := idx.writeDoc(ctx, doc, 1, id)
	return next, err
}

func owned(doc Document, agent string) bool {
	return agent != "" && agent != "shared" && doc.AgentID == agent && doc.TrustOrigin == domain.TrustDomainOwner
}

// answers tells whether it is up to the owner who reads a document. What all his
// agents share he cannot edit on the page, but this he can say.
func answers(doc Document, agent string) bool {
	return doc.Status == "active" && (owned(doc, agent) || doc.AgentID == "shared" && doc.TrustOrigin == domain.TrustDomainOwner)
}

func revision(d Document) string {
	rank := fmt.Sprint(d.VisibilityRank)
	if d.AsksPublic {
		rank += " asks"
	}
	return domain.ComputeHash(d.ID, d.AgentID, d.Kind, d.Status, d.Title, d.Body, d.UpdatedAt, d.ValidUntil, d.SourceRef, rank)
}

// Digest changes with what a document says, and with nothing else.
func (d Document) Digest() string { return domain.ComputeHash(d.Title, d.Body) }

// Shelf is what others get to read: whatever the owner made public and, of the
// documents that he picked for them, those that still say what they said then.
// picked has the digest of each. state changes with any of it.
func (idx *Index) Shelf(ctx context.Context, agent string, picked map[string]string) (also []string, state string, err error) {
	idx.mutate.Lock()
	defer idx.mutate.Unlock()
	for id, digest := range picked {
		if doc, err := idx.ReadDoc(ctx, id, domain.VisibilityPrivate); err == nil && doc.Status == "active" && doc.Kind != "archive" && doc.Digest() == digest && (doc.AgentID == agent || doc.AgentID == "shared") {
			also = append(also, id)
		}
	}
	slices.Sort(also)
	var public string
	err = idx.reader.QueryRowContext(ctx, `SELECT coalesce(group_concat(id||' '||body_hash,char(10) ORDER BY id),'') FROM sag2_docs d WHERE agent_id IN (?,'shared') AND status='active' AND kind<>'archive' AND visibility_rank=?
 AND NOT EXISTS(SELECT 1 FROM sag2_expiry x WHERE x.doc_id=d.id AND x.until_unix<=unixepoch())`, agent, domain.VisibilityExternalSafe).Scan(&public)
	for _, id := range also {
		public += "\n" + id + " " + picked[id]
	}
	return also, domain.ComputeHash(public), err
}

// Publish answers a model that asked to let others read what it wrote down, or
// takes back that they may. Only the owner does this, and only for the very text
// that he has seen.
func (idx *Index) Publish(ctx context.Context, agent, id, version string, public bool) error {
	idx.mutate.Lock()
	defer idx.mutate.Unlock()
	doc, err := idx.ReadDoc(ctx, id, domain.VisibilityPrivate)
	if err != nil || !answers(doc, agent) || !doc.AsksPublic && (public || doc.AgreedAt == "") || revision(doc) != version {
		return say.Errorf("记录已变化，请重新加载")
	}
	doc.AsksPublic, doc.AgreedAt = false, ""
	if public {
		doc.VisibilityRank, doc.AgreedAt = domain.VisibilityExternalSafe, time.Now().UTC().Format(time.RFC3339)
	} else if doc.VisibilityRank == domain.VisibilityExternalSafe {
		doc.VisibilityRank = domain.VisibilityPrivate
	}
	_, _, err = idx.writeDoc(ctx, doc, 1, "")
	return err
}

type Entry struct {
	ID         string    `json:"id"`
	Title      string    `json:"title"`
	Kind       string    `json:"kind"`
	Content    string    `json:"content"`
	Source     string    `json:"source"`
	Updated    string    `json:"updated"`
	Status     string    `json:"status"`
	ValidUntil string    `json:"valid_until,omitempty"`
	Version    string    `json:"revision"`
	ReplacedBy string    `json:"replaced_by,omitempty"`
	Expires    string    `json:"expires,omitempty"`
	Visibility int       `json:"visibility"`
	Links      []DocLink `json:"links,omitempty"`
	Editable   bool      `json:"editable"`
	Shared     bool      `json:"shared"`
	AsksPublic bool      `json:"asks_public,omitempty"`
	Digest     string    `json:"digest"`          // of what it says
	Words      []string  `json:"words,omitempty"` // others that it can be found by
}

func entry(d Document, agent string) Entry {
	return Entry{Words: slices.Concat(d.Aliases, d.Tags), Digest: d.Digest(), ValidUntil: d.ValidUntil, Links: d.Links, ID: d.ID, Title: d.Title, Kind: d.Kind, Content: d.Body, Source: d.SourceRef, Updated: d.UpdatedAt, Status: d.Status, Version: revision(d), ReplacedBy: d.SupersededBy, Visibility: d.VisibilityRank, Editable: owned(d, agent) && (d.Status == "active" || d.Status == "expired"), Shared: d.AgentID == "shared", AsksPublic: d.AsksPublic && answers(d, agent)}
}

// Inventory is for the direct local owner only. Trash exposes title and expiry
// but never the old text to the chat, the index, or the normal reading view.
func (idx *Index) Inventory(ctx context.Context, agent string) ([]Entry, error) {
	idx.mutate.Lock()
	defer idx.mutate.Unlock()
	rows, err := idx.reader.QueryContext(ctx, "SELECT id FROM sag2_docs WHERE agent_id IN (?, 'shared') ORDER BY updated_at DESC,id", agent)
	if err != nil {
		return nil, err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err = rows.Scan(&id); err != nil {
			_ = rows.Close()
			return nil, err
		}
		ids = append(ids, id)
	}
	if err = rows.Close(); err != nil {
		return nil, err
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	out := []Entry{}
	for _, id := range ids {
		d, e := idx.ReadDoc(ctx, id, domain.VisibilityPrivate)
		if e != nil {
			return nil, e
		}
		if d.AgentID == agent || d.AgentID == "shared" {
			out = append(out, entry(d, agent))
		}
	}
	files, err := os.ReadDir(filepath.Join(idx.knowledgeDir, ".trash"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	for _, f := range files {
		if !strings.HasSuffix(f.Name(), ".md") || !f.Type().IsRegular() {
			continue
		}
		d, expires, e := idx.trashed(agent, strings.TrimSuffix(f.Name(), ".md"), time.Now())
		if e != nil {
			continue
		}
		out = append(out, Entry{ID: d.ID, Title: d.Title, Kind: d.Kind, Version: revision(d), Status: "forgotten", Expires: expires.UTC().Format(time.RFC3339)})
	}
	return out, nil
}
func (idx *Index) trashed(agent, id string, now time.Time) (Document, time.Time, error) {
	var empty Document
	var zero time.Time
	invalid := say.Errorf("记录不可恢复或已超过 24 小时")
	if id == "" || id != safeFilePart(id) || strings.HasPrefix(id, ".") {
		return empty, zero, invalid
	}
	root, err := os.OpenRoot(idx.knowledgeDir)
	if err != nil {
		return empty, zero, err
	}
	defer func() { _ = root.Close() }()
	path := filepath.Join(".trash", id+".md")
	st, err := root.Lstat(path)
	if err != nil || !st.Mode().IsRegular() || !now.Before(st.ModTime().Add(undoWindow)) {
		return empty, zero, invalid
	}
	raw, err := root.ReadFile(path)
	if err != nil {
		return empty, zero, err
	}
	d := parseMarkdown(string(raw), id, "shared", stamp(st))
	if !owned(d, agent) || d.ID != id || d.Status != "active" {
		return empty, zero, invalid
	}
	return d, st.ModTime().Add(undoWindow), nil
}
func (idx *Index) Restore(ctx context.Context, agent, id string) error {
	idx.mutate.Lock()
	defer idx.mutate.Unlock()
	if err := idx.ready(); err != nil {
		return err
	}
	d, _, err := idx.trashed(agent, id, time.Now())
	if err != nil {
		return err
	}
	d.Path = docPath(d)
	if err = safeParents(idx.knowledgeDir, d.Path); err != nil {
		return err
	}
	var found int
	if e := idx.reader.QueryRowContext(ctx, "SELECT 1 FROM sag2_docs WHERE id=?", id).Scan(&found); !errors.Is(e, sql.ErrNoRows) {
		return say.Errorf("同名记录已存在，无法恢复")
	}
	if _, err = os.Lstat(filepath.Join(idx.knowledgeDir, d.Path)); !errors.Is(err, os.ErrNotExist) {
		return say.Errorf("目标文件已存在")
	}
	old, err := idx.versions(ctx, id)
	if err != nil {
		return err
	}
	tx, err := idx.writer.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	var moves [][2]string
	var back []change
	for _, v := range append([]Document{d}, old...) {
		src := filepath.Join(".trash", v.ID+".md")
		if v.ID != id && v.Path != src { // was never forgotten
			continue
		}
		v.Path = docPath(v)
		if err = safeParents(idx.knowledgeDir, v.Path); err != nil {
			return err
		}
		if _, err = os.Lstat(filepath.Join(idx.knowledgeDir, v.Path)); !errors.Is(err, os.ErrNotExist) {
			return say.Errorf("目标文件已存在")
		}
		if err = indexDocTx(ctx, tx, v); err != nil {
			return err
		}
		moves = append(moves, [2]string{src, v.Path})
		back = append(back, change{v.ID, revision(v)})
	}
	undo, err := idx.move(moves)
	if err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return errors.Join(err, undo())
	}
	return idx.recordAll(ctx, "restore", back...)
}

// versions are what a document said before, however often it was replaced. Path is
// where the file is: on the shelf, or in the trash with the document.
func (idx *Index) versions(ctx context.Context, id string) ([]Document, error) {
	var trash []Document
	files, err := os.ReadDir(filepath.Join(idx.knowledgeDir, ".trash"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	for _, f := range files {
		name, ok := strings.CutSuffix(f.Name(), ".md")
		if !ok || !f.Type().IsRegular() {
			continue
		}
		path := filepath.Join(".trash", f.Name())
		raw, err := os.ReadFile(filepath.Join(idx.knowledgeDir, path))
		if err != nil {
			return nil, err
		}
		if d := ParseMarkdown(string(raw), name, "shared"); d.ID == name && d.Status == "superseded" {
			d.Path = path
			trash = append(trash, d)
		}
	}
	var out []Document
	seen := map[string]bool{id: true}
	for left := []string{id}; len(left) > 0; left = left[1:] {
		found, err := idx.replacedBy(ctx, left[0])
		if err != nil {
			return nil, err
		}
		for _, d := range trash {
			if d.SupersededBy == left[0] {
				found = append(found, d)
			}
		}
		for _, d := range found {
			if !seen[d.ID] {
				seen[d.ID] = true
				out, left = append(out, d), append(left, d.ID)
			}
		}
	}
	return out, nil
}

func (idx *Index) replacedBy(ctx context.Context, id string) (out []Document, err error) {
	rows, err := idx.reader.QueryContext(ctx, "SELECT id,path FROM sag2_docs WHERE superseded_by=? AND status='superseded'", id)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var d Document
		if err = rows.Scan(&d.ID, &d.Path); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// move renames files below the knowledge directory, all of them or none.
func (idx *Index) move(files [][2]string) (undo func() error, err error) {
	done := 0
	undo = func() (err error) {
		for ; done > 0; done-- {
			f := files[done-1]
			err = errors.Join(err, os.Rename(filepath.Join(idx.knowledgeDir, f[1]), filepath.Join(idx.knowledgeDir, f[0])))
		}
		return err
	}
	for _, f := range files {
		to := filepath.Join(idx.knowledgeDir, f[1])
		if err = os.MkdirAll(filepath.Dir(to), 0o700); err == nil {
			err = os.Rename(filepath.Join(idx.knowledgeDir, f[0]), to)
		}
		if err != nil {
			return nil, errors.Join(err, undo())
		}
		done++
	}
	return undo, nil
}

func (idx *Index) ForgetOwned(ctx context.Context, agent, id, version string) error {
	idx.mutate.Lock()
	defer idx.mutate.Unlock()
	d, err := idx.ReadDoc(ctx, id, domain.VisibilityPrivate)
	if err != nil || !owned(d, agent) || revision(d) != version {
		return errors.New("record changed or unavailable")
	}
	_, err = idx.forget(ctx, id)
	return err
}

// CheckRebuild builds a separate, disposable index over the same read-only
// Markdown source. Never replace live caches or reset a running conversation.
func (idx *Index) CheckRebuild(ctx context.Context, agent string) error {
	idx.mutate.Lock()
	defer idx.mutate.Unlock()
	if err := idx.ready(); err != nil {
		return err
	}
	dir, err := os.MkdirTemp("", "alex-kb-check-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	probe, err := Open(ctx, filepath.Join(dir, "check.db"), filepath.Join(dir, "knowledge"))
	if err != nil {
		return err
	}
	defer func() { _ = probe.Close() }()
	probe.knowledgeDir = idx.knowledgeDir
	if _, err = probe.Rebuild(ctx); err != nil {
		return err
	}
	digest := func(index *Index) (string, error) {
		rows, err := index.reader.QueryContext(ctx, `SELECT id,agent_id,title,kind,visibility_rank,trust_origin,status,superseded_by,source_ref,body_hash FROM sag2_docs WHERE agent_id IN (?,'shared') ORDER BY id`, agent)
		if err != nil {
			return "", err
		}
		defer func() { _ = rows.Close() }()
		var all []string
		for rows.Next() {
			var id, aid, title, kind, vis, origin, status, by, ref, body string
			if err = rows.Scan(&id, &aid, &title, &kind, &vis, &origin, &status, &by, &ref, &body); err != nil {
				return "", err
			}
			all = append(all, domain.ComputeHash(id, aid, title, kind, vis, origin, status, by, ref, body))
		}
		return domain.ComputeHash(all...), rows.Err()
	}
	first, err := digest(idx)
	if err != nil {
		return err
	}
	second, err := digest(probe)
	if err != nil {
		return err
	}
	if first != second {
		return say.Errorf("知识原文与索引不一致")
	}
	return nil
}

// ProfileSource validates the live source even between daily patrols. An
// expired, conflicting, corrected or withdrawn version cannot supply a profile.
func (idx *Index) ProfileSource(ctx context.Context, agent, id, version string) (Entry, error) {
	idx.mutate.Lock()
	defer idx.mutate.Unlock()
	invalid := say.Errorf("画像来源已变化")
	d, err := idx.ReadDoc(ctx, id, domain.VisibilityPrivate)
	if err != nil || !owned(d, agent) || d.Status != "active" || d.Kind != "memory" || revision(d) != version {
		return Entry{}, invalid
	}
	var conflict bool
	err = idx.reader.QueryRowContext(ctx, `SELECT EXISTS(
 SELECT 1 FROM sag2_docs d JOIN sag2_docs o ON o.agent_id=d.agent_id AND o.kind=d.kind
 WHERE d.id=? AND o.status='active' AND lower(trim(o.title))=lower(trim(d.title))
 AND o.body_hash<>d.body_hash AND NOT EXISTS
 (SELECT 1 FROM sag2_expiry x WHERE x.doc_id=o.id AND x.until_unix<=unixepoch()))`, id).Scan(&conflict)
	if err != nil || conflict {
		return Entry{}, invalid
	}
	return entry(d, agent), nil
}
