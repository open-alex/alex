package sag2

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"
)

const sag2Schema = `
CREATE TABLE IF NOT EXISTS sag2_expiry(doc_id TEXT PRIMARY KEY,until_unix INTEGER NOT NULL);
CREATE TABLE IF NOT EXISTS sag2_generation(id INTEGER PRIMARY KEY,revision TEXT NOT NULL);

CREATE TABLE IF NOT EXISTS sag2_docs (
	id TEXT PRIMARY KEY,
	agent_id TEXT NOT NULL,
	path TEXT NOT NULL,
	title TEXT NOT NULL,
	kind TEXT NOT NULL DEFAULT 'doc',
	visibility_rank INTEGER NOT NULL DEFAULT 2,
	trust_origin TEXT NOT NULL DEFAULT 'owner',
	status TEXT NOT NULL DEFAULT 'active',
	superseded_by TEXT NOT NULL DEFAULT '',
	source_ref TEXT NOT NULL DEFAULT '',
	updated_at TEXT NOT NULL,
	body_hash TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS sag2_chunks (
	id TEXT PRIMARY KEY,
	doc_id TEXT NOT NULL,
	agent_id TEXT NOT NULL,
	heading TEXT NOT NULL DEFAULT '',
	content TEXT NOT NULL,
	tokens TEXT NOT NULL,
	visibility_rank INTEGER NOT NULL DEFAULT 2,
	status TEXT NOT NULL DEFAULT 'active'
);

CREATE VIRTUAL TABLE IF NOT EXISTS sag2_chunks_fts USING fts5(
	chunk_id UNINDEXED,
	doc_id UNINDEXED,
	agent_id UNINDEXED,
	tokens
);

CREATE TABLE IF NOT EXISTS sag2_links (
	agent_id TEXT NOT NULL,
	src_doc_id TEXT NOT NULL,
	rel TEXT NOT NULL,
	dst_doc_id TEXT NOT NULL,
	visibility_rank INTEGER NOT NULL DEFAULT 2,
	PRIMARY KEY(src_doc_id, rel, dst_doc_id)
);

CREATE TRIGGER IF NOT EXISTS sag2_retire AFTER UPDATE OF status ON sag2_docs WHEN NEW.status<>OLD.status BEGIN
 INSERT OR REPLACE INTO sag2_generation VALUES (1,hex(randomblob(16)));
END;
CREATE TRIGGER IF NOT EXISTS sag2_remove AFTER DELETE ON sag2_docs BEGIN
 INSERT OR REPLACE INTO sag2_generation VALUES (1,hex(randomblob(16)));
END;
-- When something was last taken out. A database from before this was kept cannot
-- tell, so what it knows until now counts as forgotten.
INSERT OR IGNORE INTO sag2_generation VALUES (2,strftime('%Y-%m-%dT%H:%M:%fZ','now'));
CREATE TRIGGER IF NOT EXISTS sag2_forgotten AFTER DELETE ON sag2_docs BEGIN
 INSERT OR REPLACE INTO sag2_generation VALUES (2,strftime('%Y-%m-%dT%H:%M:%fZ','now'));
END;
CREATE INDEX IF NOT EXISTS idx_sag2_docs_agent_vis ON sag2_docs(agent_id, status, visibility_rank);
CREATE INDEX IF NOT EXISTS idx_sag2_links_src ON sag2_links(src_doc_id, visibility_rank);
`

// RewriteFunc optionally expands a query into 2-4 synonym/entity terms (Levels 0/2).
type RewriteFunc func(ctx context.Context, query string) ([]string, error)

// EvidenceScorer optionally scores candidate snippets in parallel (Levels 0/1).
type EvidenceScorer func(ctx context.Context, query string, hit SearchHit) (float64, error)

// EvidenceJudge optionally tells which hits answer the query, by their place in the
// list, and how likely each does. It is given nothing the search may not show, and no
// archives. Without an answer the scores of EvidenceScorer stand.
type EvidenceJudge func(ctx context.Context, query string, hits []SearchHit) (map[int]float64, error)

// SearchRequest configures a SAG2 retrieval query.
type SearchRequest struct {
	AgentID           string
	Query             string
	MaxVisibilityRank int
	Also              []string // documents that count whatever their rank
	IncludeArchive    bool
	ArchiveAllowed    func(source string) bool // optional source validation, in addition to visibility and agent checks
	Limit             int
	MaxHops           int // clamped <= 2
}

// SearchHit is a single ranked chunk returned by SAG2 retrieval.
type SearchHit struct {
	Kind           string  `json:"kind,omitempty"`
	DocID          string  `json:"doc_id"`
	Title          string  `json:"title"`
	Path           string  `json:"path"`
	Heading        string  `json:"heading,omitempty"`
	Snippet        string  `json:"snippet"`
	VisibilityRank int     `json:"visibility_rank"`
	TrustOrigin    string  `json:"trust_origin"`
	SourceRef      string  `json:"source_ref,omitempty"`
	Hop            int     `json:"hop"`
	Score          float64 `json:"score"`
}

// SearchResult wraps ranked hits with deterministic degradation telemetry.
type SearchResult struct {
	Hits            []SearchHit `json:"hits"`
	RelatedPaths    []string    `json:"related_paths,omitempty"`
	DegradeLevel    int         `json:"degrade_level"` // 0..3 (3 = 0ms pure local BM25 + links)
	MaxVisibility   int         `json:"max_visibility_rank"`
	RewrittenTerms  []string    `json:"rewritten_terms,omitempty"`
	DegradeFallback string      `json:"degrade_fallback,omitempty"`
}

// LinkEdge describes a directed edge from sag2_links.
type LinkEdge struct {
	SrcDocID       string `json:"src_doc_id"`
	Rel            string `json:"rel"`
	DstDocID       string `json:"dst_doc_id"`
	VisibilityRank int    `json:"visibility_rank"`
	Hop            int    `json:"hop"`
}

// PurgeReport provides honest feedback after purging a forgotten doc.
type PurgeReport struct {
	DocID           string   `json:"doc_id"`
	RemovedFiles    []string `json:"removed_files"`
	SecretsDetected int      `json:"secrets_detected"`
	Caveat          string   `json:"caveat"`
}

// Index manages the derived, 100%-rebuildable cache/sag2.db SQLite WAL index.
type Index struct {
	mutate       sync.Mutex
	dbPath       string
	knowledgeDir string
	writer       *sql.DB
	reader       *sql.DB
	rewriter     RewriteFunc
	scorer       EvidenceScorer
	judge        EvidenceJudge
}

// Open opens (or creates) cache/sag2.db with WAL + synchronous=NORMAL.
func Open(ctx context.Context, dbPath, knowledgeDir string) (*Index, error) {
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o700); err != nil {
		return nil, fmt.Errorf("mkdir sag2 dir: %w", err)
	}
	dsn := fmt.Sprintf("file:%s?_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)&_pragma=busy_timeout(5000)", dbPath)
	writer, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open sag2 writer: %w", err)
	}
	writer.SetMaxOpenConns(1)
	writer.SetMaxIdleConns(1)

	readerDSN := fmt.Sprintf("file:%s?mode=ro&_pragma=busy_timeout(5000)", dbPath)
	reader, err := sql.Open("sqlite", readerDSN)
	if err != nil {
		_ = writer.Close()
		return nil, fmt.Errorf("open sag2 reader: %w", err)
	}
	reader.SetMaxOpenConns(4)

	if _, err := writer.ExecContext(ctx, sag2Schema); err != nil {
		_ = reader.Close()
		_ = writer.Close()
		return nil, fmt.Errorf("init sag2 schema: %w", err)
	}
	idx := &Index{
		dbPath:       dbPath,
		knowledgeDir: filepath.Clean(knowledgeDir),
		writer:       writer,
		reader:       reader,
	}
	err = idx.recoverReplacement(ctx)
	if err == nil {
		err = idx.askAgain(ctx)
	}
	if err != nil {
		_ = idx.Close()
		return nil, err
	}
	return idx, nil
}

// askAgain has the index agree that what a model let others read in an earlier
// version waits for the owner now, see ParseMarkdown.
func (idx *Index) askAgain(ctx context.Context) error {
	rows, err := idx.reader.QueryContext(ctx, "SELECT id FROM sag2_docs WHERE visibility_rank=?", domain.VisibilityExternalSafe)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	var ids []string
	for rows.Next() {
		var id string
		if err = rows.Scan(&id); err != nil {
			return err
		}
		ids = append(ids, id)
	}
	if err = rows.Err(); err != nil {
		return err
	}
	for _, id := range ids {
		doc, err := idx.ReadDoc(ctx, id, domain.VisibilityPrivate)
		if err != nil || doc.VisibilityRank == domain.VisibilityExternalSafe {
			continue // without its file nobody can read it
		}
		if _, err = idx.writer.ExecContext(ctx, `UPDATE sag2_docs SET visibility_rank=?1 WHERE id=?2; UPDATE sag2_chunks SET visibility_rank=?1 WHERE doc_id=?2; UPDATE sag2_links SET visibility_rank=?1 WHERE src_doc_id=?2`, doc.VisibilityRank, id); err != nil {
			return err
		}
		if err = idx.record(ctx, id, "ask", revision(doc)); err != nil {
			return err
		}
	}
	return nil
}

// Generation changes when historical model context can no longer be reused.
func (idx *Index) Generation(ctx context.Context) (string, error) {
	idx.mutate.Lock()
	defer idx.mutate.Unlock()
	if err := idx.ready(); err != nil {
		return "", err
	}
	var token string
	err := idx.reader.QueryRowContext(ctx, "SELECT COALESCE((SELECT revision FROM sag2_generation WHERE id=1),'')").Scan(&token)
	if err != nil {
		return "", err
	}
	var elapsed int64
	if err = idx.reader.QueryRowContext(ctx, "SELECT COALESCE(max(until_unix),0) FROM sag2_expiry WHERE until_unix<=unixepoch()").Scan(&elapsed); err != nil {
		return "", err
	}
	if elapsed > 0 {
		token = domain.ComputeHash(token, fmt.Sprint(elapsed))
	}
	return token, nil
}

// ForgottenAt is when a document was last removed, not replaced or corrected.
func (idx *Index) ForgottenAt(ctx context.Context) (time.Time, error) {
	var at string
	if err := idx.reader.QueryRowContext(ctx, "SELECT revision FROM sag2_generation WHERE id=2").Scan(&at); err != nil {
		return time.Time{}, err
	}
	return time.Parse(time.RFC3339Nano, at)
}

// NoteForgotten counts what was removed elsewhere as forgotten here too.
func (idx *Index) NoteForgotten(ctx context.Context) error {
	_, err := idx.writer.ExecContext(ctx, "INSERT OR REPLACE INTO sag2_generation VALUES (1,hex(randomblob(16))),(2,strftime('%Y-%m-%dT%H:%M:%fZ','now'))")
	return err
}

func (idx *Index) Close() error {
	var firstErr error
	if idx.reader != nil {
		if err := idx.reader.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	if idx.writer != nil {
		if err := idx.writer.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

func (idx *Index) SetRewriter(fn RewriteFunc)  { idx.rewriter = fn }
func (idx *Index) SetScorer(fn EvidenceScorer) { idx.scorer = fn }
func (idx *Index) SetJudge(fn EvidenceJudge)   { idx.judge = fn }
func (idx *Index) KnowledgeDir() string        { return idx.knowledgeDir }
func (idx *Index) DBPath() string              { return idx.dbPath }

func clampMaxVisibility(maxRank int) int {
	if maxRank < domain.VisibilityExternalSafe || maxRank > domain.VisibilityPrivate {
		return domain.VisibilityExternalSafe
	}
	return maxRank
}

// Rebuild atomically clears derived tables and re-indexes every Markdown file
// under idx.knowledgeDir, excluding .git/ and .trash/.
func (idx *Index) Rebuild(ctx context.Context) (int, error) {
	idx.mutate.Lock()
	defer idx.mutate.Unlock()
	n, _, err := idx.rebuild(ctx, true)
	return n, err
}

// CatchUp rebuilds an index that does not say what the files do, because it was lost
// or somebody edited them. One that agrees stays as it is, for conversations start
// over with a new one, see Generation.
func (idx *Index) CatchUp(ctx context.Context) (changed bool, err error) {
	idx.mutate.Lock()
	defer idx.mutate.Unlock()
	if err = idx.ready(); err != nil {
		return false, err
	}
	_, changed, err = idx.rebuild(ctx, false)
	return changed, err
}

func (idx *Index) rebuild(ctx context.Context, always bool) (n int, changed bool, err error) {
	if err := os.MkdirAll(idx.knowledgeDir, 0o700); err != nil {
		return 0, false, err
	}
	docs := map[string]Document{} // of two files with one ID the later one counts
	err = filepath.WalkDir(idx.knowledgeDir, func(path string, d fs.DirEntry, wErr error) error {
		if wErr != nil {
			return wErr
		}
		if d.IsDir() {
			base := d.Name()
			if base == ".git" || base == ".trash" {
				return filepath.SkipDir
			}
			return nil
		}
		if d.Type()&os.ModeSymlink != 0 || !strings.HasSuffix(strings.ToLower(d.Name()), ".md") {
			return nil
		}
		raw, rErr := os.ReadFile(path)
		if rErr != nil {
			return rErr
		}
		rel, _ := filepath.Rel(idx.knowledgeDir, path)
		fallbackID := strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
		fallbackAgent := inferAgentFromRel(rel)
		info, rErr := d.Info()
		if rErr != nil {
			return rErr
		}
		doc := parseMarkdown(string(raw), fallbackID, fallbackAgent, stamp(info))
		doc.Path = filepath.ToSlash(rel)
		docs[doc.ID] = doc
		return nil
	})
	if err != nil {
		return 0, false, err
	}

	tx, err := idx.writer.BeginTx(ctx, nil)
	if err != nil {
		return 0, false, err
	}
	defer func() { _ = tx.Rollback() }()
	before, err := indexed(ctx, tx)
	if err != nil {
		return 0, false, err
	}
	var gone bool
	var forgotten string
	if err = tx.QueryRowContext(ctx, "SELECT revision FROM sag2_generation WHERE id=2").Scan(&forgotten); err != nil {
		return 0, false, err
	}
	if gone, err = saysLess(ctx, tx, docs); err != nil {
		return 0, false, err
	}
	for _, stmt := range []string{
		`DELETE FROM sag2_chunks_fts`,
		`DELETE FROM sag2_chunks`,
		`DELETE FROM sag2_links`,
		`DELETE FROM sag2_docs`,
		`DELETE FROM sag2_expiry`,
	} {
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			return 0, false, err
		}
	}
	for _, doc := range docs {
		if err := addDocTx(ctx, tx, doc); err != nil {
			return 0, false, err
		}
	}
	after, err := indexed(ctx, tx)
	if err != nil {
		return 0, false, err
	}
	if changed = before != after; !changed && !always {
		return len(docs), false, nil
	}
	if !gone && !always { // clearing the tables counted as forgetting
		if _, err = tx.ExecContext(ctx, "UPDATE sag2_generation SET revision=? WHERE id=2", forgotten); err != nil {
			return 0, false, err
		}
	}
	if _, err = tx.ExecContext(ctx, "INSERT OR REPLACE INTO sag2_generation VALUES (1,hex(randomblob(16)))"); err != nil {
		return 0, false, err
	}
	if err := tx.Commit(); err != nil {
		return 0, false, err
	}
	return len(docs), changed, nil
}

// saysLess reports whether something that the index has is no longer in the files.
// Whoever still knows it must not pass it on, see ForgottenAt.
func saysLess(ctx context.Context, tx *sql.Tx, docs map[string]Document) (gone bool, err error) {
	rows, err := tx.QueryContext(ctx, "SELECT id,title,body_hash FROM sag2_docs")
	if err != nil {
		return false, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var id, title, body string
		if err = rows.Scan(&id, &title, &body); err != nil {
			return false, err
		}
		doc, there := docs[id]
		gone = gone || !there || doc.Title != title || hashOf(doc.Body) != body
	}
	return gone, rows.Err()
}

// indexed is a digest of all that the index says. Links to what is not there say nothing.
func indexed(ctx context.Context, tx *sql.Tx) (string, error) {
	sum := sha256.New()
	for _, query := range []string{
		`SELECT json_array(id,agent_id,path,title,kind,visibility_rank,trust_origin,status,superseded_by,source_ref,updated_at,body_hash) FROM sag2_docs ORDER BY id`,
		`SELECT json_array(id,doc_id,agent_id,heading,content,tokens,visibility_rank,status) FROM sag2_chunks ORDER BY id`,
		`SELECT chunk_id FROM sag2_chunks_fts ORDER BY chunk_id`,
		`SELECT json_array(l.agent_id,src_doc_id,rel,dst_doc_id,l.visibility_rank) FROM sag2_links l JOIN sag2_docs d ON d.id=dst_doc_id ORDER BY src_doc_id,rel,dst_doc_id`,
		`SELECT json_array(doc_id,until_unix) FROM sag2_expiry ORDER BY doc_id`,
	} {
		if err := func() error {
			rows, err := tx.QueryContext(ctx, query)
			if err != nil {
				return err
			}
			defer func() { _ = rows.Close() }()
			for rows.Next() {
				var row string
				if err = rows.Scan(&row); err != nil {
					return err
				}
				sum.Write([]byte(row + "\n"))
			}
			return rows.Err()
		}(); err != nil {
			return "", err
		}
	}
	return hex.EncodeToString(sum.Sum(nil)), nil
}

// stamp is when a file was written, for one that does not say so itself.
func stamp(info fs.FileInfo) string { return info.ModTime().UTC().Format(time.RFC3339Nano) }

func inferAgentFromRel(rel string) string {
	parts := strings.Split(filepath.ToSlash(rel), "/")
	if len(parts) >= 2 && parts[0] == "agents" {
		return parts[1]
	}
	if len(parts) >= 1 && parts[0] == "shared" {
		return "shared"
	}
	return "shared"
}

func hashOf(body string) string {
	sum := sha256.Sum256([]byte(body))
	return hex.EncodeToString(sum[:])
}

func indexDocTx(ctx context.Context, tx *sql.Tx, doc Document) error {
	for _, stmt := range []string{
		`DELETE FROM sag2_expiry WHERE doc_id=?`,
		`DELETE FROM sag2_chunks_fts WHERE doc_id=?`,
		`DELETE FROM sag2_chunks WHERE doc_id=?`,
		`DELETE FROM sag2_links WHERE src_doc_id=?`,
	} {
		if _, err := tx.ExecContext(ctx, stmt, doc.ID); err != nil {
			return err
		}
	}
	return addDocTx(ctx, tx, doc)
}

// addDocTx is for a document of which the index has no chunks, links or expiry.
// Looking for them reads every chunk there is.
func addDocTx(ctx context.Context, tx *sql.Tx, doc Document) error {
	doc.VisibilityRank = domain.NormalizeVisibilityRank(doc.VisibilityRank)
	if doc.Status == "" {
		doc.Status = "active"
	}
	if doc.AgentID == "" {
		doc.AgentID = "shared"
	}
	bodyHash := hashOf(doc.Body)

	_, err := tx.ExecContext(ctx,
		`INSERT OR REPLACE INTO sag2_docs(id, agent_id, path, title, kind, visibility_rank, trust_origin, status, superseded_by, source_ref, updated_at, body_hash)
		 VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		doc.ID, doc.AgentID, doc.Path, doc.Title, doc.Kind, doc.VisibilityRank,
		doc.TrustOrigin, doc.Status, doc.SupersededBy, doc.SourceRef, doc.UpdatedAt, bodyHash,
	)
	if err != nil {
		return err
	}
	if doc.ValidUntil != "" {
		var ends int64 // somebody typed a date that nobody can read, so it does not hold, see ReadDoc
		if until, e := time.Parse(time.RFC3339, doc.ValidUntil); e == nil {
			ends = until.Unix()
		}
		if _, e := tx.ExecContext(ctx, "INSERT INTO sag2_expiry VALUES(?,?)", doc.ID, ends); e != nil {
			return e
		}
	}
	chunks := ChunkMarkdown(doc.Body, DefaultChunkMinRunes, DefaultChunkMaxRunes)
	if len(chunks) == 0 && strings.TrimSpace(doc.Title) != "" {
		chunks = []Chunk{{Heading: doc.Title, Content: doc.Title}}
	}
	metaPrefix := strings.Join(append([]string{doc.Title}, doc.Aliases...), " ") + " " + strings.Join(doc.Tags, " ")
	for i, ch := range chunks {
		chunkID := fmt.Sprintf("%s#c%d", doc.ID, i)
		toks := strings.Join(Tokenize(metaPrefix+" "+ch.Heading+" "+ch.Content), " ")
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO sag2_chunks(id, doc_id, agent_id, heading, content, tokens, visibility_rank, status)
			 VALUES(?, ?, ?, ?, ?, ?, ?, ?)`,
			chunkID, doc.ID, doc.AgentID, ch.Heading, ch.Content, toks, doc.VisibilityRank, doc.Status,
		); err != nil {
			return err
		}
		if doc.Status == "active" {
			if _, err := tx.ExecContext(ctx,
				`INSERT INTO sag2_chunks_fts(chunk_id, doc_id, agent_id, tokens) VALUES(?, ?, ?, ?)`,
				chunkID, doc.ID, doc.AgentID, toks,
			); err != nil {
				return err
			}
		}
	}
	for _, lk := range doc.Links {
		rel := lk.Rel
		if rel == "" {
			rel = "references"
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT OR REPLACE INTO sag2_links(agent_id, src_doc_id, rel, dst_doc_id, visibility_rank)
			 VALUES(?, ?, ?, ?, ?)`,
			doc.AgentID, doc.ID, rel, lk.Target, doc.VisibilityRank,
		); err != nil {
			return err
		}
	}
	return nil
}

func docPath(doc Document) string {
	subDir := "docs"
	switch doc.Kind {
	case "memory":
		subDir = "memories"
	case "archive":
		subDir = "archive"
	}
	var relPath string
	if doc.AgentID == "shared" {
		relPath = filepath.Join("shared", doc.ID+".md")
	} else {
		relPath = filepath.Join("agents", safeFilePart(doc.AgentID), subDir, doc.ID+".md")
	}
	return filepath.ToSlash(relPath)
}

// WriteDoc writes a Markdown document atomically under knowledgeDir, runs a 0ms
// BM25 dedupe check (auto-superseding a near-duplicate doc when no explicit ID
// is supplied), and updates cache/sag2.db incrementally. It returns the ID of the
// version that was replaced: of the duplicate, or the one that the old text got
// when the document was written over.
func (idx *Index) WriteDoc(ctx context.Context, doc Document, dedupeThreshold float64) (Document, string, error) {
	idx.mutate.Lock()
	defer idx.mutate.Unlock()
	return idx.writeDoc(ctx, withoutSecrets(doc), dedupeThreshold, "")
}

// withoutSecrets covers credentials before anything reaches the disk, where Git,
// backups and later conversations would pick them up.
func withoutSecrets(doc Document) Document {
	doc.Title, doc.Body, doc.SourceRef = protocol.Scrub(doc.Title), protocol.Scrub(doc.Body), protocol.Scrub(doc.SourceRef)
	return doc
}

func (idx *Index) writeDoc(ctx context.Context, doc Document, dedupeThreshold float64, replace string) (Document, string, error) {
	if err := idx.ready(); err != nil {
		return doc, "", err
	}
	if dedupeThreshold <= 0 {
		dedupeThreshold = 0.72
	}
	doc.VisibilityRank = domain.NormalizeVisibilityRank(doc.VisibilityRank)
	if doc.AgentID == "" {
		doc.AgentID = "shared"
	}
	if doc.Kind == "" {
		doc.Kind = "doc"
	}
	if doc.Status == "" {
		doc.Status = "active"
	}
	if doc.TrustOrigin == "" {
		doc.TrustOrigin = domain.TrustDomainOwner
	}
	if doc.ValidUntil != "" {
		if _, err := time.Parse(time.RFC3339, doc.ValidUntil); err != nil {
			return doc, "", say.Errorf("知识有效期格式错误")
		}
	}
	for _, lk := range doc.Links {
		// They stand in the front matter of the file, one to a line.
		if strings.ContainsAny(lk.Target+lk.Rel, "\n\r") {
			return doc, "", errors.New("invalid link")
		}
	}
	doc.UpdatedAt = time.Now().UTC().Format(time.RFC3339Nano)
	// ParseMarkdown normalizes Windows line endings on a read or rebuild.
	doc.Body = strings.ReplaceAll(strings.TrimSpace(doc.Body), "\r\n", "\n")
	extractDeterministicLinks(&doc)

	supersededID := replace
	if doc.ID == "" {
		if dupID, overlap := idx.findDuplicate(ctx, doc.AgentID, doc.Title, doc.Body, dedupeThreshold); replace == "" && dupID != "" && overlap >= dedupeThreshold {
			supersededID = dupID
		}
		doc.ID = newDocID(doc.Kind)
	}
	if doc.Kind != "doc" && doc.Kind != "memory" && doc.Kind != "archive" {
		return doc, "", errors.New("invalid knowledge kind")
	}
	if doc.ID != safeFilePart(doc.ID) || strings.HasPrefix(doc.ID, ".") || strings.ContainsAny(doc.ID, "\n\r") {
		return doc, "", fmt.Errorf("invalid document ID")
	}
	doc.Path = docPath(doc)
	if err := safeParents(idx.knowledgeDir, doc.Path); err != nil {
		return doc, "", err
	}
	var previous Document
	var source string // the file that has it
	if supersededID != "" {
		prior, err := idx.ReadDoc(ctx, supersededID, domain.VisibilityPrivate)
		if err != nil {
			return doc, "", err
		}
		if sameSubject(prior, doc) {
			previous, source = prior, prior.Path
		} else if replace != "" {
			return doc, "", errors.New("record has changed")
		} else {
			supersededID = ""
		}
	}
	if existing, e := idx.ReadDoc(ctx, doc.ID, domain.VisibilityPrivate); e == nil {
		if existing.AgentID != doc.AgentID || existing.Path != doc.Path || existing.Status != "active" || existing.TrustOrigin != doc.TrustOrigin {
			return doc, "", errors.New("document unavailable")
		}
		// The ID stays with what counts now, so links to it hold. What it said until
		// now moves on to an ID of its own.
		if existing.Digest() != doc.Digest() {
			previous, source = existing, existing.Path
			previous.ID = newDocID(doc.Kind)
			previous.Path = docPath(previous)
			supersededID = previous.ID
		}
	} else if !errors.Is(e, sql.ErrNoRows) {
		return doc, "", e
	}
	if _, err := os.Lstat(filepath.Join(idx.knowledgeDir, ".trash", doc.ID+".md")); !errors.Is(err, os.ErrNotExist) {
		return doc, "", errors.New("document unavailable")
	}
	if ParseMarkdown(RenderMarkdown(doc), "", "").about() != doc.about() {
		return doc, "", errors.New("the text would change what is kept about it, such as who may read it")
	}
	fullPath := filepath.Join(idx.knowledgeDir, doc.Path)
	if supersededID != "" {
		previous.Status, previous.SupersededBy = "superseded", doc.ID
		if err := idx.persistReplacement(source, previous, doc); err != nil {
			return doc, "", err
		}
	} else if err := atomicWriteFile(fullPath, []byte(RenderMarkdown(doc)), 0o600); err != nil {
		return doc, "", err
	}

	tx, err := idx.writer.BeginTx(ctx, nil)
	if err != nil {
		return doc, "", err
	}
	defer func() { _ = tx.Rollback() }()
	if source == doc.Path && supersededID != "" {
		if err := indexDocTx(ctx, tx, previous); err != nil {
			return doc, "", err
		}
	} else if supersededID != "" {
		if _, err := tx.ExecContext(ctx,
			`UPDATE sag2_docs SET status='superseded', superseded_by=? WHERE id=?`,
			doc.ID, supersededID,
		); err != nil {
			return doc, "", err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM sag2_chunks_fts WHERE doc_id=?`, supersededID); err != nil {
			return doc, "", err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE sag2_chunks SET status='superseded' WHERE doc_id=?`, supersededID); err != nil {
			return doc, "", err
		}
	}
	if _, err = tx.ExecContext(ctx, "INSERT OR REPLACE INTO sag2_generation SELECT 1,hex(randomblob(16)) WHERE EXISTS (SELECT 1 FROM sag2_docs WHERE id=?)", doc.ID); err != nil {
		return doc, "", err
	}
	if err := indexDocTx(ctx, tx, doc); err != nil {
		return doc, "", err
	}
	if err := tx.Commit(); err != nil {
		return doc, "", err
	}
	if supersededID != "" {
		if err := idx.record(ctx, previous.ID, "supersede", revision(previous)); err != nil {
			return doc, "", err
		}
		if err := os.Remove(filepath.Join(idx.knowledgeDir, pendingChange)); err != nil {
			return doc, "", err
		}
	}
	return doc, supersededID, idx.record(ctx, doc.ID, "write", revision(doc))
}

func newDocID(kind string) string {
	if kind == "memory" {
		return domain.NewID("mem")
	}
	return domain.NewID("doc")
}

func (idx *Index) findDuplicate(ctx context.Context, agentID, title, body string, threshold float64) (string, float64) {
	hits, err := idx.searchBM25(ctx, agentID, title+" "+body, domain.VisibilityPrivate, false, 5)
	if err != nil {
		return "", 0
	}
	target := title + "\n" + body
	bestID := ""
	bestScore := 0.0
	for _, h := range hits {
		ov := TokenOverlap(target, h.Title+"\n"+h.Snippet)
		if ov >= threshold && ov > bestScore {
			bestScore = ov
			bestID = h.DocID
		}
	}
	return bestID, bestScore
}

// Search executes the 4-level degradation SAG2 pipeline:
//   - Level 0: BM25 + Query Rewrite + EvidenceSelector + <=2-hop sag2_links
//   - Level 1: BM25 + EvidenceSelector + <=2-hop sag2_links
//   - Level 2: BM25 + Query Rewrite + <=2-hop sag2_links
//   - Level 3: 0ms pure local CJK/ident BM25 + <=2-hop sag2_links
func (idx *Index) Search(ctx context.Context, req SearchRequest) (SearchResult, error) {
	if err := idx.ready(); err != nil {
		return SearchResult{}, err
	}
	maxVis := clampMaxVisibility(req.MaxVisibilityRank)
	limit := req.Limit
	if limit <= 0 {
		limit = 8
	}
	maxHops := req.MaxHops
	if maxHops <= 0 {
		maxHops = 2
	}
	if maxHops > 2 {
		maxHops = 2
	}
	agentID := strings.TrimSpace(req.AgentID)
	if agentID == "" {
		agentID = "shared"
	}

	res := SearchResult{MaxVisibility: maxVis}
	rewriteOK := false
	scorerOK := false

	// Hop 1: pure local BM25.
	hits, err := idx.searchBM25(ctx, agentID, req.Query, maxVis, req.IncludeArchive, limit*2, req.Also...)
	if err != nil {
		return res, err
	}

	// Optional Query Rewrite (only when sparse and rewriter wired).
	if idx.rewriter != nil && len(hits) < 3 {
		if terms, rErr := idx.rewriter(ctx, req.Query); rErr == nil && len(terms) > 0 {
			rewriteOK = true
			if len(terms) > 4 {
				terms = terms[:4]
			}
			res.RewrittenTerms = terms
			extra, eErr := idx.searchBM25(ctx, agentID, strings.Join(terms, " "), maxVis, req.IncludeArchive, limit, req.Also...)
			if eErr == nil {
				hits = mergeHits(hits, extra)
			}
		} else if rErr != nil {
			res.DegradeFallback = "rewriter unavailable"
		}
	}

	// A deleted archive must also disappear while its index is stale. Check
	// its Markdown and the source receipt before scoring, expansion or LIMIT.
	if maxVis < domain.VisibilityPrivate || req.IncludeArchive {
		visible := hits[:0]
		for _, hit := range hits {
			if hit.Kind == "archive" {
				doc, err := idx.ReadDoc(ctx, hit.DocID, maxVis)
				if err != nil || doc.Status != "active" || doc.Kind != "archive" || doc.AgentID != agentID || doc.SourceRef != hit.SourceRef || doc.Title != hit.Title || (req.ArchiveAllowed != nil && !req.ArchiveAllowed(hit.SourceRef)) {
					continue
				}
			} else if maxVis < domain.VisibilityPrivate {
				most := maxVis
				if slices.Contains(req.Also, hit.DocID) {
					most = domain.VisibilityPrivate
				}
				if _, err := idx.ReadDoc(ctx, hit.DocID, most); err != nil {
					continue
				}
			}
			visible = append(visible, hit)
		}
		hits = visible
	}
	// Optional EvidenceSelector scoring.
	if idx.scorer != nil && len(hits) > 0 {
		tried, scoredAny := false, false
		answering, jErr := idx.judged(ctx, req.Query, hits)
		if jErr != nil && res.DegradeFallback == "" {
			res.DegradeFallback = "classifier unavailable"
		}
		for i := range hits {
			// Never forward private results to an optional scorer.
			if hits[i].Kind == "archive" {
				continue
			}
			tried = true
			if sc, sErr := idx.scorer(ctx, req.Query, hits[i]); sErr == nil {
				scoredAny = true
				// What answers the query comes before all that only shares its words.
				if likely, ok := answering[i]; ok {
					sc = 0.75 + 0.25*likely
				} else if len(answering) > 0 {
					sc *= 0.5
				}
				hits[i].Score = sc*0.8 + hits[i].Score*0.2
			}
		}
		scorerOK = scoredAny
		if tried && !scoredAny && res.DegradeFallback == "" {
			res.DegradeFallback = "scorer unavailable"
		}
	}

	switch {
	case scorerOK && rewriteOK:
		res.DegradeLevel = 0
	case scorerOK:
		res.DegradeLevel = 1
	case rewriteOK:
		res.DegradeLevel = 2
	default:
		res.DegradeLevel = 3
	}

	// Expand the strongest evidence, not the pre-rerank BM25 order.
	better := func(i, j int) bool {
		if (hits[i].Kind == "archive") != (hits[j].Kind == "archive") {
			return hits[j].Kind == "archive"
		}
		return hits[i].Score > hits[j].Score
	}
	sort.SliceStable(hits, better)
	// Hop 2: deterministic <=2-hop link expansion strictly constrained by maxVis.
	seenDocs := make(map[string]bool, len(hits))
	for _, h := range hits {
		seenDocs[h.DocID] = true
	}
	topSeeds := hits
	if len(topSeeds) > 3 {
		topSeeds = topSeeds[:3]
	}
	var related []string
	for _, seed := range topSeeds {
		edges, lErr := idx.LinksForAgent(ctx, agentID, seed.DocID, maxHops, maxVis)
		if lErr != nil {
			continue
		}
		for _, e := range edges {
			if seenDocs[e.DstDocID] {
				continue
			}
			doc, dErr := idx.ReadDoc(ctx, e.DstDocID, maxVis)
			if dErr != nil || doc.Status != "active" || (doc.AgentID != agentID && doc.AgentID != "shared") || (!req.IncludeArchive && doc.Kind == "archive") {
				continue
			}
			seenDocs[doc.ID] = true
			related = append(related, doc.Path)
			hits = append(hits, SearchHit{
				Kind:           doc.Kind,
				DocID:          doc.ID,
				Title:          doc.Title,
				Path:           doc.Path,
				Snippet:        truncateRunes(doc.Body, 240),
				VisibilityRank: doc.VisibilityRank,
				TrustOrigin:    doc.TrustOrigin,
				SourceRef:      doc.SourceRef,
				Hop:            e.Hop,
				Score:          seed.Score * (0.65 / float64(e.Hop)),
			})
		}
	}

	sort.SliceStable(hits, better)
	if len(hits) > limit {
		hits = hits[:limit]
	}
	res.Hits = hits
	res.RelatedPaths = related
	return res, nil
}

// judged puts the hits to the judge and has its answer by their place in hits.
func (idx *Index) judged(ctx context.Context, query string, hits []SearchHit) (map[int]float64, error) {
	if idx.judge == nil {
		return nil, nil
	}
	var shown []SearchHit
	var at []int
	for i, hit := range hits {
		if hit.Kind != "archive" { // never forwarded
			shown, at = append(shown, hit), append(at, i)
		}
	}
	if len(shown) == 0 {
		return nil, nil
	}
	said, err := idx.judge(ctx, query, shown)
	out := map[int]float64{}
	for i, likely := range said {
		if i >= 0 && i < len(at) {
			out[at[i]] = likely
		}
	}
	return out, err
}

// saidSince finds a memory n under the title of d that was written later and still
// holds. The latest word on a matter counts.
const saidSince = `SELECT 1 FROM sag2_docs n WHERE n.agent_id=d.agent_id AND n.kind='memory' AND n.status='active'
   AND n.trust_origin=d.trust_origin AND lower(trim(n.title))=lower(trim(d.title))
   AND (rtrim(n.updated_at,'Z'),n.id)>(rtrim(d.updated_at,'Z'),d.id)
   AND NOT EXISTS(SELECT 1 FROM sag2_expiry x WHERE x.doc_id=n.id AND x.until_unix<=unixepoch())`

func (idx *Index) searchBM25(ctx context.Context, agentID, query string, maxVis int, includeArchive bool, limit int, also ...string) ([]SearchHit, error) {
	ftsExpr := BuildFTSQuery(query)
	if ftsExpr == "" {
		return nil, nil
	}
	if limit <= 0 {
		limit = 8
	}
	more, err := json.Marshal(append([]string{}, also...))
	if err != nil {
		return nil, err
	}
	rows, err := idx.reader.QueryContext(ctx,
		`SELECT d.id, d.title, d.path, c.heading, c.content, d.visibility_rank, d.trust_origin, d.source_ref, d.kind, bm25(sag2_chunks_fts) AS rank
		 FROM sag2_chunks_fts
		 JOIN sag2_chunks c ON c.id = sag2_chunks_fts.chunk_id
		 JOIN sag2_docs d ON d.id = c.doc_id
		 WHERE sag2_chunks_fts MATCH ?
		   AND (d.agent_id = ? OR d.agent_id = 'shared')
		   AND d.status = 'active'
		   AND (d.visibility_rank <= ? OR d.id IN (SELECT value FROM json_each(?)))
     AND NOT EXISTS(SELECT 1 FROM sag2_expiry x WHERE x.doc_id=d.id AND x.until_unix<=unixepoch())
     AND (d.kind <> 'memory' OR NOT EXISTS(`+saidSince+` AND n.visibility_rank<=?))
     AND (d.kind<>'archive' OR (? AND d.agent_id=? AND d.visibility_rank=? AND d.trust_origin='owner'))
   ORDER BY d.kind='archive',rank ASC,d.id,c.id
		 LIMIT ?`,
		ftsExpr, agentID, maxVis, string(more), maxVis, includeArchive && maxVis == domain.VisibilityPrivate, agentID, domain.VisibilityPrivate, limit*2,
	)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []SearchHit
	for rows.Next() {
		var h SearchHit
		var kind string
		var bm25Rank float64
		if err := rows.Scan(&h.DocID, &h.Title, &h.Path, &h.Heading, &h.Snippet, &h.VisibilityRank, &h.TrustOrigin, &h.SourceRef, &kind, &bm25Rank); err != nil {
			return nil, err
		}
		h.Kind = kind
		if h.VisibilityRank > maxVis && !slices.Contains(also, h.DocID) {
			continue
		}
		h.Snippet = truncateRunes(h.Snippet, 360)
		// SQLite bm25() returns lower (more negative) for stronger matches; invert to positive score.
		h.Score = 1.0 / (1.0 + maxFloat(0, bm25Rank+10.0))
		if kind == "archive" {
			h.Score *= 0.7
		}
		h.Hop = 1
		out = append(out, h)
		if len(out) >= limit {
			break
		}
	}
	return out, rows.Err()
}

// ReadDoc reads a single document with double visibility_rank enforcement (Fail-Closed).
func (idx *Index) ReadDoc(ctx context.Context, docID string, maxVisibilityRank int) (Document, error) {
	if err := idx.ready(); err != nil {
		return Document{}, err
	}
	maxVis := clampMaxVisibility(maxVisibilityRank)
	var doc Document
	var bodyHash string
	err := idx.reader.QueryRowContext(ctx,
		`SELECT id, agent_id, path, title, kind, visibility_rank, trust_origin, status, superseded_by, source_ref, updated_at, body_hash
		 FROM sag2_docs
		 WHERE id = ? AND visibility_rank <= ?`,
		docID, maxVis,
	).Scan(&doc.ID, &doc.AgentID, &doc.Path, &doc.Title, &doc.Kind, &doc.VisibilityRank, &doc.TrustOrigin, &doc.Status, &doc.SupersededBy, &doc.SourceRef, &doc.UpdatedAt, &bodyHash)
	if err != nil {
		return doc, err
	}
	if doc.VisibilityRank > maxVis {
		return Document{}, fmt.Errorf("document %q exceeds visibility_rank ceiling", docID)
	}
	root, err := os.OpenRoot(idx.knowledgeDir)
	if err != nil {
		return Document{}, err
	}
	defer func() { _ = root.Close() }()
	raw, err := root.ReadFile(filepath.FromSlash(doc.Path))
	if err != nil {
		return Document{}, fmt.Errorf("knowledge source unavailable")
	}

	parsed := parseMarkdown(string(raw), doc.ID, doc.AgentID, doc.UpdatedAt)
	if parsed.ID != doc.ID || parsed.AgentID != doc.AgentID || parsed.VisibilityRank > maxVis {
		return Document{}, fmt.Errorf("document metadata changed, rebuild the knowledge index")
	}
	if doc.Kind == "archive" {
		sum := sha256.Sum256([]byte(parsed.Body))
		if parsed.Kind != doc.Kind || parsed.SourceRef != doc.SourceRef || hex.EncodeToString(sum[:]) != bodyHash {
			return Document{}, fmt.Errorf("archive changed, rebuild the knowledge index")
		}
	}
	parsed.Path = doc.Path
	parsed.Status = doc.Status
	if parsed.Status == "active" && parsed.ValidUntil != "" {
		until, e := time.Parse(time.RFC3339, parsed.ValidUntil)
		if e != nil || until.Unix() <= time.Now().Unix() {
			parsed.Status = "expired"
		}
	}
	parsed.SupersededBy = doc.SupersededBy
	return parsed, nil
}

// Links performs deterministic BFS expansion up to maxHops (clamped <= 2),
// enforcing visibility_rank <= maxVisibilityRank at every hop.
func (idx *Index) Links(ctx context.Context, docID string, maxHops, maxVisibilityRank int) ([]LinkEdge, error) {
	return idx.LinksForAgent(ctx, "", docID, maxHops, maxVisibilityRank)
}

// LinksForAgent checks both ends of every edge, including intermediate shared documents.
func (idx *Index) LinksForAgent(ctx context.Context, agentID, docID string, maxHops, maxVisibilityRank int) ([]LinkEdge, error) {
	maxVis := clampMaxVisibility(maxVisibilityRank)
	if maxHops <= 0 {
		maxHops = 1
	}
	if maxHops > 2 {
		maxHops = 2
	}
	if maxVis < domain.VisibilityPrivate {
		if _, err := idx.ReadDoc(ctx, docID, maxVis); err != nil {
			return nil, nil
		}
	}
	visited := map[string]bool{docID: true}
	frontier := []string{docID}
	var out []LinkEdge
	for hop := 1; hop <= maxHops && len(frontier) > 0; hop++ {
		var next []string
		for _, src := range frontier {
			rows, err := idx.reader.QueryContext(ctx,
				`SELECT l.src_doc_id, l.rel, l.dst_doc_id, d.visibility_rank
				 FROM sag2_links l
				 JOIN sag2_docs d ON d.id = l.dst_doc_id
				 JOIN sag2_docs origin ON origin.id=l.src_doc_id
				 WHERE l.src_doc_id = ?
				   AND l.visibility_rank <= ?
				   AND d.visibility_rank <= ?
				   AND d.kind<>'archive' AND origin.kind<>'archive' AND d.status = 'active' AND origin.status='active' AND origin.visibility_rank<=?
 AND NOT EXISTS(SELECT 1 FROM sag2_expiry x WHERE x.doc_id IN (d.id,origin.id) AND x.until_unix<=unixepoch())
				   AND (?='' OR (origin.agent_id IN (?,'shared') AND d.agent_id IN (?,'shared')))
				 ORDER BY l.dst_doc_id, l.rel`,
				src, maxVis, maxVis, maxVis, agentID, agentID, agentID,
			)
			if err != nil {
				return nil, err
			}
			var candidates []LinkEdge
			for rows.Next() {
				var e LinkEdge
				if err := rows.Scan(&e.SrcDocID, &e.Rel, &e.DstDocID, &e.VisibilityRank); err != nil {
					_ = rows.Close()
					return nil, err
				}
				e.Hop = hop
				if !visited[e.DstDocID] {
					visited[e.DstDocID] = true
					candidates = append(candidates, e)
				}
			}
			if err := rows.Err(); err != nil {
				_ = rows.Close()
				return nil, err
			}
			_ = rows.Close()
			for _, e := range candidates {
				if maxVis < domain.VisibilityPrivate {
					if _, err := idx.ReadDoc(ctx, e.DstDocID, maxVis); err != nil {
						continue
					}
				}
				out = append(out, e)
				next = append(next, e.DstDocID)
			}
		}
		frontier = next
	}
	return out, nil
}

// Forget moves a document and what it said before to <knowledgeDir>/.trash/ (24h
// recovery buffer) and removes both from the derived search index.
func (idx *Index) Forget(ctx context.Context, docID string) (string, error) {
	idx.mutate.Lock()
	defer idx.mutate.Unlock()
	return idx.forget(ctx, docID)
}

func (idx *Index) forget(ctx context.Context, docID string) (string, error) {
	doc, err := idx.ReadDoc(ctx, docID, domain.VisibilityPrivate)
	if err != nil {
		return "", err
	}
	trashDir := filepath.Join(idx.knowledgeDir, ".trash")
	if info, err := os.Lstat(trashDir); err == nil && !info.IsDir() {
		return "", errors.New("invalid trash directory")
	}
	if err := os.MkdirAll(trashDir, 0o700); err != nil {
		return "", err
	}
	trashPath := filepath.Join(trashDir, safeFilePart(docID)+".md")
	if (doc.Status != "active" && doc.Status != "expired") || safeFilePart(docID) != docID {
		return "", errors.New("document unavailable")
	}
	if _, e := os.Lstat(trashPath); !errors.Is(e, os.ErrNotExist) {
		return "", errors.New("trash entry already exists")
	}
	old, err := idx.versions(ctx, docID)
	if err != nil {
		return "", err
	}
	now := time.Now()
	moves := [][2]string{{doc.Path, filepath.Join(".trash", docID+".md")}}
	gone := []change{{id: docID}}
	for _, v := range old {
		to := filepath.Join(".trash", v.ID+".md")
		if v.Path == to {
			continue
		}
		gone = append(gone, change{id: v.ID})
		if _, e := os.Lstat(filepath.Join(idx.knowledgeDir, v.Path)); errors.Is(e, os.ErrNotExist) {
			continue
		}
		if _, e := os.Lstat(filepath.Join(idx.knowledgeDir, to)); !errors.Is(e, os.ErrNotExist) {
			return "", errors.New("trash entry already exists")
		}
		moves = append(moves, [2]string{v.Path, to})
	}
	for _, m := range moves { // the day to take it back starts now
		if err = os.Chtimes(filepath.Join(idx.knowledgeDir, m[0]), now, now); err != nil {
			return "", err
		}
	}
	undo, err := idx.move(moves)
	if err != nil {
		return "", err
	}
	committed := false
	defer func() {
		if !committed {
			_ = undo()
		}
	}()
	tx, err := idx.writer.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer func() { _ = tx.Rollback() }()
	for _, c := range gone {
		if err = removeIndexedDoc(ctx, tx, c.id); err != nil {
			return "", err
		}
	}
	if err := tx.Commit(); err != nil {
		return "", err
	}
	committed = true
	return trashPath, idx.recordAll(ctx, "forget", gone...)
}

var secretLeakPattern = regexp.MustCompile(`(?i)(sk-[A-Za-z0-9]{16,}|ghp_[A-Za-z0-9]{20,}|(?:alex_(?:node|boot|pair|tok|ses)|c3[pbn])_[A-Za-z0-9_-]{16,})`)

// Purge permanently deletes a document and what it said before from live storage and .trash/, runs a
// secret-pattern check on the removed body, and returns an honest PurgeReport.
func (idx *Index) Purge(ctx context.Context, docID string) (PurgeReport, error) {
	idx.mutate.Lock()
	defer idx.mutate.Unlock()
	return idx.purge(ctx, docID)
}
func (idx *Index) purge(ctx context.Context, docID string) (PurgeReport, error) {
	if docID != safeFilePart(docID) || strings.HasPrefix(docID, ".") {
		return PurgeReport{}, errors.New("invalid document ID")
	}
	rep := PurgeReport{
		DocID:  docID,
		Caveat: "Deleted from live knowledge directory and derived sag2.db; prior git commits or encrypted backup snapshots are NOT rewritten automatically.",
	}
	candidates := []string{
		filepath.Join(idx.knowledgeDir, ".trash", safeFilePart(docID)+".md"),
	}
	if doc, err := idx.ReadDoc(ctx, docID, domain.VisibilityPrivate); err == nil && doc.Path != "" {
		candidates = append(candidates, filepath.Join(idx.knowledgeDir, filepath.FromSlash(doc.Path)))
	}
	old, err := idx.versions(ctx, docID)
	if err != nil {
		return rep, err
	}
	gone := []change{{id: docID}}
	for _, v := range old {
		candidates = append(candidates, filepath.Join(idx.knowledgeDir, filepath.FromSlash(v.Path)))
		gone = append(gone, change{id: v.ID})
	}
	for _, p := range candidates {
		raw, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		rep.SecretsDetected += len(secretLeakPattern.FindAllString(string(raw), -1))
		if err := os.Remove(p); err != nil {
			return rep, err
		}
		rep.RemovedFiles = append(rep.RemovedFiles, p)
	}
	tx, err := idx.writer.BeginTx(ctx, nil)
	if err != nil {
		return rep, err
	}
	defer func() { _ = tx.Rollback() }()
	for _, c := range gone {
		if err = removeIndexedDoc(ctx, tx, c.id); err != nil {
			return rep, err
		}
	}
	if err := tx.Commit(); err != nil {
		return rep, err
	}
	return rep, idx.recordAll(ctx, "purge", gone...)
}

func mergeHits(a, b []SearchHit) []SearchHit {
	seen := make(map[string]bool, len(a))
	out := make([]SearchHit, 0, len(a)+len(b))
	for _, h := range a {
		if !seen[h.DocID] {
			seen[h.DocID] = true
			out = append(out, h)
		}
	}
	for _, h := range b {
		if !seen[h.DocID] {
			seen[h.DocID] = true
			out = append(out, h)
		}
	}
	return out
}

func truncateRunes(s string, max int) string {
	rs := []rune(s)
	if len(rs) <= max {
		return s
	}
	return string(rs[:max]) + "..."
}

func safeFilePart(s string) string {
	s = strings.TrimSpace(s)
	s = strings.ReplaceAll(s, "/", "_")
	s = strings.ReplaceAll(s, "\\", "_")
	s = strings.ReplaceAll(s, "..", "_")
	if s == "" {
		return "item"
	}
	return s
}

func atomicWriteFile(path string, data []byte, mode os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".sag2-tmp-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(mode); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return err
	}
	cleanup = false
	return nil
}

func maxFloat(a, b float64) float64 {
	if a > b {
		return a
	}
	return b
}

// OwnerMemories selects only current, owner-sourced memories belonging to this
// agent. Unlike general KB search, never expand links or consult remote scorers.
func (idx *Index) OwnerMemories(ctx context.Context, agentID, prompt string) ([]string, error) {
	if err := idx.ready(); err != nil {
		return nil, err
	}
	query := BuildFTSQuery(truncateRunes(prompt, 128))
	if query == "" || agentID == "" || agentID == "shared" {
		return nil, nil
	}
	rows, err := idx.reader.QueryContext(ctx, `
		SELECT d.id, c.content FROM sag2_chunks_fts
		JOIN sag2_chunks c ON c.id=sag2_chunks_fts.chunk_id
		JOIN sag2_docs d ON d.id=c.doc_id
		WHERE sag2_chunks_fts MATCH ? AND d.agent_id=? AND d.kind='memory'
		AND d.status='active' AND c.status='active' AND d.trust_origin=?
  AND NOT EXISTS(SELECT 1 FROM sag2_expiry x WHERE x.doc_id=d.id AND x.until_unix<=unixepoch())
  AND NOT EXISTS(`+saidSince+`)
  ORDER BY bm25(sag2_chunks_fts), d.updated_at DESC LIMIT 12`, query, agentID, domain.TrustDomainOwner)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	seen := map[string]bool{}
	var excerpts []string
	for rows.Next() {
		var id, snippet string
		if err := rows.Scan(&id, &snippet); err != nil {
			return nil, err
		}
		if !seen[id] {
			seen[id] = true
			excerpts = append(excerpts, truncateRunes(snippet, 240))
			if len(excerpts) == 3 {
				break
			}
		}
	}
	return excerpts, rows.Err()
}

// Revised names what the owner's memories say by now, of those that were put right
// or ran out since then, the latest first.
func (idx *Index) Revised(ctx context.Context, agentID string, since time.Time) ([]string, error) {
	if err := idx.ready(); err != nil {
		return nil, err
	}
	rows, err := idx.reader.QueryContext(ctx, `
		SELECT d.title, d.updated_at, coalesce(x.until_unix,0),
		 coalesce((SELECT group_concat(c.content,' ') FROM sag2_chunks c WHERE c.doc_id=d.id),'')
		FROM sag2_docs d LEFT JOIN sag2_expiry x ON x.doc_id=d.id
		WHERE d.agent_id=? AND d.kind='memory' AND d.trust_origin=? AND d.status='active'
		AND (x.until_unix<=unixepoch() OR EXISTS(SELECT 1 FROM sag2_docs old WHERE old.superseded_by=d.id))
		ORDER BY CASE WHEN x.until_unix<=unixepoch() THEN x.until_unix ELSE unixepoch(d.updated_at) END DESC`,
		agentID, domain.TrustDomainOwner)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() && len(out) < 5 {
		var title, updated, content string
		var until int64
		if err := rows.Scan(&title, &updated, &until, &content); err != nil {
			return nil, err
		}
		at, _ := time.Parse(time.RFC3339, updated)
		switch gone := until != 0 && until <= time.Now().Unix(); {
		case gone && time.Unix(until, 0).After(since):
			out = append(out, title+"：已经过期，不再作数")
		case !gone && at.After(since):
			out = append(out, title+"：现在是 "+truncateRunes(content, 240))
		}
	}
	return out, rows.Err()
}

// MemoryEntry omits filesystem paths, raw headers and owner identifiers.
type MemoryEntry struct {
	ID      string `json:"id"`
	Title   string `json:"title"`
	Content string `json:"content"`
}

func (idx *Index) ListOwnerMemories(ctx context.Context, agentID string) ([]MemoryEntry, error) {
	rows, err := idx.reader.QueryContext(ctx, `SELECT d.id,d.title,c.content
 FROM sag2_docs d JOIN sag2_chunks c ON c.doc_id=d.id
 WHERE d.agent_id=? AND d.kind='memory' AND d.trust_origin=? AND d.status='active' AND c.status='active'
  AND NOT EXISTS(SELECT 1 FROM sag2_expiry x WHERE x.doc_id=d.id AND x.until_unix<=unixepoch())
  ORDER BY d.updated_at DESC,d.id,c.rowid`, agentID, domain.TrustDomainOwner)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	entries := []MemoryEntry{}
	for rows.Next() {
		var entry MemoryEntry
		if err := rows.Scan(&entry.ID, &entry.Title, &entry.Content); err != nil {
			return nil, err
		}
		if n := len(entries); n > 0 && entries[n-1].ID == entry.ID {
			entries[n-1].Content += "\n" + entry.Content
		} else {
			entries = append(entries, entry)
		}
	}
	return entries, rows.Err()
}
