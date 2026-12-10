-- 012_event_governance.sql: Multi-source event admission classification (ambient vs actionable)
-- and deterministic sender-allowlist event rules to prevent indirect prompt injection.

ALTER TABLE events ADD COLUMN admission TEXT NOT NULL DEFAULT 'ambient' CHECK (admission IN ('ambient', 'actionable'));

CREATE TABLE IF NOT EXISTS event_admission_rules (
    id TEXT PRIMARY KEY,
    tenant_id TEXT NOT NULL REFERENCES tenants(id),
    space_id TEXT NOT NULL DEFAULT 'personal',
    owner_user_id TEXT NOT NULL REFERENCES users(id),
    name TEXT NOT NULL,
    source_pattern TEXT NOT NULL DEFAULT '*',
    kind_pattern TEXT NOT NULL DEFAULT '*',
    sender_allowlist_json TEXT NOT NULL DEFAULT '[]',
    admission TEXT NOT NULL CHECK (admission IN ('ambient', 'actionable')),
    action TEXT NOT NULL CHECK (action IN ('observe_only', 'route_thread', 'open_matter')),
    target_thread_id TEXT NOT NULL DEFAULT '',
    agent_id TEXT NOT NULL DEFAULT '',
    enabled INTEGER NOT NULL DEFAULT 1,
    priority INTEGER NOT NULL DEFAULT 100,
    created_at INTEGER NOT NULL,
    updated_at INTEGER NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_event_admission_rules_scope
    ON event_admission_rules(tenant_id, enabled, priority ASC, created_at ASC);
