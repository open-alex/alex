-- Wave 6 / A11: Whitelist Assistant configuration, isolated external audit log,
-- single-choice System Default Notification Bot, and narrow channel:bridge token scope migration.

ALTER TABLE channel_instances ADD COLUMN is_system_default INTEGER NOT NULL DEFAULT 0;
ALTER TABLE channel_instances ADD COLUMN assistant_mask_id TEXT NOT NULL DEFAULT '';
ALTER TABLE channel_instances ADD COLUMN assistant_exec_mode TEXT NOT NULL DEFAULT 'mcp_only';
ALTER TABLE channel_instances ADD COLUMN assistant_risk_accepted INTEGER NOT NULL DEFAULT 0;
ALTER TABLE channel_instances ADD COLUMN assistant_whitelist_json TEXT NOT NULL DEFAULT '{}';

-- Guarantee at most ONE system default notification Bot per (tenant_id, owner_user_id).
CREATE UNIQUE INDEX IF NOT EXISTS idx_channel_instances_system_default
    ON channel_instances(tenant_id, owner_user_id)
    WHERE is_system_default = 1;

-- Backfill single system default Bot from legacy receive_unbound_gates=true config (earliest paired instance wins).
UPDATE channel_instances
SET is_system_default = 1
WHERE id IN (
    SELECT ci.id
    FROM channel_instances ci
    WHERE ci.owner_external_id <> ''
      AND json_valid(ci.config_json) = 1
      AND json_extract(ci.config_json, '$.receive_unbound_gates') IN (1, 'true', '1')
      AND ci.id = (
          SELECT c2.id
          FROM channel_instances c2
          WHERE c2.tenant_id = ci.tenant_id
            AND c2.owner_user_id = ci.owner_user_id
            AND c2.owner_external_id <> ''
            AND json_valid(c2.config_json) = 1
            AND json_extract(c2.config_json, '$.receive_unbound_gates') IN (1, 'true', '1')
          ORDER BY c2.created_at ASC, c2.id ASC
          LIMIT 1
      )
);

-- Downgrade existing channel bridge access tokens from broad api:full to narrow channel:bridge (Opus A10 P2-1).
UPDATE access_tokens
SET scopes_json = '["channel:bridge"]'
WHERE id IN (
    SELECT hub_token_id
    FROM channel_instances
    WHERE hub_token_id <> ''
);

-- Isolated audit & multi-turn context store for Tier-2 external colleague assistant interactions.
-- Physically separated from Owner's main/topic threads and auto-sedimentation.
CREATE TABLE IF NOT EXISTS channel_external_audits (
    id TEXT PRIMARY KEY,
    tenant_id TEXT NOT NULL REFERENCES tenants(id),
    owner_user_id TEXT NOT NULL REFERENCES users(id),
    instance_id TEXT NOT NULL,
    source_channel TEXT NOT NULL,
    chat_type TEXT NOT NULL DEFAULT '',
    chat_id TEXT NOT NULL DEFAULT '',
    sender_external_id TEXT NOT NULL DEFAULT '',
    sender_display TEXT NOT NULL DEFAULT '',
    thread_id TEXT NOT NULL DEFAULT '',
    turn_id TEXT NOT NULL DEFAULT '',
    context_turns INTEGER NOT NULL DEFAULT 0,
    user_text TEXT NOT NULL DEFAULT '',
    draft_reply TEXT NOT NULL DEFAULT '',
    final_reply TEXT NOT NULL DEFAULT '',
    verdict TEXT NOT NULL DEFAULT 'passed',
    input_reason TEXT NOT NULL DEFAULT '',
    output_reason TEXT NOT NULL DEFAULT '',
    input_latency_ms INTEGER NOT NULL DEFAULT 0,
    output_latency_ms INTEGER NOT NULL DEFAULT 0,
    created_at INTEGER NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_channel_external_audits_instance
    ON channel_external_audits(tenant_id, instance_id, created_at DESC, id DESC);

CREATE INDEX IF NOT EXISTS idx_channel_external_audits_context
    ON channel_external_audits(tenant_id, source_channel, chat_id, sender_external_id, created_at DESC, id DESC);
