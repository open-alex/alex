-- 015_run_mcp_capabilities.sql: Persist per-run MCP execution provenance and hard
-- isolation constraints directly on access_tokens (single source of truth across Hub
-- restarts) and add an explicit allowed_tools_restricted flag on agent_profiles so an
-- empty allowlist can safely represent deny-all instead of unrestricted access.

ALTER TABLE access_tokens ADD COLUMN run_id TEXT NOT NULL DEFAULT '';
ALTER TABLE access_tokens ADD COLUMN thread_id TEXT NOT NULL DEFAULT '';
ALTER TABLE access_tokens ADD COLUMN turn_id TEXT NOT NULL DEFAULT '';
ALTER TABLE access_tokens ADD COLUMN matter_id TEXT NOT NULL DEFAULT '';
ALTER TABLE access_tokens ADD COLUMN space_id TEXT NOT NULL DEFAULT '';
ALTER TABLE access_tokens ADD COLUMN agent_id TEXT NOT NULL DEFAULT '';
ALTER TABLE access_tokens ADD COLUMN visibility TEXT NOT NULL DEFAULT '';
ALTER TABLE access_tokens ADD COLUMN allowed_tools_restricted INTEGER NOT NULL DEFAULT 0;
ALTER TABLE access_tokens ADD COLUMN allowed_tools_json TEXT NOT NULL DEFAULT '[]';

CREATE INDEX IF NOT EXISTS idx_access_tokens_run
    ON access_tokens (tenant_id, run_id)
    WHERE run_id <> '' AND revoked_at IS NULL;

ALTER TABLE agent_profiles ADD COLUMN allowed_tools_restricted INTEGER NOT NULL DEFAULT 0;
