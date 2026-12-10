-- 008_channel_instances.sql
-- Vendor-agnostic multi-instance channel plugin configurations (built-in managed or remote external).
-- Sensitive credentials (e.g. app_secret, hub_token) are encrypted in Vault under the reserved
-- "_system_channels" space and never stored in plaintext inside config_json.

CREATE TABLE IF NOT EXISTS channel_instances (
    id TEXT PRIMARY KEY,
    tenant_id TEXT NOT NULL REFERENCES tenants(id),
    owner_user_id TEXT NOT NULL REFERENCES users(id),
    plugin_id TEXT NOT NULL,
    instance_key TEXT NOT NULL,
    display_name TEXT NOT NULL,
    mode TEXT NOT NULL DEFAULT 'managed',
    enabled INTEGER NOT NULL DEFAULT 1,
    config_json TEXT NOT NULL DEFAULT '{}',
    hub_token_id TEXT NOT NULL DEFAULT '',
    status TEXT NOT NULL DEFAULT 'stopped',
    last_error TEXT NOT NULL DEFAULT '',
    last_heartbeat_at INTEGER,
    created_at INTEGER NOT NULL,
    updated_at INTEGER NOT NULL,
    UNIQUE (tenant_id, plugin_id, instance_key)
);

CREATE INDEX IF NOT EXISTS idx_channel_instances_scope
    ON channel_instances (tenant_id, plugin_id, created_at ASC, id ASC);
