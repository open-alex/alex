-- Only owner choices are stored. Conversation history remains the source of message text.
CREATE TABLE inbox_choices (
    tenant_id TEXT NOT NULL,
    owner_user_id TEXT NOT NULL,
    space_id TEXT NOT NULL,
    turn_id TEXT NOT NULL REFERENCES turns(id) ON DELETE CASCADE,
    matter_id TEXT NOT NULL DEFAULT '',
    is_read INTEGER NOT NULL,
    is_reference INTEGER NOT NULL,
    version INTEGER NOT NULL,
    PRIMARY KEY (tenant_id,owner_user_id,space_id,turn_id)
);
CREATE INDEX inbox_latest_turns ON turns(tenant_id,created_at DESC,id DESC);
