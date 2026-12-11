-- 022_channel_masks.sql: Replace fixed two-tier agent_profiles with reusable persona/boundary ChannelMasks.
CREATE TABLE IF NOT EXISTS channel_masks (
    id TEXT NOT NULL,
    tenant_id TEXT NOT NULL REFERENCES tenants(id),
    owner_user_id TEXT NOT NULL DEFAULT 'owner',
    display_name TEXT NOT NULL,
    description TEXT NOT NULL DEFAULT '',
    visibility TEXT NOT NULL DEFAULT 'private',
    readonly_default INTEGER NOT NULL DEFAULT 0,
    allowed_tools_restricted INTEGER NOT NULL DEFAULT 0,
    allowed_tools_json TEXT NOT NULL DEFAULT '[]',
    default_space_id TEXT NOT NULL DEFAULT '',
    default_capability_id TEXT NOT NULL DEFAULT '',
    pass_rules_to_steps INTEGER NOT NULL DEFAULT 1,
    enabled INTEGER NOT NULL DEFAULT 1,
    created_at INTEGER NOT NULL,
    updated_at INTEGER NOT NULL,
    PRIMARY KEY (tenant_id, id)
);
CREATE INDEX IF NOT EXISTS idx_channel_masks_tenant ON channel_masks(tenant_id, enabled);

-- Preserve channel-facing / router profiles as reusable masks; drop persona-split worker rows.
INSERT OR IGNORE INTO channel_masks (
    id, tenant_id, owner_user_id, display_name, description,
    visibility, readonly_default, allowed_tools_restricted, allowed_tools_json,
    default_space_id, default_capability_id, pass_rules_to_steps, enabled,
    created_at, updated_at
)
SELECT
    ap.id,
    ap.tenant_id,
    ap.owner_user_id,
    ap.name,
    ap.description,
    'private',
    ap.readonly_default,
    CASE WHEN ap.allowed_tools_restricted <> 0 OR (ap.allowed_tools_json <> '' AND ap.allowed_tools_json <> '[]') THEN 1 ELSE 0 END,
    CASE WHEN ap.allowed_tools_json = '' THEN '[]' ELSE ap.allowed_tools_json END,
    ap.space_id,
    '',
    1,
    ap.enabled,
    ap.created_at,
    ap.updated_at
FROM agent_profiles ap
WHERE ap.role = 'router'
   OR EXISTS (
       SELECT 1 FROM channel_instances ci
       WHERE ci.tenant_id = ap.tenant_id AND ci.agent_id = ap.id AND ci.agent_id <> ''
   );

ALTER TABLE channel_instances ADD COLUMN mask_id TEXT NOT NULL DEFAULT '';
UPDATE channel_instances
SET mask_id = agent_id
WHERE agent_id <> ''
  AND EXISTS (
      SELECT 1 FROM channel_masks cm
      WHERE cm.tenant_id = channel_instances.tenant_id AND cm.id = channel_instances.agent_id
  );

ALTER TABLE channel_bindings ADD COLUMN mask_id_override TEXT NOT NULL DEFAULT '';

ALTER TABLE threads ADD COLUMN origin_mask_id TEXT NOT NULL DEFAULT '';
UPDATE threads
SET origin_mask_id = agent_id
WHERE agent_id <> ''
  AND EXISTS (
      SELECT 1 FROM channel_masks cm
      WHERE cm.tenant_id = threads.tenant_id AND cm.id = threads.agent_id
  );

ALTER TABLE thread_sessions RENAME COLUMN agent_id TO mask_id;

DROP TABLE agent_profiles;
