-- A10: Hub-authoritative channel sender trust, audience isolation, and platform-agnostic owner binding.
ALTER TABLE channel_instances ADD COLUMN owner_external_id TEXT NOT NULL DEFAULT '';
ALTER TABLE channel_instances ADD COLUMN access_policy TEXT NOT NULL DEFAULT 'owner_only';
ALTER TABLE channel_instances ADD COLUMN non_owner_reply_text TEXT NOT NULL DEFAULT '';

-- Backfill platform-agnostic owner_external_id from existing plugin config_json when valid JSON.
UPDATE channel_instances
SET owner_external_id = trim(coalesce(json_extract(config_json, '$.owner_open_id'), ''))
WHERE owner_external_id = ''
  AND json_valid(config_json)
  AND coalesce(json_extract(config_json, '$.owner_open_id'), '') <> '';

CREATE INDEX IF NOT EXISTS idx_channel_instances_hub_token
    ON channel_instances(tenant_id, hub_token_id)
    WHERE hub_token_id <> '';

ALTER TABLE turns ADD COLUMN sender_trust TEXT NOT NULL DEFAULT '';
ALTER TABLE turns ADD COLUMN audience TEXT NOT NULL DEFAULT '';

-- Backfill legacy pre-A10 turns so active runs and history preserve deterministic trust provenance.
UPDATE turns
SET sender_trust = 'owner'
WHERE sender_trust = ''
  AND origin IN ('', 'web', 'frontdesk', 'api');

UPDATE turns
SET sender_trust = 'system'
WHERE sender_trust = ''
  AND origin IN ('timer', 'system', 'delegation', 'event_rule');

UPDATE turns
SET sender_trust = 'owner'
WHERE sender_trust = ''
  AND origin = 'channel'
  AND source_actor_id <> ''
  AND EXISTS (
      SELECT 1 FROM channel_instances ci
      WHERE ci.tenant_id = turns.tenant_id
        AND ci.owner_external_id <> ''
        AND ci.owner_external_id = turns.source_actor_id
        AND (
            turns.source_channel = ci.plugin_id || ':' || ci.instance_key
            OR (ci.instance_key = '' AND turns.source_channel = ci.plugin_id)
        )
  );

ALTER TABLE thread_inbox ADD COLUMN sender_trust TEXT NOT NULL DEFAULT '';
ALTER TABLE thread_inbox ADD COLUMN audience TEXT NOT NULL DEFAULT '';

UPDATE thread_inbox
SET sender_trust = 'owner'
WHERE sender_trust = ''
  AND origin IN ('', 'web', 'frontdesk', 'api');

UPDATE thread_inbox
SET sender_trust = 'system'
WHERE sender_trust = ''
  AND origin IN ('timer', 'system', 'delegation', 'event_rule');

UPDATE thread_inbox
SET sender_trust = 'owner'
WHERE sender_trust = ''
  AND origin = 'channel'
  AND source_actor_id <> ''
  AND EXISTS (
      SELECT 1 FROM channel_instances ci
      WHERE ci.tenant_id = thread_inbox.tenant_id
        AND ci.owner_external_id <> ''
        AND ci.owner_external_id = thread_inbox.source_actor_id
        AND (
            thread_inbox.source_channel = ci.plugin_id || ':' || ci.instance_key
            OR (ci.instance_key = '' AND thread_inbox.source_channel = ci.plugin_id)
        )
  );

ALTER TABLE matters ADD COLUMN audience TEXT NOT NULL DEFAULT '';
