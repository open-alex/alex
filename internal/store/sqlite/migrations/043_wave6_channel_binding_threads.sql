-- Wave 6 Batch B1: Per-binding multi-thread membership for single-bot P2P routing.
CREATE TABLE IF NOT EXISTS channel_binding_threads (
    tenant_id TEXT NOT NULL REFERENCES tenants(id),
    owner_user_id TEXT NOT NULL DEFAULT '',
    channel TEXT NOT NULL,
    session_key TEXT NOT NULL,
    thread_id TEXT NOT NULL REFERENCES threads(id) ON DELETE CASCADE,
    role TEXT NOT NULL DEFAULT 'candidate', -- 'default' | 'candidate'
    auto_created INTEGER NOT NULL DEFAULT 0, -- 1 only for classifier-spawned candidate threads eligible for 24h single-turn auto-archive
    last_routed_at INTEGER NOT NULL,
    created_at INTEGER NOT NULL,
    PRIMARY KEY (tenant_id, channel, session_key, thread_id)
);

CREATE INDEX IF NOT EXISTS idx_channel_binding_threads_lookup
    ON channel_binding_threads(tenant_id, channel, session_key, last_routed_at DESC);

CREATE INDEX IF NOT EXISTS idx_channel_binding_threads_thread
    ON channel_binding_threads(tenant_id, thread_id);

CREATE UNIQUE INDEX IF NOT EXISTS idx_channel_binding_threads_one_default
    ON channel_binding_threads(tenant_id, channel, session_key)
    WHERE role = 'default';

-- Backfill each existing channel binding's active thread as its canonical 'default' member.
INSERT OR IGNORE INTO channel_binding_threads
    (tenant_id, owner_user_id, channel, session_key, thread_id, role, auto_created, last_routed_at, created_at)
SELECT cb.tenant_id, t.owner_user_id, cb.channel, cb.session_key, cb.active_thread_id, 'default', 0, cb.updated_at, cb.updated_at
FROM channel_bindings cb
JOIN threads t ON t.id = cb.active_thread_id AND t.tenant_id = cb.tenant_id
WHERE cb.active_thread_id != '';
