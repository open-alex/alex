-- 013_frontdesk_triage.sql: Persistent 1-line Stream status, Turn triage metadata, and high-entropy disambiguations.

ALTER TABLE threads ADD COLUMN status_line TEXT NOT NULL DEFAULT '';
ALTER TABLE turns ADD COLUMN triage_meta_json TEXT NOT NULL DEFAULT '';

CREATE TABLE IF NOT EXISTS frontdesk_disambiguations (
    id                 TEXT PRIMARY KEY,
    tenant_id          TEXT NOT NULL,
    main_thread_id     TEXT NOT NULL REFERENCES threads(id) ON DELETE CASCADE,
    turn_id            TEXT NOT NULL DEFAULT '',
    original_prompt    TEXT NOT NULL,
    options_json       TEXT NOT NULL DEFAULT '[]',
    trace_json         TEXT NOT NULL DEFAULT '',
    status             TEXT NOT NULL DEFAULT 'open',
    resolved_thread_id TEXT NOT NULL DEFAULT '',
    created_at         INTEGER NOT NULL,
    updated_at         INTEGER NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_frontdesk_disambig_thread_status
    ON frontdesk_disambiguations(tenant_id, main_thread_id, status, created_at DESC);
