-- Wave 4.1 & 4.2: durable external MCP servers, durable one-time Vault secret grants,
-- timer retry/dead-letter tracking, and hot-path SQLite indexes.

-- 1. Timer retry & dead-letter tracking (prevents infinite 30s lease retry loops).
ALTER TABLE timers ADD COLUMN attempts INTEGER NOT NULL DEFAULT 0;
ALTER TABLE timers ADD COLUMN max_attempts INTEGER NOT NULL DEFAULT 5;
ALTER TABLE timers ADD COLUMN last_error TEXT NOT NULL DEFAULT '';
ALTER TABLE timers ADD COLUMN first_failed_at INTEGER;

-- 2. Persistent external MCP upstream server registrations (bearer credentials live encrypted in Vault).
CREATE TABLE IF NOT EXISTS external_mcp_servers (
    id TEXT PRIMARY KEY,
    tenant_id TEXT NOT NULL REFERENCES tenants(id),
    owner_user_id TEXT NOT NULL,
    name TEXT NOT NULL,
    policy_key TEXT NOT NULL,
    url TEXT NOT NULL DEFAULT '',
    command TEXT NOT NULL DEFAULT '',
    args_json TEXT NOT NULL DEFAULT '[]',
    bearer_secret_ref TEXT NOT NULL DEFAULT '',
    tools_sha256 TEXT NOT NULL DEFAULT '',
    external_safe INTEGER NOT NULL DEFAULT 0,
    created_at INTEGER NOT NULL,
    updated_at INTEGER NOT NULL,
    UNIQUE(tenant_id, name),
    UNIQUE(policy_key)
);

CREATE INDEX IF NOT EXISTS idx_external_mcp_servers_tenant
    ON external_mcp_servers(tenant_id, name);

-- 3. Persistent owner-approved one-time Vault secret grants (atomically reserved pre-send and consumed at-most-once).
CREATE TABLE IF NOT EXISTS approved_secret_grants (
    id TEXT PRIMARY KEY,
    tenant_id TEXT NOT NULL REFERENCES tenants(id),
    actor_user_id TEXT NOT NULL DEFAULT '',
    matter_id TEXT NOT NULL REFERENCES matters(id) ON DELETE CASCADE,
    space_id TEXT NOT NULL,
    secret_name TEXT NOT NULL,
    granted_by_gate_id TEXT NOT NULL,
    reserved_by_run_id TEXT NOT NULL DEFAULT '',
    consumed_by_run_id TEXT NOT NULL DEFAULT '',
    consumed_at INTEGER,
    created_at INTEGER NOT NULL,
    UNIQUE(tenant_id, granted_by_gate_id, space_id, secret_name)
);

CREATE INDEX IF NOT EXISTS idx_approved_secret_grants_pending
    ON approved_secret_grants(tenant_id, matter_id)
    WHERE consumed_at IS NULL AND reserved_by_run_id = '';

CREATE INDEX IF NOT EXISTS idx_approved_secret_grants_reserved
    ON approved_secret_grants(tenant_id, reserved_by_run_id)
    WHERE consumed_at IS NULL;

-- 4. Hot-path SQLite indexes eliminating full-table scans on runs, gates, matters, and ephemeral token GC.
-- Replace partial idx_runs_matter / idx_runs_thread with sort-covering non-partial indexes so
-- ListRunsByThread, ListRunsByMatter, ListRunsByMatters, and ListActiveRunsByThreads always
-- pick their selective index rather than falling back to idx_runs_tenant_created.
DROP INDEX IF EXISTS idx_runs_matter;
CREATE INDEX idx_runs_matter
    ON runs(tenant_id, matter_id, created_at, id);

DROP INDEX IF EXISTS idx_runs_thread;
CREATE INDEX idx_runs_thread
    ON runs(tenant_id, thread_id, created_at, id);

CREATE INDEX IF NOT EXISTS idx_runs_tenant_state
    ON runs(tenant_id, state, updated_at);

CREATE INDEX IF NOT EXISTS idx_runs_tenant_created
    ON runs(tenant_id, created_at, id);

CREATE INDEX IF NOT EXISTS idx_gates_matter_state
    ON gates(tenant_id, matter_id, state);

CREATE INDEX IF NOT EXISTS idx_matters_tenant_thread
    ON matters(tenant_id, thread_id);

CREATE INDEX IF NOT EXISTS idx_access_tokens_ephemeral_gc
    ON access_tokens(tenant_id, revoked_at, expires_at)
    WHERE name LIKE 'run-mcp:%';

-- Refresh sqlite_stat1 immediately after creating hot-path indexes so the query planner
-- uses real cardinality statistics from the first query onward.
ANALYZE;
