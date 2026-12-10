-- 009_thread_matter_model.sql: Separate conversational Threads/Turns/ThreadSessions and
-- Hub-owned channel routing (channel_bindings / channel_message_refs) from tracked Matters/Steps.
-- Clean break migration: resets pre-release runs/steps/matters while preserving tenants, users,
-- spaces, projects, nodes, harness_health, auth tokens/sessions, pairing/node credentials, and channels.

CREATE TABLE IF NOT EXISTS threads (
    id TEXT PRIMARY KEY,
    tenant_id TEXT NOT NULL REFERENCES tenants(id),
    space_id TEXT NOT NULL,
    owner_user_id TEXT NOT NULL REFERENCES users(id),
    kind TEXT NOT NULL CHECK (kind IN ('main', 'topic', 'matter')),
    state TEXT NOT NULL CHECK (state IN ('open', 'archived')),
    title TEXT NOT NULL DEFAULT '',
    title_locked INTEGER NOT NULL DEFAULT 0,
    source_channel TEXT NOT NULL DEFAULT 'web',
    source_actor TEXT NOT NULL DEFAULT '',
    last_turn_at INTEGER,
    created_at INTEGER NOT NULL,
    updated_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_threads_scope ON threads(tenant_id, space_id, state, COALESCE(last_turn_at, created_at) DESC, id DESC);
CREATE UNIQUE INDEX IF NOT EXISTS idx_threads_one_main_per_space ON threads(tenant_id, space_id) WHERE kind = 'main';

CREATE TABLE IF NOT EXISTS turns (
    id TEXT PRIMARY KEY,
    tenant_id TEXT NOT NULL REFERENCES tenants(id),
    thread_id TEXT NOT NULL REFERENCES threads(id) ON DELETE CASCADE,
    seq INTEGER NOT NULL,
    source_channel TEXT NOT NULL DEFAULT 'web',
    source_actor TEXT NOT NULL DEFAULT '',
    source_message_id TEXT NOT NULL DEFAULT '',
    origin TEXT NOT NULL DEFAULT 'web',
    user_text TEXT NOT NULL,
    assistant_text TEXT NOT NULL DEFAULT '',
    active_run_id TEXT NOT NULL DEFAULT '',
    status TEXT NOT NULL CHECK (status IN ('running', 'succeeded', 'failed', 'canceled')),
    created_at INTEGER NOT NULL,
    completed_at INTEGER,
    updated_at INTEGER NOT NULL,
    UNIQUE(thread_id, seq)
);
CREATE INDEX IF NOT EXISTS idx_turns_thread_seq ON turns(tenant_id, thread_id, seq ASC);

CREATE TABLE IF NOT EXISTS thread_sessions (
    tenant_id TEXT NOT NULL REFERENCES tenants(id),
    thread_id TEXT NOT NULL REFERENCES threads(id) ON DELETE CASCADE,
    node_id TEXT NOT NULL,
    harness_instance_id TEXT NOT NULL,
    workdir_key TEXT NOT NULL DEFAULT '',
    native_session_id TEXT NOT NULL,
    updated_at INTEGER NOT NULL,
    PRIMARY KEY (tenant_id, thread_id, node_id, harness_instance_id, workdir_key)
);

CREATE TABLE IF NOT EXISTS channel_bindings (
    tenant_id TEXT NOT NULL REFERENCES tenants(id),
    channel TEXT NOT NULL,
    session_key TEXT NOT NULL,
    chat_id TEXT NOT NULL DEFAULT '',
    thread_key TEXT NOT NULL DEFAULT '',
    chat_type TEXT NOT NULL DEFAULT '',
    active_thread_id TEXT NOT NULL REFERENCES threads(id) ON DELETE CASCADE,
    prefs_json TEXT NOT NULL DEFAULT '{}',
    updated_at INTEGER NOT NULL,
    PRIMARY KEY (tenant_id, channel, session_key)
);
CREATE INDEX IF NOT EXISTS idx_channel_bindings_thread ON channel_bindings(tenant_id, active_thread_id);

CREATE TABLE IF NOT EXISTS channel_message_refs (
    tenant_id TEXT NOT NULL REFERENCES tenants(id),
    channel TEXT NOT NULL,
    external_message_id TEXT NOT NULL,
    thread_id TEXT NOT NULL REFERENCES threads(id) ON DELETE CASCADE,
    turn_id TEXT NOT NULL DEFAULT '',
    created_at INTEGER NOT NULL,
    PRIMARY KEY (tenant_id, channel, external_message_id)
);
CREATE INDEX IF NOT EXISTS idx_channel_message_refs_created ON channel_message_refs(created_at ASC);

DELETE FROM merge_queue;
DELETE FROM runs;
DELETE FROM steps;
DELETE FROM matters;

ALTER TABLE matters ADD COLUMN thread_id TEXT NOT NULL DEFAULT '';
ALTER TABLE matters ADD COLUMN origin_thread_id TEXT NOT NULL DEFAULT '';
ALTER TABLE matters ADD COLUMN origin_turn_id TEXT NOT NULL DEFAULT '';
CREATE UNIQUE INDEX IF NOT EXISTS idx_matters_thread ON matters(thread_id) WHERE thread_id <> '';

ALTER TABLE gates ADD COLUMN thread_id TEXT NOT NULL DEFAULT '';
CREATE INDEX IF NOT EXISTS idx_gates_thread ON gates(tenant_id, thread_id) WHERE thread_id <> '';

ALTER TABLE events ADD COLUMN thread_id TEXT NOT NULL DEFAULT '';
CREATE INDEX IF NOT EXISTS idx_events_thread ON events(tenant_id, thread_id, occurred_at ASC) WHERE thread_id <> '';

DROP TABLE runs;
CREATE TABLE runs (
    id TEXT PRIMARY KEY,
    tenant_id TEXT NOT NULL REFERENCES tenants(id),
    matter_id TEXT REFERENCES matters(id) ON DELETE CASCADE,
    step_id TEXT REFERENCES steps(id) ON DELETE CASCADE,
    thread_id TEXT REFERENCES threads(id) ON DELETE CASCADE,
    turn_id TEXT REFERENCES turns(id) ON DELETE CASCADE,
    node_id TEXT NOT NULL DEFAULT '',
    harness_instance_id TEXT NOT NULL DEFAULT '',
    model TEXT NOT NULL DEFAULT '',
    reasoning_effort TEXT NOT NULL DEFAULT '',
    state TEXT NOT NULL,
    parked_session_id TEXT NOT NULL DEFAULT '',
    workdir TEXT NOT NULL DEFAULT '',
    repo_dir TEXT NOT NULL DEFAULT '',
    base_ref TEXT NOT NULL DEFAULT '',
    worktree_path TEXT NOT NULL DEFAULT '',
    last_checkpoint_ref TEXT NOT NULL DEFAULT '',
    readonly INTEGER NOT NULL DEFAULT 0,
    fallback_harnesses_json TEXT NOT NULL DEFAULT '[]',
    last_acked_seq INTEGER NOT NULL DEFAULT 0,
    trace_id TEXT NOT NULL DEFAULT '',
    prompt TEXT NOT NULL DEFAULT '',
    summary TEXT NOT NULL DEFAULT '',
    error_code TEXT NOT NULL DEFAULT '',
    error_message TEXT NOT NULL DEFAULT '',
    tokens_in INTEGER NOT NULL DEFAULT 0,
    tokens_out INTEGER NOT NULL DEFAULT 0,
    cost_usd REAL NOT NULL DEFAULT 0,
    started_at INTEGER,
    finished_at INTEGER,
    created_at INTEGER NOT NULL,
    updated_at INTEGER NOT NULL,
    CHECK ((turn_id IS NOT NULL AND thread_id IS NOT NULL AND step_id IS NULL) OR (step_id IS NOT NULL AND matter_id IS NOT NULL AND turn_id IS NULL))
);
CREATE INDEX idx_runs_matter ON runs(tenant_id, matter_id, created_at ASC) WHERE matter_id IS NOT NULL;
CREATE INDEX idx_runs_thread ON runs(tenant_id, thread_id, created_at ASC) WHERE thread_id IS NOT NULL;
CREATE INDEX idx_runs_node_state ON runs(tenant_id, node_id, state);
CREATE UNIQUE INDEX idx_runs_one_active_per_step ON runs(step_id)
    WHERE step_id IS NOT NULL AND state IN ('queued', 'dispatching', 'running', 'awaiting_approval', 'cancelling', 'outcome_unknown');
CREATE UNIQUE INDEX idx_runs_one_active_per_turn ON runs(turn_id)
    WHERE turn_id IS NOT NULL AND state IN ('queued', 'dispatching', 'running', 'awaiting_approval', 'cancelling', 'outcome_unknown');
