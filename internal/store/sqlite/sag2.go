package sqlite

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/open-alex/alex/internal/domain"
)

const sag2SchemaSQL = `
CREATE TABLE IF NOT EXISTS sag2_chunks (
	chunk_id   TEXT PRIMARY KEY,
	tenant_id  TEXT NOT NULL,
	space_id   TEXT NOT NULL,
	path       TEXT NOT NULL,
	category   TEXT NOT NULL,
	title      TEXT NOT NULL,
	heading    TEXT NOT NULL DEFAULT '',
	visibility TEXT NOT NULL,
	aliases    TEXT NOT NULL DEFAULT '',
	body       TEXT NOT NULL,
	tokens     TEXT NOT NULL,
	updated_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_sag2_chunks_tenant_path ON sag2_chunks(tenant_id, path);
CREATE INDEX IF NOT EXISTS idx_sag2_chunks_tenant_space ON sag2_chunks(tenant_id, space_id);
CREATE VIRTUAL TABLE IF NOT EXISTS sag2_chunks_fts USING fts5(
	chunk_id UNINDEXED,
	title,
	aliases,
	heading,
	tokens,
	tokenize='unicode61'
);
CREATE TABLE IF NOT EXISTS sag2_nodes (
	tenant_id   TEXT NOT NULL,
	space_id    TEXT NOT NULL,
	path        TEXT NOT NULL,
	entity_id   TEXT NOT NULL,
	entity_type TEXT NOT NULL,
	title       TEXT NOT NULL,
	tags_json   TEXT NOT NULL DEFAULT '[]',
	revision    TEXT NOT NULL DEFAULT '',
	visibility  TEXT NOT NULL,
	updated_at  TEXT NOT NULL,
	PRIMARY KEY (tenant_id, path)
);
CREATE INDEX IF NOT EXISTS idx_sag2_nodes_entity ON sag2_nodes(tenant_id, space_id, entity_id);
CREATE TABLE IF NOT EXISTS sag2_edges (
	tenant_id  TEXT NOT NULL,
	space_id   TEXT NOT NULL,
	doc_path   TEXT NOT NULL,
	src_id     TEXT NOT NULL,
	rel_type   TEXT NOT NULL,
	dst_id     TEXT NOT NULL,
	source     TEXT NOT NULL,
	confidence REAL NOT NULL DEFAULT 1.0,
	evidence   TEXT NOT NULL DEFAULT '',
	visibility TEXT NOT NULL,
	updated_at TEXT NOT NULL,
	PRIMARY KEY (tenant_id, doc_path, src_id, rel_type, dst_id)
);
CREATE INDEX IF NOT EXISTS idx_sag2_edges_src ON sag2_edges(tenant_id, space_id, src_id);
CREATE INDEX IF NOT EXISTS idx_sag2_edges_dst ON sag2_edges(tenant_id, space_id, dst_id);
`

// SAG2Store implements domain.SAG2Index on top of a dedicated derived SQLite WAL + FTS5
// database at $ALEX_HOME/hubs/<hub_id>/cache/sag2.db so Brain indexing is completely isolated
// from hot control-plane writes in db/alex.db and can be rebuilt from brain/ at any time.
type SAG2Store struct {
	db      *sql.DB
	writeMu sync.Mutex // serializes SQLite write transactions cleanly
}

// OpenSAG2 opens (or creates) the rebuildable derived SAG2 FTS5 index at dbPath.
func OpenSAG2(ctx context.Context, dbPath string) (*SAG2Store, error) {
	if strings.TrimSpace(dbPath) == "" {
		return nil, fmt.Errorf("sag2: db path required: %w", domain.ErrInvalidInput)
	}
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o700); err != nil {
		return nil, fmt.Errorf("sag2.mkdir: %w", err)
	}
	dsn := fmt.Sprintf("file:%s?_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)&_pragma=busy_timeout(5000)&_pragma=temp_store(MEMORY)", dbPath)
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("sag2.open: %w", err)
	}
	db.SetMaxOpenConns(4)
	db.SetMaxIdleConns(2)
	if _, err := db.ExecContext(ctx, sag2SchemaSQL); err != nil {
		_ = db.Close() //nolint:errcheck // returning primary schema init error
		return nil, fmt.Errorf("sag2.schema: %w", err)
	}
	return &SAG2Store{db: db}, nil
}

// Close closes the derived SAG2 database handle.
func (s *SAG2Store) Close() error {
	if s == nil || s.db == nil {
		return nil
	}
	return s.db.Close()
}

// UpsertDocChunks atomically replaces all indexed chunks for (tenant_id, docPath).
func (s *SAG2Store) UpsertDocChunks(ctx context.Context, scope domain.AuthScope, docPath string, chunks []domain.SAG2Chunk) error {
	if s == nil || s.db == nil {
		return nil
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("sag2.upsert.begin: %w", err)
	}
	defer func() {
		if tx != nil {
			if rbErr := tx.Rollback(); rbErr != nil {
				return
			}
		}
	}()

	if err := deleteDocTx(ctx, tx, scope.TenantID, docPath); err != nil {
		return err
	}
	for _, c := range chunks {
		toks := c.Tokens
		if toks == "" {
			toks = TokenizeCJK(c.Title + " " + c.Aliases + " " + c.Heading + " " + c.Body)
		}
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO sag2_chunks(chunk_id, tenant_id, space_id, path, category, title, heading, visibility, aliases, body, tokens, updated_at)
			VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		`, c.ChunkID, scope.TenantID, c.SpaceID, docPath, c.Category, c.Title, c.Heading, string(c.Visibility), c.Aliases, c.Body, toks, c.UpdatedAt.UTC().Format(time.RFC3339)); err != nil {
			return fmt.Errorf("sag2.upsert.insert: %w", err)
		}
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO sag2_chunks_fts(chunk_id, title, aliases, heading, tokens)
			VALUES(?, ?, ?, ?, ?)
		`, c.ChunkID, TokenizeCJK(c.Title), TokenizeCJK(c.Aliases), TokenizeCJK(c.Heading), toks); err != nil {
			return fmt.Errorf("sag2.upsert.fts: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("sag2.upsert.commit: %w", err)
	}
	tx = nil
	return nil
}

// DeleteDoc removes all chunks belonging to (tenant_id, docPath).
func (s *SAG2Store) DeleteDoc(ctx context.Context, scope domain.AuthScope, docPath string) error {
	if s == nil || s.db == nil {
		return nil
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("sag2.delete.begin: %w", err)
	}
	defer func() {
		if tx != nil {
			if rbErr := tx.Rollback(); rbErr != nil {
				return
			}
		}
	}()
	if err := deleteDocTx(ctx, tx, scope.TenantID, docPath); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("sag2.delete.commit: %w", err)
	}
	tx = nil
	return nil
}

// ReplaceTenantChunks atomically swaps all indexed chunks for scope.TenantID inside one SQLite WAL
// transaction, pre-tokenizing before acquiring the write lock so readers never see a wiped index.
func (s *SAG2Store) ReplaceTenantChunks(ctx context.Context, scope domain.AuthScope, chunks []domain.SAG2Chunk) error {
	if s == nil || s.db == nil {
		return nil
	}
	type preparedChunk struct {
		chunk        domain.SAG2Chunk
		bodyTokens   string
		titleTokens  string
		aliasTokens  string
		headerTokens string
	}
	prepared := make([]preparedChunk, len(chunks))
	for i, c := range chunks {
		toks := c.Tokens
		if toks == "" {
			toks = TokenizeCJK(c.Title + " " + c.Aliases + " " + c.Heading + " " + c.Body)
		}
		prepared[i] = preparedChunk{
			chunk:        c,
			bodyTokens:   toks,
			titleTokens:  TokenizeCJK(c.Title),
			aliasTokens:  TokenizeCJK(c.Aliases),
			headerTokens: TokenizeCJK(c.Heading),
		}
	}

	s.writeMu.Lock()
	defer s.writeMu.Unlock()

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("sag2.replace.begin: %w", err)
	}
	defer func() {
		if tx != nil {
			if rbErr := tx.Rollback(); rbErr != nil {
				return
			}
		}
	}()
	if _, err := tx.ExecContext(ctx, `DELETE FROM sag2_chunks_fts WHERE chunk_id IN (SELECT chunk_id FROM sag2_chunks WHERE tenant_id = ?)`, scope.TenantID); err != nil {
		return fmt.Errorf("sag2.replace.clear_fts: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM sag2_chunks WHERE tenant_id = ?`, scope.TenantID); err != nil {
		return fmt.Errorf("sag2.replace.clear_chunks: %w", err)
	}
	for _, p := range prepared {
		c := p.chunk
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO sag2_chunks(chunk_id, tenant_id, space_id, path, category, title, heading, visibility, aliases, body, tokens, updated_at)
			VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		`, c.ChunkID, scope.TenantID, c.SpaceID, c.Path, c.Category, c.Title, c.Heading, string(c.Visibility), c.Aliases, c.Body, p.bodyTokens, c.UpdatedAt.UTC().Format(time.RFC3339)); err != nil {
			return fmt.Errorf("sag2.replace.insert: %w", err)
		}
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO sag2_chunks_fts(chunk_id, title, aliases, heading, tokens)
			VALUES(?, ?, ?, ?, ?)
		`, c.ChunkID, p.titleTokens, p.aliasTokens, p.headerTokens, p.bodyTokens); err != nil {
			return fmt.Errorf("sag2.replace.fts: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("sag2.replace.commit: %w", err)
	}
	tx = nil
	return nil
}

// ResetTenant clears all indexed chunks for scope.TenantID prior to a full rebuild from brain/.
func (s *SAG2Store) ResetTenant(ctx context.Context, scope domain.AuthScope) error {
	if s == nil || s.db == nil {
		return nil
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("sag2.reset.begin: %w", err)
	}
	defer func() {
		if tx != nil {
			if rbErr := tx.Rollback(); rbErr != nil {
				return
			}
		}
	}()
	if _, err := tx.ExecContext(ctx, `DELETE FROM sag2_chunks_fts WHERE chunk_id IN (SELECT chunk_id FROM sag2_chunks WHERE tenant_id = ?)`, scope.TenantID); err != nil {
		return fmt.Errorf("sag2.reset.fts: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM sag2_chunks WHERE tenant_id = ?`, scope.TenantID); err != nil {
		return fmt.Errorf("sag2.reset.chunks: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM sag2_edges WHERE tenant_id = ?`, scope.TenantID); err != nil {
		return fmt.Errorf("sag2.reset.edges: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM sag2_nodes WHERE tenant_id = ?`, scope.TenantID); err != nil {
		return fmt.Errorf("sag2.reset.nodes: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("sag2.reset.commit: %w", err)
	}
	tx = nil
	return nil
}

func deleteDocTx(ctx context.Context, tx *sql.Tx, tenantID, docPath string) error {
	if _, err := tx.ExecContext(ctx, `DELETE FROM sag2_chunks_fts WHERE chunk_id IN (SELECT chunk_id FROM sag2_chunks WHERE tenant_id = ? AND path = ?)`, tenantID, docPath); err != nil {
		return fmt.Errorf("sag2.delete.fts: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM sag2_chunks WHERE tenant_id = ? AND path = ?`, tenantID, docPath); err != nil {
		return fmt.Errorf("sag2.delete.chunks: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM sag2_edges WHERE tenant_id = ? AND doc_path = ?`, tenantID, docPath); err != nil {
		return fmt.Errorf("sag2.delete.edges: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM sag2_nodes WHERE tenant_id = ? AND path = ?`, tenantID, docPath); err != nil {
		return fmt.Errorf("sag2.delete.nodes: %w", err)
	}
	return nil
}

// SearchBM25 executes pure-local CJK 2-gram + ASCII FTS5 BM25 retrieval with hard physical
// tenant, space_id, and visibility isolation.
func (s *SAG2Store) SearchBM25(ctx context.Context, scope domain.AuthScope, spaceID, query string, vis domain.Visibility, limit int) ([]domain.SAG2Chunk, error) {
	if s == nil || s.db == nil {
		return nil, nil
	}
	if limit <= 0 || limit > 50 {
		limit = 8
	}
	matchExpr := buildFTSMatchQuery(query)
	if matchExpr == "" {
		return nil, nil
	}

	visList := allowedVisibilities(vis)
	if len(visList) == 0 {
		return nil, nil
	}

	var args []any
	args = append(args, matchExpr, scope.TenantID)

	visPlaceholders := make([]string, 0, len(visList))
	for _, v := range visList {
		visPlaceholders = append(visPlaceholders, "?")
		args = append(args, string(v))
	}

	spaceClause := ""
	if cleanSpace := strings.TrimSpace(spaceID); cleanSpace != "" {
		spaceClause = " AND (c.space_id = ? OR c.space_id = 'shared')"
		args = append(args, cleanSpace)
	}
	args = append(args, limit)

	sqlQuery := fmt.Sprintf(`
		SELECT c.chunk_id, c.tenant_id, c.space_id, c.path, c.category, c.title, c.heading,
		       c.visibility, c.aliases, c.body, c.updated_at,
		       bm25(sag2_chunks_fts, 4.0, 5.0, 3.0, 1.0) AS rank_score
		FROM sag2_chunks_fts
		JOIN sag2_chunks c ON c.chunk_id = sag2_chunks_fts.chunk_id
		WHERE sag2_chunks_fts MATCH ?
		  AND c.tenant_id = ?
		  AND c.visibility IN (%s)%s
		ORDER BY rank_score ASC, c.updated_at DESC
		LIMIT ?
	`, strings.Join(visPlaceholders, ","), spaceClause)

	rows, err := s.db.QueryContext(ctx, sqlQuery, args...)
	if err != nil {
		return nil, fmt.Errorf("sag2.search_bm25: %w", err)
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil {
			return
		}
	}()

	out := make([]domain.SAG2Chunk, 0, limit)
	for rows.Next() {
		var (
			c          domain.SAG2Chunk
			visRaw     string
			updatedRaw string
			rawRank    float64
		)
		if err := rows.Scan(
			&c.ChunkID, &c.TenantID, &c.SpaceID, &c.Path, &c.Category, &c.Title, &c.Heading,
			&visRaw, &c.Aliases, &c.Body, &updatedRaw, &rawRank,
		); err != nil {
			return nil, fmt.Errorf("sag2.search_bm25.scan: %w", err)
		}
		c.Visibility = domain.Visibility(visRaw)
		if ts, parseErr := time.Parse(time.RFC3339, updatedRaw); parseErr == nil {
			c.UpdatedAt = ts
		}
		// SQLite FTS5 bm25() returns smaller (more negative) values for better matches; flip to positive.
		if rawRank < 0 {
			c.BM25Score = -rawRank
		} else {
			c.BM25Score = 1.0 / (1.0 + rawRank)
		}
		out = append(out, c)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("sag2.search_bm25.rows: %w", err)
	}
	return out, nil
}

// Stats returns the number of distinct indexed Brain documents, total chunks, and latest update time.
func (s *SAG2Store) Stats(ctx context.Context, scope domain.AuthScope) (int, int, time.Time, error) {
	if s == nil || s.db == nil {
		return 0, 0, time.Time{}, nil
	}
	var (
		docs       int
		chunks     int
		maxUpdated sql.NullString
	)
	err := s.db.QueryRowContext(ctx, `
		SELECT COUNT(DISTINCT path), COUNT(*), MAX(updated_at)
		FROM sag2_chunks
		WHERE tenant_id = ?
	`, scope.TenantID).Scan(&docs, &chunks, &maxUpdated)
	if err != nil {
		return 0, 0, time.Time{}, fmt.Errorf("sag2.stats: %w", err)
	}
	var ts time.Time
	if maxUpdated.Valid && maxUpdated.String != "" {
		if parsed, pErr := time.Parse(time.RFC3339, maxUpdated.String); pErr == nil {
			ts = parsed
		}
	}
	return docs, chunks, ts, nil
}

func allowedVisibilities(caller domain.Visibility) []domain.Visibility {
	return domain.AllowedVisibilities(caller)
}

// TokenizeCJK produces a pure-Go FTS5-friendly token string combining lowercased ASCII/identifier
// words with overlapping CJK bigrams and unigrams so mixed Chinese/English queries match accurately
// with zero external CGo tokenizers.
func TokenizeCJK(input string) string {
	var (
		tokens []string
		ascii  strings.Builder
		cjkRun []rune
	)
	flushASCII := func() {
		if ascii.Len() == 0 {
			return
		}
		w := strings.ToLower(ascii.String())
		ascii.Reset()
		if len(w) >= 2 || (len(w) == 1 && w[0] >= '0' && w[0] <= '9') {
			tokens = append(tokens, w)
		}
	}
	flushCJK := func() {
		if len(cjkRun) == 0 {
			return
		}
		// Overlapping bigrams carry phrase specificity; unigrams preserve single-character entity recall.
		for i := 0; i < len(cjkRun)-1; i++ {
			tokens = append(tokens, string(cjkRun[i:i+2]))
		}
		for _, r := range cjkRun {
			tokens = append(tokens, string(r))
		}
		cjkRun = cjkRun[:0]
	}

	for _, r := range input {
		switch {
		case unicode.Is(unicode.Han, r) || unicode.Is(unicode.Hiragana, r) || unicode.Is(unicode.Katakana, r) || unicode.Is(unicode.Hangul, r):
			flushASCII()
			cjkRun = append(cjkRun, r)
		case (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '-':
			flushCJK()
			ascii.WriteRune(r)
		default:
			flushASCII()
			flushCJK()
		}
	}
	flushASCII()
	flushCJK()
	return strings.Join(tokens, " ")
}

func buildFTSMatchQuery(raw string) string {
	toks := strings.Fields(TokenizeCJK(raw))
	if len(toks) == 0 {
		return ""
	}
	seen := make(map[string]struct{}, len(toks))
	quoted := make([]string, 0, min(len(toks), 24))
	// Prefer multi-character tokens (ASCII words + CJK bigrams) for high lexical precision;
	// only fall back to single-character CJK unigrams when no multi-character tokens exist.
	for _, t := range toks {
		if len([]rune(t)) < 2 {
			continue
		}
		if _, ok := seen[t]; ok {
			continue
		}
		seen[t] = struct{}{}
		clean := strings.ReplaceAll(t, `"`, "")
		if clean == "" {
			continue
		}
		quoted = append(quoted, `"`+clean+`"`)
		if len(quoted) >= 24 {
			break
		}
	}
	if len(quoted) == 0 {
		for _, t := range toks {
			if _, ok := seen[t]; ok {
				continue
			}
			seen[t] = struct{}{}
			clean := strings.ReplaceAll(t, `"`, "")
			if clean == "" {
				continue
			}
			quoted = append(quoted, `"`+clean+`"`)
			if len(quoted) >= 12 {
				break
			}
		}
	}
	if len(quoted) == 0 {
		return ""
	}
	return strings.Join(quoted, " OR ")
}
