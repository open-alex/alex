package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/domain"
)

func nowRFC3339() string {
	return time.Now().UTC().Format(time.RFC3339Nano)
}

func parseTime(s string) time.Time {
	t, _ := time.Parse(time.RFC3339Nano, s)
	return t
}

func (s *Store) GetSystemState(ctx context.Context, key string) (string, error) {
	var val string
	err := s.reader.QueryRowContext(ctx, `SELECT value FROM system_state WHERE key=?`, key).Scan(&val)
	return val, err
}

func (s *Store) SetSystemState(ctx context.Context, key, value string) error {
	_, err := s.writer.ExecContext(ctx,
		`INSERT INTO system_state(key, value) VALUES(?, ?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`,
		key, value,
	)
	return err
}

// TakeSystemState removes what is kept under a key, and tells whether it was still
// that. Of several that want it, one gets it.
func (s *Store) TakeSystemState(ctx context.Context, key, value string) (bool, error) {
	res, err := s.writer.ExecContext(ctx, `DELETE FROM system_state WHERE key=? AND value=?`, key, value)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

// SwapSystemState puts something else under a key, if what is kept there is still that.
func (s *Store) SwapSystemState(ctx context.Context, key, value, next string) (bool, error) {
	return swapSystemState(ctx, s.writer, key, value, next)
}

func swapSystemState(ctx context.Context, writer messageWriter, key, value, next string) (bool, error) {
	res, err := writer.ExecContext(ctx, `UPDATE system_state SET value=? WHERE key=? AND value=?`, next, key, value)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

// SwapStateWithNotice makes the new state visible only when its explanation
// is durable. Another writer winning the race leaves no notice behind.
func (s *Store) SwapStateWithNotice(ctx context.Context, key, before, after string, notice domain.Message) (bool, error) {
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback() }()
	if changed, err := swapSystemState(ctx, tx, key, before, after); err != nil || !changed {
		return false, err
	}
	if _, err := appendMessage(ctx, tx, notice); err != nil {
		return false, err
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return true, nil
}

// SystemStates lists what is kept under the keys that begin with prefix, by what
// comes after it.
func (s *Store) SystemStates(ctx context.Context, prefix string) (map[string]string, error) {
	rows, err := s.reader.QueryContext(ctx, `SELECT substr(key, ?), value FROM system_state WHERE key>=? AND key<?`, len(prefix)+1, prefix, prefix+"~")
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	all := map[string]string{}
	for rows.Next() {
		var key, value string
		if err := rows.Scan(&key, &value); err != nil {
			return nil, err
		}
		all[key] = value
	}
	return all, rows.Err()
}

// LimitWaitKey is before the conversation in which a turn waits for its quota.
const LimitWaitKey = "limit-wait:"

// dropLimitWaits has nothing go on by itself any more for a goal that is over.
func dropLimitWaits(ctx context.Context, tx *sql.Tx, mid domain.MissionID, u *Uncommitted) error {
	where := []domain.ThreadID{}
	if u != nil && u.Hold == HoldLimit { // that may be a conversation with another goal, or none
		where = u.Threads
	}
	threads, _ := json.Marshal(where)
	_, err := tx.ExecContext(ctx, `DELETE FROM system_state WHERE key IN (SELECT ?1||id FROM threads WHERE mission_id=?2 UNION ALL SELECT ?1||value FROM json_each(?3))`, LimitWaitKey, mid, string(threads))
	return err
}

func (s *Store) CreateAgent(ctx context.Context, a domain.Agent) error {
	if a.ID == "" {
		a.ID = domain.AgentID(domain.NewID("agt"))
	}
	if a.CreatedAt.IsZero() {
		a.CreatedAt = time.Now().UTC()
	}
	_, err := s.writer.ExecContext(ctx,
		`INSERT INTO agents(id, name, system_prompt, default_persona_id, default_model, created_at)
		 VALUES(?, ?, ?, ?, ?, ?)`,
		string(a.ID), a.Name, a.SystemPrompt, string(a.DefaultPersonaID), a.DefaultModel, a.CreatedAt.UTC().Format(time.RFC3339Nano),
	)
	return err
}

func (s *Store) GetAgentByName(ctx context.Context, name string) (domain.Agent, error) {
	var a domain.Agent
	var id, defP, ts string
	err := s.reader.QueryRowContext(ctx,
		`SELECT id, name, system_prompt, default_persona_id, default_model, created_at FROM agents WHERE name=?`,
		name,
	).Scan(&id, &a.Name, &a.SystemPrompt, &defP, &a.DefaultModel, &ts)
	if err != nil {
		return a, err
	}
	a.ID = domain.AgentID(id)
	a.DefaultPersonaID = domain.PersonaID(defP)
	a.CreatedAt = parseTime(ts)
	return a, nil
}

func (s *Store) GetAgent(ctx context.Context, id domain.AgentID) (domain.Agent, error) {
	var a domain.Agent
	var aid, defP, ts string
	err := s.reader.QueryRowContext(ctx,
		`SELECT id, name, system_prompt, default_persona_id, default_model, created_at FROM agents WHERE id=?`,
		string(id),
	).Scan(&aid, &a.Name, &a.SystemPrompt, &defP, &a.DefaultModel, &ts)
	if err != nil {
		return a, err
	}
	a.ID = domain.AgentID(aid)
	a.DefaultPersonaID = domain.PersonaID(defP)
	a.CreatedAt = parseTime(ts)
	return a, nil
}

func (s *Store) CreatePersona(ctx context.Context, p domain.Persona) error {
	if p.ID == "" {
		p.ID = domain.PersonaID(domain.NewID("per"))
	}
	if p.CreatedAt.IsZero() {
		p.CreatedAt = time.Now().UTC()
	}
	allowBytes, _ := json.Marshal(p.ToolAllow)
	_, err := s.writer.ExecContext(ctx,
		`INSERT INTO personas(id, agent_id, name, style_prompt, tool_allow_json, response_budget_tokens, created_at)
		 VALUES(?, '', ?, ?, ?, ?, ?)`,
		string(p.ID), p.Name, p.StylePrompt, string(allowBytes), p.ResponseBudgetTokens, p.CreatedAt.UTC().Format(time.RFC3339Nano),
	)
	return err
}

func (s *Store) GetPersona(ctx context.Context, id domain.PersonaID) (domain.Persona, error) {
	return s.readPersona(ctx, `id=?`, string(id))
}

func (s *Store) GetPersonaByName(ctx context.Context, name string) (domain.Persona, error) {
	return s.readPersona(ctx, `name=? ORDER BY created_at LIMIT 1`, name)
}

func (s *Store) readPersona(ctx context.Context, where, key string) (domain.Persona, error) {
	var p domain.Persona
	var pid, allowJSON, ts string
	err := s.reader.QueryRowContext(ctx,
		`SELECT id, name, style_prompt, tool_allow_json, response_budget_tokens, created_at FROM personas WHERE `+where, key,
	).Scan(&pid, &p.Name, &p.StylePrompt, &allowJSON, &p.ResponseBudgetTokens, &ts)
	if err != nil {
		return p, err
	}
	p.ID = domain.PersonaID(pid)
	_ = json.Unmarshal([]byte(allowJSON), &p.ToolAllow)
	p.CreatedAt = parseTime(ts)
	return p, nil
}

func (s *Store) UpsertNode(ctx context.Context, n domain.Node) error {
	if n.ID == "" {
		n.ID = domain.NodeID(domain.NewID("nod"))
	}
	if n.CreatedAt.IsZero() {
		n.CreatedAt = time.Now().UTC()
	}
	if n.LastSeenAt.IsZero() {
		n.LastSeenAt = time.Now().UTC()
	}
	iso := normalizeIsolation(n.Isolation)
	if n.Isolation == "" && n.Labels != nil && n.Labels["isolation"] == domain.IsolationL1 {
		iso = domain.IsolationL1
	}
	bare := n.Isolation == "" && len(n.Labels) == 0 // only a name: keep what is set on the device
	labelsBytes, _ := json.Marshal(n.Labels)
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	_, err = tx.ExecContext(ctx,
		`INSERT INTO nodes(id, name, labels_json, isolation, auth_token_hash, status, last_seen_at, last_hub_event_seq, created_at)
		 VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT(name) DO UPDATE SET labels_json=IIF(?10, labels_json, excluded.labels_json), isolation=IIF(?10, isolation, excluded.isolation), status=excluded.status, last_seen_at=excluded.last_seen_at`,
		string(n.ID), n.Name, string(labelsBytes), iso, n.AuthTokenHash, string(n.Status),
		n.LastSeenAt.UTC().Format(time.RFC3339Nano), n.LastHubEventSeq, n.CreatedAt.UTC().Format(time.RFC3339Nano), bare,
	)
	if err != nil {
		return fmt.Errorf("upsert node: %w", err)
	}
	// Resolve canonical node ID in case name conflicted with an existing row.
	var canonicalID string
	if err := tx.QueryRowContext(ctx, `SELECT id FROM nodes WHERE name=?`, n.Name).Scan(&canonicalID); err != nil {
		return err
	}
	if err := setHarnesses(ctx, tx, canonicalID, n.Harnesses); err != nil {
		return err
	}
	return tx.Commit()
}

// UpdateNode writes what a connected device says about itself. The device may be
// removed or paired anew in the meantime. Then nothing is written and the result
// is sql.ErrNoRows, because writing it back would let the old key in again.
func (s *Store) UpdateNode(ctx context.Context, n domain.Node) error {
	labels, _ := json.Marshal(n.Labels)
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	res, err := tx.ExecContext(ctx,
		`UPDATE nodes SET labels_json=?, status=?, last_seen_at=? WHERE id=? AND auth_token_hash=?`,
		string(labels), string(n.Status), n.LastSeenAt.UTC().Format(time.RFC3339Nano), string(n.ID), n.AuthTokenHash)
	if err != nil {
		return err
	}
	if rows, err := res.RowsAffected(); err != nil {
		return err
	} else if rows == 0 {
		return sql.ErrNoRows
	}
	if err := setHarnesses(ctx, tx, string(n.ID), n.Harnesses); err != nil {
		return err
	}
	return tx.Commit()
}

// setHarnesses replaces the executors of a device. None means they are not known.
func setHarnesses(ctx context.Context, tx *sql.Tx, nodeID string, hs []domain.NodeHarness) error {
	if len(hs) == 0 {
		return nil
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM node_harnesses WHERE node_id=?`, nodeID); err != nil {
		return err
	}
	for _, h := range hs {
		capBytes, _ := json.Marshal(h.Capabilities)
		st := h.Status
		if st == "" {
			st = "ready"
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO node_harnesses(node_id, harness, version, capabilities_json, status) VALUES(?, ?, ?, ?, ?)`,
			nodeID, string(h.Harness), h.Version, string(capBytes), st,
		); err != nil {
			return err
		}
	}
	return nil
}

const nodeProgramKey = "node-program:"

// SetNodeProgram records which build a device runs. It is not a column, because
// a release that changes the schema can only be undone together with the data.
func (s *Store) SetNodeProgram(ctx context.Context, nodeID domain.NodeID, version, commit string) error {
	return s.SetSystemState(ctx, nodeProgramKey+string(nodeID), version+" "+commit)
}

const nodeSinceKey = "node-since:"
const nodeDetectedKey = "node-detected:"

// NodeSince is when the program of a device was started and when the computer
// was, as the device said when it came last. Either may be unknown.
type NodeSince struct {
	Resources domain.NodeResources `json:"resources,omitzero"`
	Program   time.Time            `json:"program,omitzero"`
	Computer  time.Time            `json:"computer,omitzero"`
	// Labels are those it was started with. It repeats them whenever it connects.
	Labels map[string]string `json:"labels,omitempty"`
}

func (s *Store) SetNodeSince(ctx context.Context, nodeID domain.NodeID, since NodeSince) error {
	raw, err := json.Marshal(since)
	if err != nil {
		return err
	}
	return s.SetSystemState(ctx, nodeSinceKey+string(nodeID), string(raw))
}

func (s *Store) GetNodeSince(ctx context.Context, nodeID domain.NodeID) (since NodeSince, err error) {
	raw, err := s.GetSystemState(ctx, nodeSinceKey+string(nodeID))
	if errors.Is(err, sql.ErrNoRows) {
		return since, nil
	}
	if err == nil {
		err = json.Unmarshal([]byte(raw), &since)
	}
	return since, err
}

// GetNodeDetected has the labels that a device found out by itself, as they were last
// put on it. One without a value is the owner's: he wrote another or took it away.
func (s *Store) GetNodeDetected(ctx context.Context, nodeID domain.NodeID) (labels map[string]string, err error) {
	raw, err := s.GetSystemState(ctx, nodeDetectedKey+string(nodeID))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err == nil {
		err = json.Unmarshal([]byte(raw), &labels)
	}
	return labels, err
}

func (s *Store) SetNodeDetected(ctx context.Context, nodeID domain.NodeID, labels map[string]string) error {
	raw, err := json.Marshal(labels)
	if err != nil {
		return err
	}
	return s.SetSystemState(ctx, nodeDetectedKey+string(nodeID), string(raw))
}

func (s *Store) SetNodeStatus(ctx context.Context, nodeID domain.NodeID, status domain.NodeStatus) error {
	_, err := s.writer.ExecContext(ctx,
		`UPDATE nodes SET status=?, last_seen_at=? WHERE id=?`,
		string(status), nowRFC3339(), string(nodeID),
	)
	return err
}

// NodeAckSeq is the last record of a device that was confirmed to it. It is read for
// every piece of an answer, so it leaves out all else that is known of the device.
func (s *Store) NodeAckSeq(ctx context.Context, nodeID domain.NodeID) (seq int64, err error) {
	err = s.reader.QueryRowContext(ctx, `SELECT last_hub_event_seq FROM nodes WHERE id=?`, string(nodeID)).Scan(&seq)
	return seq, err
}

func (s *Store) UpdateNodeAckSeq(ctx context.Context, nodeID domain.NodeID, seq int64) error {
	_, err := s.writer.ExecContext(ctx,
		`UPDATE nodes SET last_hub_event_seq=MAX(last_hub_event_seq, ?), last_seen_at=? WHERE id=?`,
		seq, nowRFC3339(), string(nodeID),
	)
	return err
}

// SetNodeAckSeq takes back what was confirmed to a device to the last record it still has.
func (s *Store) SetNodeAckSeq(ctx context.Context, nodeID domain.NodeID, seq int64) error {
	_, err := s.writer.ExecContext(ctx, `UPDATE nodes SET last_hub_event_seq=? WHERE id=?`, seq, string(nodeID))
	return err
}

func (s *Store) UpdateNodeAuthTokenHash(ctx context.Context, nodeID domain.NodeID, hash string) error {
	res, err := s.writer.ExecContext(ctx,
		`UPDATE nodes SET auth_token_hash=? WHERE id=?`,
		hash, string(nodeID),
	)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

func (s *Store) UpdateNodeMeta(ctx context.Context, nodeID domain.NodeID, name string, labels map[string]string) error {
	if name != "" && labels != nil {
		labelsBytes, _ := json.Marshal(labels)
		_, err := s.writer.ExecContext(ctx,
			`UPDATE nodes SET name=?, labels_json=? WHERE id=?`,
			name, string(labelsBytes), string(nodeID),
		)
		return err
	}
	if name != "" {
		_, err := s.writer.ExecContext(ctx, `UPDATE nodes SET name=? WHERE id=?`, name, string(nodeID))
		return err
	}
	if labels != nil {
		labelsBytes, _ := json.Marshal(labels)
		_, err := s.writer.ExecContext(ctx, `UPDATE nodes SET labels_json=? WHERE id=?`, string(labelsBytes), string(nodeID))
		return err
	}
	return nil
}

func (s *Store) DeleteNode(ctx context.Context, nodeID domain.NodeID) error {
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `DELETE FROM node_harnesses WHERE node_id=?`, string(nodeID)); err != nil {
		return err
	}
	for _, table := range []string{"device_sessions", "device_session_scans", "device_session_words"} {
		if _, err := tx.ExecContext(ctx, `DELETE FROM `+table+` WHERE node_id=?`, string(nodeID)); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM system_state WHERE key IN (?,?,?)`, nodeProgramKey+string(nodeID), nodeSinceKey+string(nodeID), nodeDetectedKey+string(nodeID)); err != nil {
		return err
	}
	res, err := tx.ExecContext(ctx, `DELETE FROM nodes WHERE id=?`, string(nodeID))
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return sql.ErrNoRows
	}
	return tx.Commit()
}

func (s *Store) GetNodeByName(ctx context.Context, name string) (domain.Node, error) {
	var id string
	err := s.reader.QueryRowContext(ctx, `SELECT id FROM nodes WHERE name=?`, name).Scan(&id)
	if err != nil {
		return domain.Node{}, err
	}
	return s.GetNode(ctx, domain.NodeID(id))
}

func (s *Store) GetNode(ctx context.Context, nodeID domain.NodeID) (domain.Node, error) {
	var n domain.Node
	var id, labelsJSON, iso, status, lastSeen, created, program string
	err := s.reader.QueryRowContext(ctx,
		`SELECT id, name, labels_json, isolation, auth_token_hash, status, last_seen_at, last_hub_event_seq, created_at,
		  COALESCE((SELECT value FROM system_state WHERE key=?||nodes.id), '') FROM nodes WHERE id=?`,
		nodeProgramKey, string(nodeID),
	).Scan(&id, &n.Name, &labelsJSON, &iso, &n.AuthTokenHash, &status, &lastSeen, &n.LastHubEventSeq, &created, &program)
	if err != nil {
		return n, err
	}
	n.ID = domain.NodeID(id)
	n.Isolation = normalizeIsolation(iso)
	n.Status = domain.NodeStatus(status)
	n.Version, n.Commit, _ = strings.Cut(program, " ")
	n.LastSeenAt = parseTime(lastSeen)
	n.CreatedAt = parseTime(created)
	_ = json.Unmarshal([]byte(labelsJSON), &n.Labels)

	rows, err := s.reader.QueryContext(ctx,
		`SELECT harness, version, capabilities_json, status FROM node_harnesses WHERE node_id=? ORDER BY harness`,
		id,
	)
	if err != nil && err != sql.ErrNoRows {
		return n, err
	}
	if rows != nil {
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var h domain.NodeHarness
			var hk, capJSON string
			if err := rows.Scan(&hk, &h.Version, &capJSON, &h.Status); err != nil {
				return n, err
			}
			h.NodeID = n.ID
			h.Harness = domain.HarnessKind(hk)
			h.Capabilities, h.Catalog = s.readCapabilities(id+"|"+hk, capJSON)
			n.Harnesses = append(n.Harnesses, h)
		}
		if err := rows.Err(); err != nil {
			return n, err
		}
	}
	return n, nil
}

// parsedCapabilities is what an executor told of itself: the text in the database, and what it says.
type parsedCapabilities struct {
	text         string
	capabilities map[string]any
	catalog      *domain.HarnessCatalog
}

// readCapabilities parses that text once for as long as the database has the same. It is
// tens of KB of models, and only changes when the device looks at them again. Comparing it
// is cheap, and whoever writes it need not know that it is kept. Only the map is the
// caller's own, what is in it is shared.
func (s *Store) readCapabilities(whose, text string) (map[string]any, *domain.HarnessCatalog) {
	kept, _ := s.parsed.Load(whose)
	it, known := kept.(parsedCapabilities)
	if !known || it.text != text {
		it = parsedCapabilities{text: text}
		_ = json.Unmarshal([]byte(text), &it.capabilities)
		var models struct {
			Catalog domain.HarnessCatalog `json:"catalog"`
		}
		_ = json.Unmarshal([]byte(text), &models)
		it.catalog = &models.Catalog
		s.parsed.Store(whose, it)
	}
	return maps.Clone(it.capabilities), it.catalog
}

func (s *Store) ListNodes(ctx context.Context) ([]domain.Node, error) {
	rows, err := s.reader.QueryContext(ctx, `SELECT id FROM nodes ORDER BY name ASC`)
	if err != nil {
		return nil, err
	}
	return loadByID(ctx, rows, s.GetNode)
}

// LastGiven tells when each device last got a session. It looks at the latest ones
// only: a device that is not among them has waited longer than any that is.
func (s *Store) LastGiven(ctx context.Context) (map[domain.NodeID]time.Time, error) {
	rows, err := s.reader.QueryContext(ctx, `SELECT node_id, max(created_at) FROM (SELECT node_id, created_at FROM sessions ORDER BY rowid DESC LIMIT 200) GROUP BY node_id`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	given := map[domain.NodeID]time.Time{}
	for rows.Next() {
		var id, at string
		if err := rows.Scan(&id, &at); err != nil {
			return nil, err
		}
		given[domain.NodeID(id)] = parseTime(at)
	}
	return given, rows.Err()
}

// Release the ID query before loading each record, even on a single connection.
func loadByID[ID ~string, T any](ctx context.Context, rows *sql.Rows, get func(context.Context, ID) (T, error)) ([]T, error) {
	var ids []ID
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			_ = rows.Close()
			return nil, err
		}
		ids = append(ids, ID(id))
	}
	_ = rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := make([]T, 0, len(ids))
	for _, id := range ids {
		n, err := get(ctx, id)
		if err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, nil
}

func (s *Store) UpsertWorkdir(ctx context.Context, w domain.Workdir) (domain.Workdir, error) {
	if w.ID == "" {
		w.ID = domain.WorkdirID(domain.NewID("wrk"))
	}
	if w.CreatedAt.IsZero() {
		w.CreatedAt = time.Now().UTC()
	}
	_, err := s.writer.ExecContext(ctx,
		`INSERT INTO workdirs(id, node_id, abs_path, git_root, vcs_type, label, created_at)
		 VALUES(?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT(node_id, abs_path) DO UPDATE SET git_root=excluded.git_root, vcs_type=excluded.vcs_type, label=excluded.label`,
		string(w.ID), string(w.NodeID), w.AbsPath, w.GitRoot, string(w.VCSType), w.Label, w.CreatedAt.UTC().Format(time.RFC3339Nano),
	)
	if err != nil {
		return w, err
	}
	var id string
	if err := s.reader.QueryRowContext(ctx,
		`SELECT id FROM workdirs WHERE node_id=? AND abs_path=?`, string(w.NodeID), w.AbsPath,
	).Scan(&id); err == nil {
		w.ID = domain.WorkdirID(id)
	}
	return w, nil
}

// ClaimAction persists intent before dispatch. An unknown outcome must not be retried.
func (s *Store) ClaimAction(ctx context.Context, key string) bool {
	res, err := s.writer.ExecContext(ctx, "INSERT OR IGNORE INTO system_state(key,value) VALUES(?, 'pending')", key)
	if err != nil {
		return false
	}
	n, err := res.RowsAffected()
	return err == nil && n == 1
}
