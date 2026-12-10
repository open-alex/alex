-- 011_agent_profiles.sql: Introduce AgentProfile (soul.md / MEMORY.md / role / defaults /
-- node & workspace affinity), link Threads and ChannelInstances to agent_id, and include
-- agent_id in ThreadSession continuation keys.

CREATE TABLE IF NOT EXISTS agent_profiles (
    id TEXT PRIMARY KEY,
    tenant_id TEXT NOT NULL REFERENCES tenants(id),
    space_id TEXT NOT NULL DEFAULT 'personal',
    owner_user_id TEXT NOT NULL REFERENCES users(id),
    name TEXT NOT NULL,
    role TEXT NOT NULL CHECK (role IN ('router', 'worker')),
    description TEXT NOT NULL DEFAULT '',
    default_harness TEXT NOT NULL DEFAULT '',
    default_model TEXT NOT NULL DEFAULT '',
    default_effort TEXT NOT NULL DEFAULT '',
    default_node_id TEXT NOT NULL DEFAULT '',
    default_workdir TEXT NOT NULL DEFAULT '',
    selector_json TEXT NOT NULL DEFAULT '{}',
    allowed_tools_json TEXT NOT NULL DEFAULT '[]',
    readonly_default INTEGER NOT NULL DEFAULT 0,
    enabled INTEGER NOT NULL DEFAULT 1,
    created_at INTEGER NOT NULL,
    updated_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_agent_profiles_scope
    ON agent_profiles(tenant_id, space_id, enabled, created_at ASC);

ALTER TABLE threads ADD COLUMN agent_id TEXT NOT NULL DEFAULT '';
ALTER TABLE channel_instances ADD COLUMN agent_id TEXT NOT NULL DEFAULT '';

-- Rebuild thread_sessions to include agent_id in the composite primary key while preserving existing rows.
CREATE TABLE thread_sessions_v2 (
    tenant_id TEXT NOT NULL REFERENCES tenants(id),
    thread_id TEXT NOT NULL REFERENCES threads(id) ON DELETE CASCADE,
    agent_id TEXT NOT NULL DEFAULT '',
    node_id TEXT NOT NULL,
    harness_instance_id TEXT NOT NULL,
    workdir_key TEXT NOT NULL DEFAULT '',
    native_session_id TEXT NOT NULL,
    updated_at INTEGER NOT NULL,
    PRIMARY KEY (tenant_id, thread_id, agent_id, node_id, harness_instance_id, workdir_key)
);

INSERT INTO thread_sessions_v2 (
    tenant_id, thread_id, agent_id, node_id, harness_instance_id, workdir_key, native_session_id, updated_at
)
SELECT
    tenant_id, thread_id, '', node_id, harness_instance_id, workdir_key, native_session_id, updated_at
FROM thread_sessions;

DROP TABLE thread_sessions;
ALTER TABLE thread_sessions_v2 RENAME TO thread_sessions;
