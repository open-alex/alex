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
)

func normalizeIsolation(raw string) string {
	if strings.EqualFold(strings.TrimSpace(raw), domain.IsolationL1) {
		return domain.IsolationL1
	}
	return domain.IsolationL0
}

// migrateV4 applies additive, idempotent v0.3 schema changes preserving all v0.1/v0.2 data.
func (s *Store) migrateV4(ctx context.Context) error {
	cols := []struct {
		table string
		col   string
		ddl   string
	}{
		{"chats", "trust_domain", `ALTER TABLE chats ADD COLUMN trust_domain TEXT NOT NULL DEFAULT 'owner'`},
		{"chats", "persona_tools_json", `ALTER TABLE chats ADD COLUMN persona_tools_json TEXT NOT NULL DEFAULT '[]'`},
		{"nodes", "isolation", `ALTER TABLE nodes ADD COLUMN isolation TEXT NOT NULL DEFAULT 'L0'`},
	}
	for _, m := range cols {
		if err := s.ensureColumn(ctx, m.table, m.col, m.ddl); err != nil {
			return fmt.Errorf("migrate v4 %s.%s: %w", m.table, m.col, err)
		}
	}

	if _, err := s.writer.ExecContext(ctx, `
CREATE TABLE IF NOT EXISTS knowledge_items (
	id TEXT PRIMARY KEY,
	agent_id TEXT NOT NULL,
	title TEXT NOT NULL,
	content TEXT NOT NULL,
	visibility_rank INTEGER NOT NULL DEFAULT 2,
	trust_origin TEXT NOT NULL DEFAULT 'owner',
	source_ref TEXT NOT NULL DEFAULT '',
	status TEXT NOT NULL DEFAULT 'active',
	created_at TEXT NOT NULL,
	updated_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_knowledge_agent_vis ON knowledge_items(agent_id, status, visibility_rank);

CREATE TABLE IF NOT EXISTS assets (
	id TEXT PRIMARY KEY,
	session_id TEXT NOT NULL DEFAULT '',
	node_id TEXT NOT NULL DEFAULT '',
	name TEXT NOT NULL,
	content_type TEXT NOT NULL DEFAULT 'application/octet-stream',
	size_bytes INTEGER NOT NULL DEFAULT 0,
	sha256 TEXT NOT NULL,
	visibility_rank INTEGER NOT NULL DEFAULT 2,
	storage_path TEXT NOT NULL,
	created_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_assets_session ON assets(session_id, created_at);
`); err != nil {
		return fmt.Errorf("migrate v4 tables: %w", err)
	}

	if err := s.ensureColumn(ctx, "knowledge_items", "visibility_rank",
		`ALTER TABLE knowledge_items ADD COLUMN visibility_rank INTEGER NOT NULL DEFAULT 2`); err != nil {
		return fmt.Errorf("migrate v4 knowledge_items.visibility_rank: %w", err)
	}

	if _, err := s.writer.ExecContext(ctx,
		`INSERT OR REPLACE INTO system_state(key, value) VALUES ('schema_version', '4')`,
	); err != nil {
		return fmt.Errorf("bump schema_version v4: %w", err)
	}
	return nil
}

// GetChat loads a chat including v0.3 trust_domain and persona_tools ceiling.
func (s *Store) GetChat(ctx context.Context, chatID domain.ChatID) (domain.Chat, error) {
	return scanChat(s.reader.QueryRowContext(ctx, `SELECT `+chatColumns+` FROM chats WHERE id=?`, string(chatID)))
}

// ChatsOf reads where a list of conversations takes place, all in one go.
func (s *Store) ChatsOf(ctx context.Context, list []domain.Thread) (map[domain.ChatID]domain.Chat, error) {
	ids := make([]domain.ChatID, len(list))
	for i, th := range list {
		ids[i] = th.ChatID
	}
	raw, err := json.Marshal(ids)
	if err != nil {
		return nil, err
	}
	rows, err := s.reader.QueryContext(ctx, `SELECT `+chatColumns+` FROM chats WHERE id IN (SELECT value FROM json_each(?))`, string(raw))
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := make(map[domain.ChatID]domain.Chat, len(ids))
	for rows.Next() {
		c, err := scanChat(rows)
		if err != nil {
			return nil, err
		}
		out[c.ID] = c
	}
	return out, rows.Err()
}

const chatColumns = `id, channel, external_chat_id, agent_id, persona_id, active_thread_id, trust_domain, persona_tools_json, created_at`

func scanChat(row rowScanner) (domain.Chat, error) {
	var c domain.Chat
	var id, aid, pid, act, td, toolsJSON, ts string
	err := row.Scan(&id, &c.Channel, &c.ExternalChatID, &aid, &pid, &act, &td, &toolsJSON, &ts)
	if err != nil {
		return c, err
	}
	c.ID = domain.ChatID(id)
	c.AgentID = domain.AgentID(aid)
	c.PersonaID = domain.PersonaID(pid)
	c.ActiveThreadID = domain.ThreadID(act)
	if strings.TrimSpace(td) == "" {
		td = domain.TrustDomainOwner
	}
	c.TrustDomain = td
	if strings.TrimSpace(toolsJSON) != "" {
		_ = json.Unmarshal([]byte(toolsJSON), &c.PersonaTools)
	}
	c.CreatedAt = parseTime(ts)
	return c, nil
}

// SetChatTrustDomain binds a chat's trust_domain and optional external persona tool ceiling.
// Once a chat is bound to an external trust domain (`ext:*`), it is immutable and cannot be promoted to `owner`.
func (s *Store) SetChatTrustDomain(ctx context.Context, chatID domain.ChatID, trustDomain string, personaTools []string) error {
	td := strings.TrimSpace(trustDomain)
	if td == "" {
		td = domain.TrustDomainOwner
	}
	// A repeated binding must preserve an administrator's narrower tool list.
	var encoded any
	if personaTools != nil {
		data, _ := json.Marshal(personaTools)
		encoded = string(data)
	}
	result, err := s.writer.ExecContext(ctx,
		`UPDATE chats SET trust_domain=?, persona_tools_json=COALESCE(?,persona_tools_json)
   WHERE id=? AND (trust_domain NOT LIKE 'ext:%' OR trust_domain=?)`, td, encoded, string(chatID), td)
	if err != nil {
		return err
	}
	if n, _ := result.RowsAffected(); n != 1 {
		return fmt.Errorf("chat %q missing or trust_domain immutable", chatID)
	}
	return nil
}

// SetNodeIsolation sets a node's isolation tier ("L0" or "L1").
func (s *Store) SetNodeIsolation(ctx context.Context, nodeID domain.NodeID, isolation string) error {
	iso := normalizeIsolation(isolation)
	res, err := s.writer.ExecContext(ctx, `UPDATE nodes SET isolation=? WHERE id=?`, iso, string(nodeID))
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

// UpsertKnowledgeItem writes a knowledge entry with Fail-Closed visibility_rank normalization.
func (s *Store) UpsertKnowledgeItem(ctx context.Context, item domain.KnowledgeItem) (domain.KnowledgeItem, error) {
	if item.ID == "" {
		item.ID = domain.NewID("knw")
	}
	item.VisibilityRank = domain.NormalizeVisibilityRank(item.VisibilityRank)
	if strings.TrimSpace(item.TrustOrigin) == "" {
		item.TrustOrigin = domain.TrustDomainOwner
	}
	if strings.TrimSpace(item.Status) == "" {
		item.Status = "active"
	}
	now := time.Now().UTC()
	if item.CreatedAt.IsZero() {
		item.CreatedAt = now
	}
	item.UpdatedAt = now

	res, err := s.writer.ExecContext(ctx,
		`INSERT INTO knowledge_items(id, agent_id, title, content, visibility_rank, trust_origin, source_ref, status, created_at, updated_at)
		 VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT(id) DO UPDATE SET
		   title=excluded.title, content=excluded.content, visibility_rank=excluded.visibility_rank,
		   source_ref=excluded.source_ref, status=excluded.status, updated_at=excluded.updated_at
		 WHERE knowledge_items.trust_origin=excluded.trust_origin`,
		item.ID, string(item.AgentID), item.Title, item.Content, item.VisibilityRank,
		item.TrustOrigin, item.SourceRef, item.Status,
		item.CreatedAt.UTC().Format(time.RFC3339Nano), item.UpdatedAt.UTC().Format(time.RFC3339Nano),
	)
	if err == nil {
		if n, e := res.RowsAffected(); e == nil && n == 0 { // what others say does not replace what the owner said
			err = errors.New("document unavailable")
		}
	}
	return item, err
}

// SearchKnowledgeItems enforces strict visibility_rank <= maxVisibilityRank filtering in SQL.
func (s *Store) SearchKnowledgeItems(ctx context.Context, agentID domain.AgentID, query string, maxVisibilityRank int, limit int) ([]domain.KnowledgeItem, error) {
	if maxVisibilityRank < domain.VisibilityExternalSafe || maxVisibilityRank > domain.VisibilityPrivate {
		// Fail-Closed: invalid max rank grants only external_safe.
		maxVisibilityRank = domain.VisibilityExternalSafe
	}
	if limit <= 0 {
		limit = 20
	}
	q := "%" + strings.TrimSpace(query) + "%"
	rows, err := s.reader.QueryContext(ctx,
		`SELECT id, agent_id, title, content, visibility_rank, trust_origin, source_ref, status, created_at, updated_at
		 FROM knowledge_items
		 WHERE (agent_id = ? OR agent_id = 'shared')
		   AND status = 'active'
		   AND visibility_rank <= ?
		   AND (title LIKE ? OR content LIKE ?)
		 ORDER BY visibility_rank ASC, updated_at DESC
		 LIMIT ?`,
		string(agentID), maxVisibilityRank, q, q, limit,
	)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []domain.KnowledgeItem
	for rows.Next() {
		var it domain.KnowledgeItem
		var aid, cAt, uAt string
		if err := rows.Scan(&it.ID, &aid, &it.Title, &it.Content, &it.VisibilityRank, &it.TrustOrigin, &it.SourceRef, &it.Status, &cAt, &uAt); err != nil {
			return nil, err
		}
		it.AgentID = domain.AgentID(aid)
		it.CreatedAt = parseTime(cAt)
		it.UpdatedAt = parseTime(uAt)
		// Double-check rank in Go layer (defense in depth).
		if it.VisibilityRank <= maxVisibilityRank {
			out = append(out, it)
		}
	}
	return out, rows.Err()
}

// GetKnowledgeItem returns a single item only if its visibility_rank <= maxVisibilityRank.
func (s *Store) GetKnowledgeItem(ctx context.Context, id string, maxVisibilityRank int) (domain.KnowledgeItem, error) {
	if maxVisibilityRank < domain.VisibilityExternalSafe || maxVisibilityRank > domain.VisibilityPrivate {
		maxVisibilityRank = domain.VisibilityExternalSafe
	}
	var it domain.KnowledgeItem
	var aid, cAt, uAt string
	err := s.reader.QueryRowContext(ctx,
		`SELECT id, agent_id, title, content, visibility_rank, trust_origin, source_ref, status, created_at, updated_at
		 FROM knowledge_items
		 WHERE id = ? AND visibility_rank <= ?`,
		id, maxVisibilityRank,
	).Scan(&it.ID, &aid, &it.Title, &it.Content, &it.VisibilityRank, &it.TrustOrigin, &it.SourceRef, &it.Status, &cAt, &uAt)
	if err != nil {
		return it, err
	}
	it.AgentID = domain.AgentID(aid)
	it.CreatedAt = parseTime(cAt)
	it.UpdatedAt = parseTime(uAt)
	return it, nil
}

func (s *Store) CreateAsset(ctx context.Context, a domain.Asset) (domain.Asset, error) {
	if a.ID == "" {
		a.ID = domain.NewID("ast")
	}
	a.VisibilityRank = domain.NormalizeVisibilityRank(a.VisibilityRank)
	if strings.TrimSpace(a.ContentType) == "" {
		a.ContentType = "application/octet-stream"
	}
	if a.CreatedAt.IsZero() {
		a.CreatedAt = time.Now().UTC()
	}
	_, err := s.writer.ExecContext(ctx,
		`INSERT INTO assets(id, session_id, node_id, name, content_type, size_bytes, sha256, visibility_rank, storage_path, created_at)
		 VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		a.ID, string(a.SessionID), string(a.NodeID), a.Name, a.ContentType, a.SizeBytes,
		a.SHA256, a.VisibilityRank, a.StoragePath, a.CreatedAt.UTC().Format(time.RFC3339Nano),
	)
	return a, err
}

func (s *Store) GetAsset(ctx context.Context, id string) (domain.Asset, error) {
	var a domain.Asset
	var sid, nid, ts string
	err := s.reader.QueryRowContext(ctx,
		`SELECT id, session_id, node_id, name, content_type, size_bytes, sha256, visibility_rank, storage_path, created_at
		 FROM assets WHERE id=?`,
		id,
	).Scan(&a.ID, &sid, &nid, &a.Name, &a.ContentType, &a.SizeBytes, &a.SHA256, &a.VisibilityRank, &a.StoragePath, &ts)
	if err != nil {
		return a, err
	}
	a.SessionID = domain.SessionID(sid)
	a.NodeID = domain.NodeID(nid)
	a.CreatedAt = parseTime(ts)
	return a, nil
}

func (s *Store) ListAssetsBySession(ctx context.Context, sid domain.SessionID) ([]domain.Asset, error) {
	rows, err := s.reader.QueryContext(ctx,
		`SELECT id, session_id, node_id, name, content_type, size_bytes, sha256, visibility_rank, storage_path, created_at
		 FROM assets WHERE session_id=? ORDER BY created_at DESC`,
		string(sid),
	)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []domain.Asset
	for rows.Next() {
		var a domain.Asset
		var sID, nID, ts string
		if err := rows.Scan(&a.ID, &sID, &nID, &a.Name, &a.ContentType, &a.SizeBytes, &a.SHA256, &a.VisibilityRank, &a.StoragePath, &ts); err != nil {
			return nil, err
		}
		a.SessionID = domain.SessionID(sID)
		a.NodeID = domain.NodeID(nID)
		a.CreatedAt = parseTime(ts)
		out = append(out, a)
	}
	return out, rows.Err()
}
