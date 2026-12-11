-- Unified inbound multimedia/rich-text attachment references attached to turns, inbox items,
-- runs (scoping per-run ephemeral download access), and pending Front-Desk disambiguations.
ALTER TABLE turns ADD COLUMN attachments_json TEXT NOT NULL DEFAULT '[]';
ALTER TABLE thread_inbox ADD COLUMN attachments_json TEXT NOT NULL DEFAULT '[]';
ALTER TABLE runs ADD COLUMN attachments_json TEXT NOT NULL DEFAULT '[]';
ALTER TABLE frontdesk_disambiguations ADD COLUMN attachments_json TEXT NOT NULL DEFAULT '[]';

-- Many-to-many reference ledger preventing premature GC when one artifact is referenced across
-- a Front-Desk receipt turn, spawned topic turn, queued inbox item, or derived video frames.
CREATE TABLE IF NOT EXISTS artifact_refs (
    artifact_id TEXT NOT NULL REFERENCES artifacts(id) ON DELETE CASCADE,
    tenant_id   TEXT NOT NULL,
    owner_kind  TEXT NOT NULL,
    owner_id    TEXT NOT NULL,
    created_at  INTEGER NOT NULL,
    PRIMARY KEY (artifact_id, owner_kind, owner_id)
);

CREATE INDEX IF NOT EXISTS idx_artifact_refs_owner
    ON artifact_refs(tenant_id, owner_kind, owner_id);
CREATE INDEX IF NOT EXISTS idx_artifacts_expires_at
    ON artifacts(expires_at) WHERE expires_at IS NOT NULL;
