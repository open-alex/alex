-- The database of the program at a31cf6e1, as its "alex hub init" left it. The rows are made up.
CREATE TABLE agents (
	id TEXT PRIMARY KEY,
	name TEXT NOT NULL UNIQUE,
	system_prompt TEXT NOT NULL DEFAULT '',
	default_persona_id TEXT NOT NULL DEFAULT '',
	default_model TEXT NOT NULL DEFAULT '',
	slot_cap INTEGER NOT NULL DEFAULT 2,
	created_at TEXT NOT NULL
);
CREATE TABLE approvals (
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
, heard_at TEXT NOT NULL DEFAULT '');
CREATE TABLE assets (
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
CREATE TABLE chats (
	id TEXT PRIMARY KEY,
	channel TEXT NOT NULL,
	external_chat_id TEXT NOT NULL,
	agent_id TEXT NOT NULL,
	persona_id TEXT NOT NULL DEFAULT '',
	active_thread_id TEXT NOT NULL DEFAULT '',
	created_at TEXT NOT NULL, trust_domain TEXT NOT NULL DEFAULT 'owner', persona_tools_json TEXT NOT NULL DEFAULT '[]',
	UNIQUE(channel, external_chat_id)
);
CREATE TABLE consumed_grants (
	approval_id TEXT PRIMARY KEY,
	consumed_at TEXT NOT NULL
);
CREATE TABLE instructions(
   id TEXT PRIMARY KEY, source TEXT NOT NULL, mission_id TEXT NOT NULL DEFAULT '',
   item TEXT NOT NULL CHECK(json_valid(item)),
   session_id TEXT GENERATED ALWAYS AS (coalesce(json_extract(item,'$.session_id'),'')) VIRTUAL,
   node_id TEXT GENERATED ALWAYS AS (coalesce(json_extract(item,'$.node_id'),'')) VIRTUAL,
   status TEXT GENERATED ALWAYS AS (json_extract(item,'$.status')) VIRTUAL,
   delivery TEXT NOT NULL DEFAULT '', queue_json TEXT NOT NULL DEFAULT '',
   exclusive_key TEXT NOT NULL DEFAULT '', reversible INTEGER NOT NULL DEFAULT 0,
   prior_id TEXT NOT NULL DEFAULT '', coalesce_key TEXT NOT NULL DEFAULT '',
   updated_at TEXT NOT NULL
 , project_id TEXT NOT NULL DEFAULT '');
CREATE TABLE knowledge_items (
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
CREATE TABLE messages (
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
, external_msg_id TEXT NOT NULL DEFAULT '', recalled INTEGER NOT NULL DEFAULT 0, attachments_json TEXT NOT NULL DEFAULT '[]');
CREATE VIRTUAL TABLE messages_fts USING fts5(
	message_id UNINDEXED,
	thread_id UNINDEXED,
	content
);
CREATE TABLE mission_revisions (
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
CREATE TABLE mission_workspace (
 mission_id TEXT PRIMARY KEY REFERENCES missions(id),
 project_id TEXT REFERENCES projects(id),
 revision INTEGER NOT NULL DEFAULT 0,
 checked_json TEXT NOT NULL DEFAULT '[]'
, control_json TEXT NOT NULL DEFAULT '');
CREATE TABLE missions (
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
CREATE TABLE node_harnesses (
	node_id TEXT NOT NULL,
	harness TEXT NOT NULL,
	version TEXT NOT NULL DEFAULT '',
	capabilities_json TEXT NOT NULL DEFAULT '{}',
	status TEXT NOT NULL DEFAULT 'ready',
	PRIMARY KEY(node_id, harness),
	FOREIGN KEY(node_id) REFERENCES nodes(id) ON DELETE CASCADE
);
CREATE TABLE nodes (
	id TEXT PRIMARY KEY,
	name TEXT NOT NULL UNIQUE,
	labels_json TEXT NOT NULL DEFAULT '{}',
	auth_token_hash TEXT NOT NULL,
	status TEXT NOT NULL DEFAULT 'offline',
	last_seen_at TEXT NOT NULL,
	last_hub_event_seq INTEGER NOT NULL DEFAULT 0,
	created_at TEXT NOT NULL
, isolation TEXT NOT NULL DEFAULT 'L0');
CREATE TABLE outbox (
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
CREATE TABLE owner_bindings (
	id TEXT PRIMARY KEY,
	owner_id TEXT NOT NULL,
	channel TEXT NOT NULL,
	account_ref TEXT NOT NULL,
	is_verified INTEGER NOT NULL DEFAULT 0,
	created_at TEXT NOT NULL,
	UNIQUE(channel, account_ref)
);
CREATE TABLE pairing_tokens (
			token_hash TEXT PRIMARY KEY,
			bootstrap_token_hash TEXT UNIQUE,
			node_name TEXT NOT NULL DEFAULT '',
			node_id_hint TEXT NOT NULL DEFAULT '',
			expires_at TEXT NOT NULL,
			consumed_at TEXT NOT NULL DEFAULT '',
			consumed_node_id TEXT NOT NULL DEFAULT '',
			created_at TEXT NOT NULL
		);
CREATE TABLE personas (
	id TEXT PRIMARY KEY,
	agent_id TEXT NOT NULL,
	name TEXT NOT NULL,
	style_prompt TEXT NOT NULL DEFAULT '',
	tool_allow_json TEXT NOT NULL DEFAULT '[]',
	response_budget_tokens INTEGER NOT NULL DEFAULT 0,
	created_at TEXT NOT NULL,
	UNIQUE(agent_id, name)
);
CREATE TABLE project_repositories (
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
CREATE TABLE projects (
 id TEXT PRIMARY KEY,
 name TEXT NOT NULL UNIQUE COLLATE NOCASE,
 description TEXT NOT NULL DEFAULT '',
 folders_json TEXT NOT NULL DEFAULT '[]'
, policy_json TEXT NOT NULL DEFAULT '');
CREATE TABLE routes (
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
, quoted TEXT NOT NULL DEFAULT '');
CREATE TABLE sessions (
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
, tier TEXT NOT NULL DEFAULT '', handoff_from_session_id TEXT NOT NULL DEFAULT '');
CREATE TABLE system_state (
	key TEXT PRIMARY KEY,
	value TEXT NOT NULL
);
CREATE TABLE tasks (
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
CREATE TABLE threads (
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
CREATE TABLE tool_runs (
	id TEXT PRIMARY KEY,
	session_id TEXT NOT NULL,
	thread_id TEXT NOT NULL,
	message_id TEXT NOT NULL DEFAULT '',
	kind TEXT NOT NULL DEFAULT 'mcp',
	tool TEXT NOT NULL,
	target TEXT NOT NULL DEFAULT '',
	input_preview TEXT NOT NULL DEFAULT '',
	output_preview TEXT NOT NULL DEFAULT '',
	status TEXT NOT NULL DEFAULT 'running',
	duration_ms INTEGER NOT NULL DEFAULT 0,
	started_at TEXT NOT NULL,
	completed_at TEXT NOT NULL DEFAULT ''
, progress_before TEXT);
CREATE TABLE trigger_runs(
   key TEXT PRIMARY KEY, trigger_id TEXT NOT NULL, session_id TEXT NOT NULL DEFAULT '',
   state TEXT NOT NULL, trailing TEXT NOT NULL DEFAULT ''
 );
CREATE TABLE triggers (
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
, name TEXT NOT NULL DEFAULT '', prompt TEXT NOT NULL DEFAULT '', tier TEXT NOT NULL DEFAULT '', target_node TEXT NOT NULL DEFAULT '', mode TEXT NOT NULL DEFAULT 'new_session', event_topic TEXT NOT NULL DEFAULT '', last_error TEXT NOT NULL DEFAULT '', run_count INTEGER NOT NULL DEFAULT 0, coalesced_count INTEGER NOT NULL DEFAULT 0);
CREATE TABLE usage_events (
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
	created_at TEXT NOT NULL
);
CREATE TABLE vault_secrets (
	name TEXT PRIMARY KEY,
	scope TEXT NOT NULL DEFAULT 'global',
	ciphertext BLOB NOT NULL,
	nonce BLOB NOT NULL,
	updated_at TEXT NOT NULL
);
CREATE TABLE workdirs (
	id TEXT PRIMARY KEY,
	node_id TEXT NOT NULL,
	abs_path TEXT NOT NULL,
	git_root TEXT NOT NULL DEFAULT '',
	vcs_type TEXT NOT NULL DEFAULT 'none',
	label TEXT NOT NULL DEFAULT '',
	created_at TEXT NOT NULL,
	UNIQUE(node_id, abs_path)
);
CREATE INDEX idx_approvals_status ON approvals(status, expires_at);
CREATE INDEX idx_assets_session ON assets(session_id, created_at);
CREATE INDEX idx_instruction_mission ON instructions(mission_id,source,status);
CREATE INDEX idx_instruction_node ON instructions(node_id,delivery);
CREATE UNIQUE INDEX idx_instruction_resume ON instructions(prior_id) WHERE prior_id<>'';
CREATE INDEX idx_instruction_session ON instructions(session_id,delivery);
CREATE INDEX idx_knowledge_agent_vis ON knowledge_items(agent_id, status, visibility_rank);
CREATE INDEX idx_messages_ext_id ON messages(external_msg_id) WHERE external_msg_id != '';
CREATE INDEX idx_messages_thread ON messages(thread_id, created_at ASC);
CREATE INDEX idx_mission_workspace_project ON mission_workspace(project_id);
CREATE INDEX idx_routes_message ON routes(message_key);
CREATE INDEX idx_sessions_thread ON sessions(thread_id, updated_at DESC);
CREATE INDEX idx_tasks_mission_status ON tasks(mission_id, status);
CREATE INDEX idx_threads_chat ON threads(chat_id, updated_at DESC);
CREATE INDEX idx_tool_runs_session ON tool_runs(session_id, started_at);
CREATE INDEX idx_tool_runs_thread ON tool_runs(thread_id, started_at);
CREATE INDEX idx_usage_session ON usage_events(session_id, created_at);
CREATE UNIQUE INDEX project_one_primary ON project_repositories(project_id) WHERE is_primary=1;
CREATE INDEX project_repo_reverse ON project_repositories(repository_id);
CREATE TRIGGER messages_ad AFTER DELETE ON messages BEGIN
	DELETE FROM messages_fts WHERE message_id = old.id;
END;
CREATE TRIGGER messages_ai AFTER INSERT ON messages BEGIN
	INSERT INTO messages_fts(message_id, thread_id, content) VALUES (new.id, new.thread_id, new.content);
END;
CREATE TRIGGER mission_revisions_no_delete BEFORE DELETE ON mission_revisions BEGIN
	SELECT RAISE(ABORT, 'mission_revisions are immutable and cannot be deleted');
END;
CREATE TRIGGER mission_revisions_no_update BEFORE UPDATE ON mission_revisions BEGIN
	SELECT RAISE(ABORT, 'mission_revisions are immutable and cannot be updated');
END;
CREATE TRIGGER missions_no_delete BEFORE DELETE ON missions BEGIN
	SELECT RAISE(ABORT, 'missions cannot be deleted (append revision instead)');
END;
INSERT INTO system_state(key,value) VALUES('hub_instance_id','hub_old');
INSERT INTO system_state(key,value) VALUES('instructions_migrated','1');
INSERT INTO system_state(key,value) VALUES('profile-message-boundary','0');
INSERT INTO system_state(key,value) VALUES('restore_flag','0');
INSERT INTO system_state(key,value) VALUES('schema_version','6');
