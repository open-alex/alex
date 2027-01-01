package store

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/say"
)

const SchemaVersion = 6

const schemaSQL = `
CREATE TABLE IF NOT EXISTS system_state (
	key TEXT PRIMARY KEY,
	value TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS agents (
	id TEXT PRIMARY KEY,
	name TEXT NOT NULL UNIQUE,
	system_prompt TEXT NOT NULL DEFAULT '',
	default_persona_id TEXT NOT NULL DEFAULT '',
	default_model TEXT NOT NULL DEFAULT '',
	slot_cap INTEGER NOT NULL DEFAULT 2,
	created_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS personas (
	id TEXT PRIMARY KEY,
	agent_id TEXT NOT NULL,
	name TEXT NOT NULL,
	style_prompt TEXT NOT NULL DEFAULT '',
	tool_allow_json TEXT NOT NULL DEFAULT '[]',
	response_budget_tokens INTEGER NOT NULL DEFAULT 0,
	created_at TEXT NOT NULL,
	UNIQUE(agent_id, name)
);

CREATE TABLE IF NOT EXISTS nodes (
	id TEXT PRIMARY KEY,
	name TEXT NOT NULL UNIQUE,
	labels_json TEXT NOT NULL DEFAULT '{}',
	auth_token_hash TEXT NOT NULL,
	status TEXT NOT NULL DEFAULT 'offline',
	last_seen_at TEXT NOT NULL,
	last_hub_event_seq INTEGER NOT NULL DEFAULT 0,
	created_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS node_harnesses (
	node_id TEXT NOT NULL,
	harness TEXT NOT NULL,
	version TEXT NOT NULL DEFAULT '',
	capabilities_json TEXT NOT NULL DEFAULT '{}',
	status TEXT NOT NULL DEFAULT 'ready',
	PRIMARY KEY(node_id, harness),
	FOREIGN KEY(node_id) REFERENCES nodes(id) ON DELETE CASCADE
);

CREATE TABLE IF NOT EXISTS workdirs (
	id TEXT PRIMARY KEY,
	node_id TEXT NOT NULL,
	abs_path TEXT NOT NULL,
	git_root TEXT NOT NULL DEFAULT '',
	vcs_type TEXT NOT NULL DEFAULT 'none',
	label TEXT NOT NULL DEFAULT '',
	created_at TEXT NOT NULL,
	UNIQUE(node_id, abs_path)
);

CREATE TABLE IF NOT EXISTS chats (
	id TEXT PRIMARY KEY,
	channel TEXT NOT NULL,
	external_chat_id TEXT NOT NULL,
	agent_id TEXT NOT NULL,
	persona_id TEXT NOT NULL DEFAULT '',
	active_thread_id TEXT NOT NULL DEFAULT '',
	created_at TEXT NOT NULL,
	UNIQUE(channel, external_chat_id)
);

CREATE TABLE IF NOT EXISTS threads (
	id TEXT PRIMARY KEY,
	chat_id TEXT NOT NULL,
	agent_id TEXT NOT NULL,
	persona_id TEXT NOT NULL DEFAULT '',
	mission_id TEXT NOT NULL DEFAULT '',
	target_node_id TEXT NOT NULL DEFAULT '',
	workdir_id TEXT NOT NULL DEFAULT '',
	title TEXT NOT NULL DEFAULT '',
	status TEXT NOT NULL DEFAULT 'open',
	slot_state TEXT NOT NULL DEFAULT 'idle',
	queue_rank INTEGER NOT NULL DEFAULT 0,
	created_at TEXT NOT NULL,
	updated_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS sessions (
	id TEXT PRIMARY KEY,
	thread_id TEXT NOT NULL,
	node_id TEXT NOT NULL,
	harness TEXT NOT NULL,
	model TEXT NOT NULL DEFAULT '',
	effort TEXT NOT NULL DEFAULT '',
	permission_mode TEXT NOT NULL DEFAULT 'default',
	cwd TEXT NOT NULL DEFAULT '',
	worktree_path TEXT NOT NULL DEFAULT '',
	scope_roots_json TEXT NOT NULL DEFAULT '[]',
	status TEXT NOT NULL DEFAULT 'starting',
	cli_session_ref TEXT NOT NULL DEFAULT '',
	cli_resume_cmd TEXT NOT NULL DEFAULT '',
	prefix_hash TEXT NOT NULL DEFAULT '',
	tools_hash TEXT NOT NULL DEFAULT '',
	ledger_json TEXT NOT NULL DEFAULT '{}',
	created_at TEXT NOT NULL,
	updated_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS messages (
	id TEXT PRIMARY KEY,
	chat_id TEXT NOT NULL DEFAULT '',
	thread_id TEXT NOT NULL,
	session_id TEXT NOT NULL DEFAULT '',
	sender_type TEXT NOT NULL,
	sender_id TEXT NOT NULL DEFAULT '',
	direction TEXT NOT NULL,
	content TEXT NOT NULL,
	truncated INTEGER NOT NULL DEFAULT 0,
	transcript_ref TEXT NOT NULL DEFAULT '',
	token_estimate INTEGER NOT NULL DEFAULT 0,
	created_at TEXT NOT NULL
);

CREATE VIRTUAL TABLE IF NOT EXISTS messages_fts USING fts5(
	message_id UNINDEXED,
	thread_id UNINDEXED,
	content
);

CREATE TRIGGER IF NOT EXISTS messages_ai AFTER INSERT ON messages BEGIN
	INSERT INTO messages_fts(message_id, thread_id, content) VALUES (new.id, new.thread_id, new.content);
END;

CREATE TRIGGER IF NOT EXISTS messages_ad AFTER DELETE ON messages BEGIN
	DELETE FROM messages_fts WHERE message_id = old.id;
END;

CREATE TABLE IF NOT EXISTS missions (
	id TEXT PRIMARY KEY,
	agent_id TEXT NOT NULL,
	title TEXT NOT NULL,
	status TEXT NOT NULL DEFAULT 'active',
	current_revision_no INTEGER NOT NULL DEFAULT 0,
	current_revision_id TEXT NOT NULL DEFAULT '',
	ledger_json TEXT NOT NULL DEFAULT '{}',
	created_at TEXT NOT NULL,
	updated_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS projects (
 id TEXT PRIMARY KEY,
 name TEXT NOT NULL UNIQUE COLLATE NOCASE,
 description TEXT NOT NULL DEFAULT '',
 folders_json TEXT NOT NULL DEFAULT '[]'
);
CREATE TABLE IF NOT EXISTS project_repositories (
 project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
 repository_id TEXT NOT NULL,
 name TEXT NOT NULL,
 remote TEXT NOT NULL DEFAULT '',
 metadata_only INTEGER NOT NULL DEFAULT 0,
 reason TEXT NOT NULL DEFAULT '',
 alias TEXT NOT NULL COLLATE NOCASE,
 is_primary INTEGER NOT NULL DEFAULT 0,
 PRIMARY KEY(project_id,repository_id),
 UNIQUE(project_id,alias)
);
CREATE UNIQUE INDEX IF NOT EXISTS project_one_primary ON project_repositories(project_id) WHERE is_primary=1;
CREATE INDEX IF NOT EXISTS project_repo_reverse ON project_repositories(repository_id);
CREATE TABLE IF NOT EXISTS mission_workspace (
 mission_id TEXT PRIMARY KEY REFERENCES missions(id),
 project_id TEXT REFERENCES projects(id),
 revision INTEGER NOT NULL DEFAULT 0,
 checked_json TEXT NOT NULL DEFAULT '[]'
);
CREATE INDEX IF NOT EXISTS idx_mission_workspace_project ON mission_workspace(project_id);

CREATE TRIGGER IF NOT EXISTS missions_no_delete BEFORE DELETE ON missions BEGIN
	SELECT RAISE(ABORT, 'missions cannot be deleted (append revision instead)');
END;

CREATE TABLE IF NOT EXISTS mission_revisions (
	id TEXT PRIMARY KEY,
	mission_id TEXT NOT NULL,
	revision_no INTEGER NOT NULL,
	goal TEXT NOT NULL,
	constraints_json TEXT NOT NULL DEFAULT '[]',
	milestones_json TEXT NOT NULL DEFAULT '[]',
	author_id TEXT NOT NULL DEFAULT '',
	reason TEXT NOT NULL DEFAULT '',
	created_at TEXT NOT NULL,
	UNIQUE(mission_id, revision_no),
	FOREIGN KEY(mission_id) REFERENCES missions(id)
);

CREATE TRIGGER IF NOT EXISTS mission_revisions_no_delete BEFORE DELETE ON mission_revisions BEGIN
	SELECT RAISE(ABORT, 'mission_revisions are immutable and cannot be deleted');
END;

CREATE TRIGGER IF NOT EXISTS mission_revisions_no_update BEFORE UPDATE ON mission_revisions BEGIN
	SELECT RAISE(ABORT, 'mission_revisions are immutable and cannot be updated');
END;

CREATE TABLE IF NOT EXISTS tasks (
	id TEXT PRIMARY KEY,
	mission_id TEXT NOT NULL,
	parent_task_id TEXT NOT NULL DEFAULT '',
	thread_id TEXT NOT NULL DEFAULT '',
	title TEXT NOT NULL,
	acceptance_criteria TEXT NOT NULL DEFAULT '',
	status TEXT NOT NULL DEFAULT 'pending',
	owner_node_id TEXT NOT NULL DEFAULT '',
	report_summary TEXT NOT NULL DEFAULT '',
	transcript_ref TEXT NOT NULL DEFAULT '',
	created_at TEXT NOT NULL,
	updated_at TEXT NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_tasks_mission_status ON tasks(mission_id, status);

CREATE TABLE IF NOT EXISTS approvals (
	id TEXT PRIMARY KEY,
	session_id TEXT NOT NULL,
	thread_id TEXT NOT NULL,
	node_id TEXT NOT NULL,
	kind TEXT NOT NULL,
	payload_json TEXT NOT NULL DEFAULT '{}',
	status TEXT NOT NULL DEFAULT 'pending',
	resolver TEXT NOT NULL DEFAULT '',
	expires_at TEXT NOT NULL,
	created_at TEXT NOT NULL,
	resolved_at TEXT
);

CREATE TABLE IF NOT EXISTS triggers (
	id TEXT PRIMARY KEY,
	agent_id TEXT NOT NULL,
	mission_id TEXT NOT NULL DEFAULT '',
	kind TEXT NOT NULL,
	schedule_expr TEXT NOT NULL,
	coalesce_key TEXT NOT NULL DEFAULT '',
	enabled INTEGER NOT NULL DEFAULT 1,
	paused_by_restore INTEGER NOT NULL DEFAULT 0,
	next_run_at TEXT NOT NULL,
	last_run_at TEXT
);

CREATE TABLE IF NOT EXISTS outbox (
	id TEXT PRIMARY KEY,
	channel TEXT NOT NULL,
	chat_id TEXT NOT NULL,
	thread_id TEXT NOT NULL DEFAULT '',
	idempotency_key TEXT NOT NULL UNIQUE,
	payload_json TEXT NOT NULL DEFAULT '{}',
	status TEXT NOT NULL DEFAULT 'pending',
	retry_count INTEGER NOT NULL DEFAULT 0,
	created_at TEXT NOT NULL,
	updated_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS usage_events (
	id TEXT PRIMARY KEY,
	session_id TEXT NOT NULL,
	thread_id TEXT NOT NULL,
	mission_id TEXT NOT NULL DEFAULT '',
	node_id TEXT NOT NULL,
	harness TEXT NOT NULL,
	model TEXT NOT NULL,
	input_tokens INTEGER NOT NULL DEFAULT 0,
	cached_input_tokens INTEGER NOT NULL DEFAULT 0,
	cache_write_tokens INTEGER NOT NULL DEFAULT 0,
	output_tokens INTEGER NOT NULL DEFAULT 0,
	cost_usd REAL NOT NULL DEFAULT 0,
	prefix_reused INTEGER NOT NULL DEFAULT 0,
	context_tokens INTEGER NOT NULL DEFAULT 0,
	context_window INTEGER NOT NULL DEFAULT 0,
	created_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS vault_secrets (
	name TEXT PRIMARY KEY,
	scope TEXT NOT NULL DEFAULT 'global',
	ciphertext BLOB NOT NULL,
	nonce BLOB NOT NULL,
	updated_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS routes (
	id TEXT PRIMARY KEY,
	at TEXT NOT NULL,
	channel TEXT NOT NULL,
	message_key TEXT NOT NULL,
	decided_by TEXT NOT NULL,
	choice TEXT NOT NULL DEFAULT '',
	sure REAL NOT NULL DEFAULT 0,
	ms INTEGER NOT NULL DEFAULT 0,
	skipped TEXT NOT NULL DEFAULT '',
	thread_id TEXT NOT NULL DEFAULT '',
	picked TEXT NOT NULL DEFAULT '',
	moved_to TEXT NOT NULL DEFAULT '',
	waiting TEXT NOT NULL DEFAULT ''
);

CREATE TABLE IF NOT EXISTS topic_moves (
	change TEXT NOT NULL,
	at TEXT NOT NULL,
	thread_id TEXT NOT NULL,
	from_topic TEXT NOT NULL,
	from_by TEXT NOT NULL,
	to_topic TEXT NOT NULL,
	to_by TEXT NOT NULL,
	sure REAL NOT NULL DEFAULT 0,
	among TEXT NOT NULL DEFAULT '',
	undone_at TEXT NOT NULL DEFAULT '',
	PRIMARY KEY (change, thread_id)
);

CREATE TABLE IF NOT EXISTS topic_notes (
 message_id TEXT PRIMARY KEY REFERENCES messages(id) ON DELETE CASCADE,
 thread_id TEXT NOT NULL,
 revision TEXT NOT NULL,
 kind TEXT NOT NULL,
 reason TEXT NOT NULL DEFAULT '',
 premise TEXT NOT NULL DEFAULT '',
 active INTEGER NOT NULL DEFAULT 1,
 changed_by TEXT NOT NULL DEFAULT '',
 changed_at TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_topic_notes_thread ON topic_notes(thread_id);

CREATE TABLE IF NOT EXISTS topic_reviews (
	thread_id TEXT PRIMARY KEY,
	answer_id TEXT NOT NULL,
	attempts INTEGER NOT NULL,
	proposed TEXT NOT NULL DEFAULT '',
	applied TEXT NOT NULL DEFAULT '',
	dismissed INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS idx_topic_moves_thread ON topic_moves(thread_id);

CREATE INDEX IF NOT EXISTS idx_routes_message ON routes(message_key);
CREATE INDEX IF NOT EXISTS idx_threads_chat ON threads(chat_id, updated_at DESC);
CREATE INDEX IF NOT EXISTS idx_sessions_thread ON sessions(thread_id, updated_at DESC);
CREATE INDEX IF NOT EXISTS idx_messages_thread ON messages(thread_id, created_at ASC);
CREATE INDEX IF NOT EXISTS idx_outbox_waiting ON outbox(created_at) WHERE status='pending';
CREATE INDEX IF NOT EXISTS idx_approvals_status ON approvals(status, expires_at);
DROP INDEX IF EXISTS idx_usage_session;
CREATE INDEX IF NOT EXISTS idx_usage_in_session ON usage_events(session_id);
CREATE INDEX IF NOT EXISTS idx_usage_in_thread ON usage_events(thread_id);
CREATE INDEX IF NOT EXISTS idx_usage_created ON usage_events(created_at, prefix_reused);
`

// usageBaseline has every running total carry the total it went on from, for turnUsage
// to take off. The database does it itself, so that rows an older program writes after
// a step back are right too. The total to go on from is the latest one that is not
// larger, since a larger one may hold what the saved conversation has lost again, see
// TestEachTurnCountsOnce. An absent Claude cost is no total at all. An explicit
// zero, however, is a new baseline that later totals cannot reach behind.
const (
	usageBaseline = `ALTER TABLE usage_events ADD COLUMN was_input INTEGER NOT NULL DEFAULT 0;
ALTER TABLE usage_events ADD COLUMN was_cached INTEGER NOT NULL DEFAULT 0;
ALTER TABLE usage_events ADD COLUMN was_output INTEGER NOT NULL DEFAULT 0;
ALTER TABLE usage_events ADD COLUMN was_cost REAL NOT NULL DEFAULT 0;
ALTER TABLE usage_events ADD COLUMN restarted INTEGER NOT NULL DEFAULT 0;
` + noteLastTotal
	usageTrigger = `DROP TRIGGER IF EXISTS usage_events_baseline;
CREATE TRIGGER usage_events_baseline AFTER INSERT ON usage_events BEGIN
UPDATE usage_events SET cost_reported=1 WHERE id=NEW.id AND NEW.cost_usd>0 AND NEW.cost_usd<=1.7976931348623157e308 AND NEW.cost_reported=0;
` + noteLastTotal + ` AND usage_events.id=NEW.id;
END;`
	noteLastTotal = `UPDATE usage_events SET was_cost=IFNULL(p.cost_usd,0),was_input=IIF(p.harness='agy',p.input_tokens,0),
  was_cached=IIF(p.harness='agy',p.cached_input_tokens,0),was_output=IIF(p.harness='agy',p.output_tokens,0),restarted=x.last IS NOT x.base
FROM (SELECT e.id,
    (SELECT b.rowid ` + earlierTotals + ` ORDER BY b.rowid DESC LIMIT 1) AS last,
    (SELECT b.rowid ` + earlierTotals + ` AND b.cost_usd<=e.cost_usd AND (e.harness='cc' OR
        b.input_tokens<=e.input_tokens AND b.cached_input_tokens<=e.cached_input_tokens AND b.output_tokens<=e.output_tokens)
      ORDER BY b.rowid DESC LIMIT 1) AS base
  FROM usage_events e WHERE e.session_id NOT IN ('','classifier','thread-title') AND e.harness IN ('cc','agy') AND IIF(e.harness='cc',e.cost_reported,e.input_tokens+e.output_tokens)>0) x
  LEFT JOIN usage_events p ON p.rowid=x.base
WHERE usage_events.id=x.id`
	earlierTotals = `FROM usage_events b WHERE b.session_id=e.session_id AND b.harness=e.harness AND b.cost_scope=e.cost_scope AND b.rowid<e.rowid AND IIF(b.harness='cc',b.cost_reported,b.input_tokens+b.output_tokens)>0`
)

// Install the new trigger atomically with its columns. A database that already
// has per-turn deltas only needs the reporting flag, not a replay of its ledger.
func (s *Store) migrateUsage(ctx context.Context) error {
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	var costs, scope, baseline bool
	if err := tx.QueryRowContext(ctx, `SELECT max(name='cost_reported'),max(name='cost_scope'),max(name='restarted')
FROM pragma_table_info('usage_events')`).Scan(&costs, &scope, &baseline); err != nil {
		return err
	}
	if !costs {
		// Old writers used zero both for missing prices and for free requests.
		if _, err := tx.ExecContext(ctx, `ALTER TABLE usage_events ADD COLUMN cost_reported INTEGER NOT NULL DEFAULT 0 CHECK(cost_reported IN (0,1));
UPDATE usage_events SET cost_reported=1 WHERE cost_usd>0 AND cost_usd<=1.7976931348623157e308`); err != nil {
			return err
		}
	}
	if !scope {
		if _, err := tx.ExecContext(ctx, `ALTER TABLE usage_events ADD COLUMN cost_scope TEXT NOT NULL DEFAULT ''`); err != nil {
			return err
		}
	}
	if !baseline {
		if _, err := tx.ExecContext(ctx, usageBaseline); err != nil {
			return err
		}
	}
	if !costs || !scope || !baseline {
		if _, err := tx.ExecContext(ctx, usageTrigger); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func newerSchemaError(version int) error {
	return say.Errorf("数据库是第 %d 版，这个程序只认识到第 %d 版，没有改动它。请换用新版程序", version, SchemaVersion)
}

func checkSchemaVersion(ctx context.Context, db *sql.DB) error {
	var version int
	if err := db.QueryRowContext(ctx, "SELECT value FROM system_state WHERE key='schema_version'").Scan(&version); err != nil {
		return fmt.Errorf("not a Hub database: %w", err)
	}
	if version < 1 {
		return fmt.Errorf("unsupported database schema %d", version)
	}
	if version > SchemaVersion {
		return newerSchemaError(version)
	}
	return nil
}

func (s *Store) migrate(ctx context.Context) error {
	var existing int
	if err := s.writer.QueryRowContext(ctx, "SELECT count(*) FROM sqlite_master WHERE type='table' AND name='system_state'").Scan(&existing); err != nil {
		return err
	}
	if existing != 0 {
		var version int
		err := s.writer.QueryRowContext(ctx, "SELECT value FROM system_state WHERE key='schema_version'").Scan(&version)
		if err != nil && err != sql.ErrNoRows {
			return err
		}
		if version > SchemaVersion {
			return newerSchemaError(version)
		}
	}
	if _, err := s.writer.ExecContext(ctx, schemaSQL); err != nil {
		return fmt.Errorf("apply schema: %w", err)
	}
	// Ensure hub_instance_id exists (used by CLI & Nodes to detect DB restore/re-init).
	if _, err := s.writer.ExecContext(ctx,
		`INSERT OR IGNORE INTO system_state(key, value) VALUES ('hub_instance_id', ?), ('schema_version', '2'), ('restore_flag', '0')`,
		domain.NewID("hub"),
	); err != nil {
		return fmt.Errorf("seed system_state: %w", err)
	}

	// Idempotent additive v2 migrations so existing v0.1 databases upgrade cleanly in place.
	migrations := []struct {
		table string
		col   string
		ddl   string
	}{
		// Whose idea a conversation was, see Origin. Of the older ones only those
		// of a scheduled task are certain.
		{"threads", "begun_by", `ALTER TABLE threads ADD COLUMN begun_by TEXT NOT NULL DEFAULT '';
UPDATE threads SET begun_by='schedule' WHERE chat_id IN (SELECT id FROM chats WHERE channel='trigger')`},
		{"threads", "came_from", `ALTER TABLE threads ADD COLUMN came_from TEXT NOT NULL DEFAULT ''`},
		{"routes", "quoted", `ALTER TABLE routes ADD COLUMN quoted TEXT NOT NULL DEFAULT ''`},
		{"routes", "classification", `ALTER TABLE routes ADD COLUMN classification TEXT NOT NULL DEFAULT ''`},
		{"routes", "permission", `ALTER TABLE routes ADD COLUMN permission TEXT NOT NULL DEFAULT ''`},
		{"projects", "policy_json", `ALTER TABLE projects ADD COLUMN policy_json TEXT NOT NULL DEFAULT ''`},
		{"projects", "handin_json", `ALTER TABLE projects ADD COLUMN handin_json TEXT NOT NULL DEFAULT ''`},
		{"mission_workspace", "control_json", `ALTER TABLE mission_workspace ADD COLUMN control_json TEXT NOT NULL DEFAULT ''`},
		// Where a goal is to be done that was written down in a directory, if its project does not say so.
		{"mission_workspace", "node_id", `ALTER TABLE mission_workspace ADD COLUMN node_id TEXT NOT NULL DEFAULT ''`},
		{"mission_workspace", "cwd", `ALTER TABLE mission_workspace ADD COLUMN cwd TEXT NOT NULL DEFAULT ''`},
		{"sessions", "tier", `ALTER TABLE sessions ADD COLUMN tier TEXT NOT NULL DEFAULT ''`},
		{"sessions", "handoff_from_session_id", `ALTER TABLE sessions ADD COLUMN handoff_from_session_id TEXT NOT NULL DEFAULT ''`},
		{"messages", "external_msg_id", `ALTER TABLE messages ADD COLUMN external_msg_id TEXT NOT NULL DEFAULT ''`},
		{"messages", "recalled", `ALTER TABLE messages ADD COLUMN recalled INTEGER NOT NULL DEFAULT 0`},
		{"messages", "replaced_by", `ALTER TABLE messages ADD COLUMN replaced_by TEXT NOT NULL DEFAULT ''`}, // see ReplaceFrom
		{"messages", "unfinished", `ALTER TABLE messages ADD COLUMN unfinished INTEGER NOT NULL DEFAULT 0`},
		// NULL means an older writer, before ordinary messages explicitly wrote ''.
		{"messages", "error_class", `ALTER TABLE messages ADD COLUMN error_class TEXT`},
		{"messages", "error_instruction", `ALTER TABLE messages ADD COLUMN error_instruction TEXT NOT NULL DEFAULT ''`},
		{"messages", "error_command", `ALTER TABLE messages ADD COLUMN error_command TEXT NOT NULL DEFAULT ''`},
		{"usage_events", "context_tokens", `ALTER TABLE usage_events ADD COLUMN context_tokens INTEGER NOT NULL DEFAULT 0`},
		{"usage_events", "context_window", `ALTER TABLE usage_events ADD COLUMN context_window INTEGER NOT NULL DEFAULT 0`},
		{"usage_events", "command_id", `ALTER TABLE usage_events ADD COLUMN command_id TEXT NOT NULL DEFAULT ''`}, // the turn that reported it
		{"triggers", "name", `ALTER TABLE triggers ADD COLUMN name TEXT NOT NULL DEFAULT ''`},
		{"triggers", "prompt", `ALTER TABLE triggers ADD COLUMN prompt TEXT NOT NULL DEFAULT ''`},
		{"triggers", "tier", `ALTER TABLE triggers ADD COLUMN tier TEXT NOT NULL DEFAULT ''`},
		{"triggers", "target_node", `ALTER TABLE triggers ADD COLUMN target_node TEXT NOT NULL DEFAULT ''`},
		{"triggers", "mode", `ALTER TABLE triggers ADD COLUMN mode TEXT NOT NULL DEFAULT 'new_session'`},
		{"triggers", "event_topic", `ALTER TABLE triggers ADD COLUMN event_topic TEXT NOT NULL DEFAULT ''`},
		{"triggers", "last_error", `ALTER TABLE triggers ADD COLUMN last_error TEXT NOT NULL DEFAULT ''`},
		{"triggers", "run_count", `ALTER TABLE triggers ADD COLUMN run_count INTEGER NOT NULL DEFAULT 0`},
		{"triggers", "coalesced_count", `ALTER TABLE triggers ADD COLUMN coalesced_count INTEGER NOT NULL DEFAULT 0`},
		{"triggers", "project_id", `ALTER TABLE triggers ADD COLUMN project_id TEXT NOT NULL DEFAULT ''`},
		{"triggers", "report", `ALTER TABLE triggers ADD COLUMN report TEXT NOT NULL DEFAULT ''`},
		{"triggers", "action", `ALTER TABLE triggers ADD COLUMN action TEXT NOT NULL DEFAULT ''`},
		{"triggers", "news_only", `ALTER TABLE triggers ADD COLUMN news_only INTEGER NOT NULL DEFAULT 0`},
		{"triggers", "asked_in", `ALTER TABLE triggers ADD COLUMN asked_in TEXT NOT NULL DEFAULT ''`},
		{"threads", "unread", `ALTER TABLE threads ADD COLUMN unread INTEGER NOT NULL DEFAULT 0`},
		// Until then a task that failed was tried on forever. What it got wrong up to
		// here must not turn it off now.
		{"triggers", "state_json", `ALTER TABLE triggers ADD COLUMN state_json TEXT NOT NULL DEFAULT '';
UPDATE triggers SET state_json=json_object('counted',(SELECT max(m.rowid) FROM chats c JOIN messages m ON m.chat_id=c.id WHERE c.channel='trigger' AND c.external_chat_id='trigger:'||triggers.id))
 WHERE EXISTS (SELECT 1 FROM chats c JOIN messages m ON m.chat_id=c.id WHERE c.channel='trigger' AND c.external_chat_id='trigger:'||triggers.id)`},
		// Nobody noted what a device had heard before. Only what a session still
		// waits for goes out once more: its answers since it last asked.
		{"approvals", "heard_at", `ALTER TABLE approvals ADD COLUMN heard_at TEXT NOT NULL DEFAULT '';
UPDATE approvals SET heard_at=resolved_at WHERE resolved_at IS NOT NULL AND NOT (
 EXISTS (SELECT 1 FROM sessions s WHERE s.id=approvals.session_id AND s.status='waiting_approval')
 AND resolved_at>=(SELECT max(n.created_at) FROM approvals n WHERE n.session_id=approvals.session_id))`},
		{"threads", "archived_at", `ALTER TABLE threads ADD COLUMN archived_at TEXT NOT NULL DEFAULT ''`},
		{"threads", "topic_id", `ALTER TABLE threads ADD COLUMN topic_id TEXT NOT NULL DEFAULT '';
CREATE INDEX idx_threads_topic ON threads(topic_id)`},
		{"threads", "topic_by", `ALTER TABLE threads ADD COLUMN topic_by TEXT NOT NULL DEFAULT ''`},
		{"threads", "pinned_at", `ALTER TABLE threads ADD COLUMN pinned_at TEXT NOT NULL DEFAULT ''`},
		{"threads", "project_id", `ALTER TABLE threads ADD COLUMN project_id TEXT NOT NULL DEFAULT ''`},
		{"threads", "forked_at", `ALTER TABLE threads ADD COLUMN forked_at TEXT NOT NULL DEFAULT ''`}, // see Origin
		{"threads", "project_by", `ALTER TABLE threads ADD COLUMN project_by TEXT NOT NULL DEFAULT ''`},
		// Nobody chose the project of such a goal, see CreateMissionAt. Of the older ones it
		// is those put off in a conversation that had been in no directory by then.
		{"mission_workspace", "by_default", `ALTER TABLE mission_workspace ADD COLUMN by_default INTEGER NOT NULL DEFAULT 0;
UPDATE mission_workspace SET by_default=1
 WHERE project_id IN (SELECT id FROM projects WHERE iif(json_valid(policy_json),json_extract(policy_json,'$.default'),0))
 AND iif(json_valid(control_json),json_extract(control_json,'$.put_off'),0)
 AND EXISTS (SELECT 1 FROM missions m JOIN threads t ON t.mission_id=m.id JOIN sessions s ON s.thread_id=t.id
  WHERE m.id=mission_workspace.mission_id AND s.created_at<m.created_at)
 AND NOT EXISTS (SELECT 1 FROM missions m JOIN threads t ON t.mission_id=m.id JOIN sessions s ON s.thread_id=t.id
  WHERE m.id=mission_workspace.mission_id AND s.created_at<m.created_at AND s.cwd NOT IN ('','.'))`},
	}
	for _, m := range migrations {
		if err := s.ensureColumn(ctx, m.table, m.col, m.ddl); err != nil {
			return fmt.Errorf("migrate %s.%s: %w", m.table, m.col, err)
		}
	}
	if err := s.migrateUsage(ctx); err != nil {
		return fmt.Errorf("migrate usage_events: %w", err)
	}
	// What the owner put away comes back by itself when somebody speaks in it, when
	// work starts there or when it needs him, whichever way that is written down.
	// A schedule that does its work is no reason.
	if _, err := s.writer.ExecContext(ctx, `CREATE INDEX IF NOT EXISTS idx_threads_goal_archive ON threads(mission_id,archived_at);
CREATE TRIGGER IF NOT EXISTS threads_back_on_words AFTER INSERT ON messages WHEN NEW.sender_type='user' AND NEW.sender_id<>'trigger' BEGIN
 UPDATE threads SET archived_at='' WHERE id=NEW.thread_id AND archived_at<>'';
END;
CREATE TRIGGER IF NOT EXISTS threads_back_on_question AFTER INSERT ON approvals WHEN NEW.status='pending' BEGIN
 UPDATE threads SET archived_at='' WHERE id=NEW.thread_id AND archived_at<>'';
END;
CREATE TRIGGER IF NOT EXISTS threads_back_on_work AFTER UPDATE OF status ON threads
WHEN NEW.archived_at<>'' AND NEW.status<>OLD.status AND (NEW.status IN ('waiting_approval','failed','paused_quota','outcome_unknown')
 OR NEW.status IN ('queued','starting','running') AND NOT EXISTS (SELECT 1 FROM chats WHERE id=NEW.chat_id AND channel='trigger')) BEGIN
 UPDATE threads SET archived_at='' WHERE id=NEW.id;
END`); err != nil {
		return fmt.Errorf("watch over archived threads: %w", err)
	}
	if _, err := s.writer.ExecContext(ctx,
		`CREATE TABLE IF NOT EXISTS pairing_tokens (
			token_hash TEXT PRIMARY KEY,
			bootstrap_token_hash TEXT UNIQUE,
			node_name TEXT NOT NULL DEFAULT '',
			node_id_hint TEXT NOT NULL DEFAULT '',
			expires_at TEXT NOT NULL,
			consumed_at TEXT NOT NULL DEFAULT '',
			consumed_node_id TEXT NOT NULL DEFAULT '',
			created_at TEXT NOT NULL
		)`,
	); err != nil {
		return fmt.Errorf("create pairing_tokens: %w", err)
	}
	if err := s.ensureColumn(ctx, "pairing_tokens", "replaces", `ALTER TABLE pairing_tokens ADD COLUMN replaces TEXT NOT NULL DEFAULT ''`); err != nil {
		return fmt.Errorf("migrate pairing_tokens.replaces: %w", err)
	}
	if _, err := s.writer.ExecContext(ctx,
		`CREATE INDEX IF NOT EXISTS idx_messages_ext_id ON messages(external_msg_id) WHERE external_msg_id != ''`,
	); err != nil {
		return fmt.Errorf("create idx_messages_ext_id: %w", err)
	}
	if _, err := s.writer.ExecContext(ctx, `CREATE INDEX IF NOT EXISTS idx_messages_patrol ON messages(rtrim(created_at,'Z'))
 WHERE sender_type='system' AND direction='outbound' AND recalled=0 AND error_class IS NOT ''`); err != nil {
		return fmt.Errorf("create idx_messages_patrol: %w", err)
	}
	if _, err := s.writer.ExecContext(ctx,
		`INSERT OR REPLACE INTO system_state(key, value) VALUES ('schema_version', '3')`,
	); err != nil {
		return fmt.Errorf("bump schema_version: %w", err)
	}
	if _, err := s.writer.ExecContext(ctx, `CREATE TRIGGER IF NOT EXISTS topic_notes_recall AFTER UPDATE OF recalled ON messages WHEN new.recalled=1 BEGIN
 UPDATE topic_notes SET changed_by='',changed_at='' WHERE changed_by=new.id;
 DELETE FROM topic_notes WHERE message_id=new.id;
END;`); err != nil {
		return fmt.Errorf("topic note recall: %w", err)
	}
	if err := s.migrateV4(ctx); err != nil {
		return err
	}
	if err := s.migrateV5(ctx); err != nil {
		return err
	}
	if err := s.migrateV6(ctx); err != nil {
		return err
	}
	if err := s.migrateDrafts(ctx); err != nil {
		return err
	}
	if err := s.dropIfEmpty(ctx, "owner_bindings"); err != nil {
		return fmt.Errorf("drop owner_bindings: %w", err)
	}
	// Bound manual profile previews to web messages in this workspace.
	// New messages require an explicit marker from the verified owner connector.
	if _, err := s.writer.ExecContext(ctx, `INSERT OR IGNORE INTO system_state(key,value) SELECT 'profile-message-boundary',coalesce(max(rowid),0) FROM messages`); err != nil {
		return err
	}
	if err := s.migrateProfiles(ctx); err != nil {
		return err
	}
	if err := s.migratePersonal(ctx); err != nil {
		return err
	}
	if err := s.migrateGroups(ctx); err != nil {
		return err
	}
	if err := s.migrateDeviceSessions(ctx); err != nil {
		return err
	}
	if err := s.migrateChoices(ctx); err != nil {
		return err
	}
	if err := s.migrateProducts(ctx); err != nil {
		return err
	}
	if err := s.migratePlans(ctx); err != nil {
		return err
	}
	if err := s.migrateResults(ctx); err != nil {
		return err
	}
	if err := s.migrateDesk(ctx); err != nil {
		return err
	}
	if err := s.settleTopics(ctx); err != nil {
		return fmt.Errorf("sort conversations by topic: %w", err)
	}
	if err := s.migrateInstructions(ctx); err != nil {
		return err
	}
	if err := s.migrateCompletions(ctx); err != nil {
		return err
	}
	if err := s.migrateLearning(ctx); err != nil {
		return err
	}
	return s.migrateTimeline(ctx)
}

// migrateV6 adds additive multimedia attachments metadata on messages.
func (s *Store) migrateV6(ctx context.Context) error {
	if err := s.ensureColumn(ctx, "messages", "attachments_json",
		`ALTER TABLE messages ADD COLUMN attachments_json TEXT NOT NULL DEFAULT '[]'`); err != nil {
		return fmt.Errorf("migrate v6 messages.attachments_json: %w", err)
	}
	if _, err := s.writer.ExecContext(ctx,
		`INSERT OR REPLACE INTO system_state(key, value) VALUES ('schema_version', '6')`,
	); err != nil {
		return fmt.Errorf("bump schema_version v6: %w", err)
	}
	return nil
}

// dropIfEmpty removes a table no code uses any more. One with rows in it stays.
func (s *Store) dropIfEmpty(ctx context.Context, table string) error {
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	var stays bool
	if err := tx.QueryRowContext(ctx, `SELECT count(*)=0 FROM sqlite_master WHERE type='table' AND name=?`, table).Scan(&stays); err != nil || stays {
		return err
	}
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM `+table+`)`).Scan(&stays); err != nil || stays {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DROP TABLE `+table); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) ensureColumn(ctx context.Context, table, col, ddl string) error {
	rows, err := s.reader.QueryContext(ctx, `PRAGMA table_info(`+table+`)`)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var cid int
		var name, ctype string
		var notnull int
		var dflt any
		var pk int
		if err := rows.Scan(&cid, &name, &ctype, &notnull, &dflt, &pk); err != nil {
			return err
		}
		if name == col {
			return nil
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	// All of it or nothing: the column is what says that it was done.
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, ddl); err != nil {
		return err
	}
	return tx.Commit()
}
