ALTER TABLE threads ADD COLUMN topic TEXT NOT NULL DEFAULT '';
CREATE INDEX idx_threads_topic ON threads (tenant_id, owner_user_id, space_id, topic, created_at DESC, id DESC);

CREATE TABLE topic_entries (
    id TEXT PRIMARY KEY,
    tenant_id TEXT NOT NULL,
    owner_user_id TEXT NOT NULL,
    space_id TEXT NOT NULL,
    topic TEXT NOT NULL,
    thread_id TEXT NOT NULL REFERENCES threads(id),
    kind TEXT NOT NULL CHECK (kind IN ('conclusion', 'question', 'matter')),
    body TEXT NOT NULL,
    matter_id TEXT NOT NULL DEFAULT '',
    created_at INTEGER NOT NULL,
    UNIQUE(tenant_id, owner_user_id, space_id, topic, thread_id, kind, body, matter_id)
);
CREATE INDEX idx_topic_entries_recent ON topic_entries(tenant_id,owner_user_id,space_id,topic,created_at DESC,id DESC);
