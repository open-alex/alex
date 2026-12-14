-- Separate stable external actor identity from display name, and index inbox turn projection.
ALTER TABLE turns ADD COLUMN source_actor_id TEXT NOT NULL DEFAULT '';
ALTER TABLE thread_inbox ADD COLUMN source_actor_id TEXT NOT NULL DEFAULT '';
CREATE INDEX IF NOT EXISTS idx_turns_inbox_origin ON turns(tenant_id, origin, source_channel, created_at DESC, id DESC);
