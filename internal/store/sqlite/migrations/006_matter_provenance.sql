-- 006_matter_provenance.sql
-- Adds vendor-agnostic provenance columns to matters (source channel, initiator actor, external ref)
-- so Inbox can distinguish Web, IM bridges, alerts, cron automations, and webhooks without hardcoding vendors.

ALTER TABLE matters ADD COLUMN source_channel TEXT NOT NULL DEFAULT 'web';
ALTER TABLE matters ADD COLUMN source_actor TEXT NOT NULL DEFAULT '';
ALTER TABLE matters ADD COLUMN source_ref TEXT NOT NULL DEFAULT '';

CREATE INDEX IF NOT EXISTS idx_matters_source_channel ON matters (tenant_id, source_channel, updated_at DESC);
