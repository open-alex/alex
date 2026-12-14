-- Wave 6.A: Persist generic active channel live-card sessions across Hub restarts and
-- snapshot per-message show_process on turns and queued thread_inbox items.
ALTER TABLE turns ADD COLUMN show_process INTEGER;
ALTER TABLE thread_inbox ADD COLUMN show_process INTEGER;

CREATE TABLE IF NOT EXISTS channel_live_cards (
    id                    TEXT PRIMARY KEY,
    tenant_id             TEXT NOT NULL,
    owner_user_id         TEXT NOT NULL,
    channel               TEXT NOT NULL,
    session_key           TEXT NOT NULL,
    chat_id               TEXT NOT NULL DEFAULT '',
    thread_key            TEXT NOT NULL DEFAULT '',
    chat_type             TEXT NOT NULL DEFAULT '',
    subject_kind          TEXT NOT NULL,
    thread_id             TEXT NOT NULL DEFAULT '',
    turn_id               TEXT NOT NULL DEFAULT '',
    matter_id             TEXT NOT NULL DEFAULT '',
    origin_message_id     TEXT NOT NULL DEFAULT '',
    current_run_id        TEXT NOT NULL DEFAULT '',
    show_process          INTEGER NOT NULL DEFAULT 1,
    title                 TEXT NOT NULL DEFAULT '',
    node_id               TEXT NOT NULL DEFAULT '',
    harness               TEXT NOT NULL DEFAULT '',
    model                 TEXT NOT NULL DEFAULT '',
    web_url               TEXT NOT NULL DEFAULT '',
    render_state_json     TEXT NOT NULL DEFAULT '{}',
    last_rendered_version INTEGER NOT NULL DEFAULT 0,
    started_at            INTEGER NOT NULL,
    settled_at            INTEGER,
    updated_at            INTEGER NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_channel_live_cards_active
    ON channel_live_cards(tenant_id, channel)
    WHERE settled_at IS NULL;

CREATE UNIQUE INDEX IF NOT EXISTS idx_channel_live_cards_active_subject
    ON channel_live_cards(tenant_id, channel, subject_kind, turn_id, matter_id)
    WHERE settled_at IS NULL;
