-- 001_init.sql: Alex Hub initial schema (SQLite WAL + FTS5).
-- Multi-tenant/multi-user columns (tenant_id, owner_user_id, actor_user_id) are
-- mandatory from M0 while single-tenant mode defaults to ('default', 'owner').

CREATE TABLE IF NOT EXISTS tenants (
    id TEXT PRIMARY KEY,
    name TEXT NOT NULL,
    created_at INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS users (
    id TEXT PRIMARY KEY,
    tenant_id TEXT NOT NULL REFERENCES tenants(id),
    username TEXT NOT NULL,
    role TEXT NOT NULL,
    created_at INTEGER NOT NULL,
    UNIQUE(tenant_id, username)
);

CREATE TABLE IF NOT EXISTS spaces (
    id TEXT NOT NULL,
    tenant_id TEXT NOT NULL REFERENCES tenants(id),
    owner_user_id TEXT NOT NULL REFERENCES users(id),
    name TEXT NOT NULL,
    default_requires_json TEXT NOT NULL DEFAULT '{}',
    created_at INTEGER NOT NULL,
    updated_at INTEGER NOT NULL,
    PRIMARY KEY (tenant_id, id)
);

CREATE TABLE IF NOT EXISTS projects (
    id TEXT PRIMARY KEY,
    tenant_id TEXT NOT NULL REFERENCES tenants(id),
    space_id TEXT NOT NULL,
    owner_user_id TEXT NOT NULL REFERENCES users(id),
    title TEXT NOT NULL,
    description TEXT NOT NULL DEFAULT '',
    brain_path TEXT NOT NULL DEFAULT '',
    created_at INTEGER NOT NULL,
    updated_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_projects_scope ON projects(tenant_id, space_id);

CREATE TABLE IF NOT EXISTS matters (
    id TEXT PRIMARY KEY,
    tenant_id TEXT NOT NULL REFERENCES tenants(id),
    space_id TEXT NOT NULL,
    project_id TEXT NOT NULL DEFAULT '',
    parent_matter_id TEXT NOT NULL DEFAULT '',
    owner_user_id TEXT NOT NULL REFERENCES users(id),
    kind TEXT NOT NULL,
    mode TEXT NOT NULL,
    state TEXT NOT NULL,
    title TEXT NOT NULL,
    dedup_key TEXT NOT NULL DEFAULT '',
    context_pack_json TEXT NOT NULL DEFAULT '{}',
    max_budget_usd REAL NOT NULL DEFAULT 0,
    spent_usd REAL NOT NULL DEFAULT 0,
    created_at INTEGER NOT NULL,
    updated_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_matters_scope_state ON matters(tenant_id, space_id, state, created_at DESC, id DESC);
CREATE INDEX IF NOT EXISTS idx_matters_dedup ON matters(tenant_id, dedup_key) WHERE dedup_key <> '';

CREATE TABLE IF NOT EXISTS steps (
    id TEXT PRIMARY KEY,
    tenant_id TEXT NOT NULL REFERENCES tenants(id),
    matter_id TEXT NOT NULL REFERENCES matters(id) ON DELETE CASCADE,
    name TEXT NOT NULL,
    state TEXT NOT NULL,
    capability_profile TEXT NOT NULL DEFAULT '',
    node_selector_json TEXT NOT NULL DEFAULT '{}',
    depends_on_json TEXT NOT NULL DEFAULT '[]',
    max_handoffs INTEGER NOT NULL DEFAULT 2,
    handoff_count INTEGER NOT NULL DEFAULT 0,
    max_auto_fix_rounds INTEGER NOT NULL DEFAULT 2,
    auto_fix_count INTEGER NOT NULL DEFAULT 0,
    created_at INTEGER NOT NULL,
    updated_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_steps_matter ON steps(tenant_id, matter_id, created_at ASC);

CREATE TABLE IF NOT EXISTS runs (
    id TEXT PRIMARY KEY,
    tenant_id TEXT NOT NULL REFERENCES tenants(id),
    matter_id TEXT NOT NULL REFERENCES matters(id) ON DELETE CASCADE,
    step_id TEXT NOT NULL REFERENCES steps(id) ON DELETE CASCADE,
    node_id TEXT NOT NULL DEFAULT '',
    harness_instance_id TEXT NOT NULL DEFAULT '',
    state TEXT NOT NULL,
    parked_session_id TEXT NOT NULL DEFAULT '',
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
    updated_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_runs_matter ON runs(tenant_id, matter_id, created_at ASC);
CREATE INDEX IF NOT EXISTS idx_runs_node_state ON runs(tenant_id, node_id, state);
-- Hard cross-FSM invariant: at most one active run per step at any time.
CREATE UNIQUE INDEX IF NOT EXISTS idx_runs_one_active_per_step ON runs(step_id)
    WHERE state IN ('queued', 'dispatching', 'running', 'awaiting_approval', 'cancelling', 'outcome_unknown');

CREATE TABLE IF NOT EXISTS gates (
    id TEXT PRIMARY KEY,
    tenant_id TEXT NOT NULL REFERENCES tenants(id),
    space_id TEXT NOT NULL,
    matter_id TEXT NOT NULL DEFAULT '',
    step_id TEXT NOT NULL DEFAULT '',
    run_id TEXT NOT NULL DEFAULT '',
    owner_user_id TEXT NOT NULL REFERENCES users(id),
    kind TEXT NOT NULL,
    priority TEXT NOT NULL,
    state TEXT NOT NULL,
    title TEXT NOT NULL,
    summary TEXT NOT NULL,
    evidence_refs_json TEXT NOT NULL DEFAULT '[]',
    options_json TEXT NOT NULL DEFAULT '[]',
    idempotency_key TEXT NOT NULL UNIQUE,
    chosen_option TEXT NOT NULL DEFAULT '',
    decision_note TEXT NOT NULL DEFAULT '',
    actor_user_id TEXT NOT NULL DEFAULT '',
    expires_at INTEGER,
    resolved_at INTEGER,
    created_at INTEGER NOT NULL,
    updated_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_gates_open ON gates(tenant_id, state, priority, created_at DESC);

CREATE TABLE IF NOT EXISTS nodes (
    id TEXT PRIMARY KEY,
    tenant_id TEXT NOT NULL REFERENCES tenants(id),
    owner_user_id TEXT NOT NULL REFERENCES users(id),
    shared_scope TEXT NOT NULL,
    name TEXT NOT NULL,
    state TEXT NOT NULL,
    labels_json TEXT NOT NULL DEFAULT '{}',
    harness_instances_json TEXT NOT NULL DEFAULT '[]',
    capacity_slots INTEGER NOT NULL DEFAULT 1,
    active_slots INTEGER NOT NULL DEFAULT 0,
    cpu_usage REAL NOT NULL DEFAULT 0,
    mem_free_bytes INTEGER NOT NULL DEFAULT 0,
    disk_free_bytes INTEGER NOT NULL DEFAULT 0,
    protocol_version INTEGER NOT NULL DEFAULT 1,
    last_heartbeat_at INTEGER,
    created_at INTEGER NOT NULL,
    updated_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_nodes_tenant_state ON nodes(tenant_id, state);

CREATE TABLE IF NOT EXISTS harness_health (
    tenant_id TEXT NOT NULL REFERENCES tenants(id),
    node_id TEXT NOT NULL,
    harness_instance_id TEXT NOT NULL,
    quota_pool TEXT NOT NULL DEFAULT '',
    state TEXT NOT NULL,
    cooldown_until INTEGER,
    last_reason TEXT NOT NULL DEFAULT '',
    updated_at INTEGER NOT NULL,
    PRIMARY KEY (tenant_id, node_id, harness_instance_id)
);

CREATE TABLE IF NOT EXISTS events (
    id TEXT PRIMARY KEY,
    tenant_id TEXT NOT NULL REFERENCES tenants(id),
    space_id TEXT NOT NULL,
    visibility TEXT NOT NULL,
    source TEXT NOT NULL,
    identity TEXT NOT NULL,
    kind TEXT NOT NULL,
    actor_user_id TEXT NOT NULL DEFAULT '',
    matter_id TEXT NOT NULL DEFAULT '',
    step_id TEXT NOT NULL DEFAULT '',
    run_id TEXT NOT NULL DEFAULT '',
    node_id TEXT NOT NULL DEFAULT '',
    gate_id TEXT NOT NULL DEFAULT '',
    trace_id TEXT NOT NULL DEFAULT '',
    dedup_key TEXT NOT NULL DEFAULT '',
    summary TEXT NOT NULL,
    payload_json TEXT NOT NULL DEFAULT '{}',
    occurred_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_events_timeline ON events(tenant_id, matter_id, occurred_at ASC, id ASC);
CREATE INDEX IF NOT EXISTS idx_events_run ON events(tenant_id, run_id, occurred_at ASC, id ASC);
CREATE INDEX IF NOT EXISTS idx_events_visibility ON events(tenant_id, space_id, visibility, occurred_at DESC);

CREATE VIRTUAL TABLE IF NOT EXISTS events_fts USING fts5(
    event_id UNINDEXED,
    tenant_id UNINDEXED,
    body
);

CREATE TRIGGER IF NOT EXISTS trg_events_ai AFTER INSERT ON events BEGIN
    INSERT INTO events_fts(event_id, tenant_id, body)
    VALUES (new.id, new.tenant_id, new.summary || ' ' || new.payload_json);
END;

CREATE TABLE IF NOT EXISTS outbox (
    id TEXT PRIMARY KEY,
    tenant_id TEXT NOT NULL REFERENCES tenants(id),
    topic TEXT NOT NULL,
    state TEXT NOT NULL,
    payload_json TEXT NOT NULL DEFAULT '{}',
    idempotency_key TEXT NOT NULL UNIQUE,
    trace_id TEXT NOT NULL DEFAULT '',
    run_at INTEGER NOT NULL,
    leased_until INTEGER,
    attempts INTEGER NOT NULL DEFAULT 0,
    max_attempts INTEGER NOT NULL DEFAULT 5,
    last_error TEXT NOT NULL DEFAULT '',
    created_at INTEGER NOT NULL,
    updated_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_outbox_due ON outbox(state, run_at ASC);

CREATE TABLE IF NOT EXISTS timers (
    id TEXT PRIMARY KEY,
    tenant_id TEXT NOT NULL REFERENCES tenants(id),
    kind TEXT NOT NULL,
    state TEXT NOT NULL,
    key TEXT NOT NULL,
    cancel_on_key TEXT NOT NULL DEFAULT '',
    payload_json TEXT NOT NULL DEFAULT '{}',
    trace_id TEXT NOT NULL DEFAULT '',
    fire_at INTEGER NOT NULL,
    leased_until INTEGER,
    created_at INTEGER NOT NULL,
    updated_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_timers_due ON timers(state, fire_at ASC);
CREATE INDEX IF NOT EXISTS idx_timers_cancel ON timers(tenant_id, cancel_on_key, state) WHERE cancel_on_key <> '';

CREATE TABLE IF NOT EXISTS access_tokens (
    id TEXT PRIMARY KEY,
    tenant_id TEXT NOT NULL REFERENCES tenants(id),
    user_id TEXT NOT NULL REFERENCES users(id),
    name TEXT NOT NULL,
    token_hash TEXT NOT NULL UNIQUE,
    scopes_json TEXT NOT NULL DEFAULT '["*"]',
    expires_at INTEGER,
    revoked_at INTEGER,
    created_at INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS sessions (
    id TEXT PRIMARY KEY,
    tenant_id TEXT NOT NULL REFERENCES tenants(id),
    user_id TEXT NOT NULL REFERENCES users(id),
    session_hash TEXT NOT NULL UNIQUE,
    csrf_token TEXT NOT NULL,
    expires_at INTEGER NOT NULL,
    revoked_at INTEGER,
    created_at INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS pairing_tokens (
    id TEXT PRIMARY KEY,
    tenant_id TEXT NOT NULL REFERENCES tenants(id),
    user_id TEXT NOT NULL REFERENCES users(id),
    token_hash TEXT NOT NULL UNIQUE,
    node_name TEXT NOT NULL,
    expires_at INTEGER NOT NULL,
    consumed_at INTEGER,
    created_at INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS node_credentials (
    id TEXT PRIMARY KEY,
    tenant_id TEXT NOT NULL REFERENCES tenants(id),
    node_id TEXT NOT NULL,
    public_key BLOB,
    token_hash TEXT NOT NULL UNIQUE,
    revoked_at INTEGER,
    created_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_node_creds_node ON node_credentials(node_id);
