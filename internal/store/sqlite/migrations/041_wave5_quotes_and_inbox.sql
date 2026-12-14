-- Wave 5: Structured quoted-message metadata for inbound channel replies (e.g. Feishu parent_id)
-- kept separate from user_text so slash commands, search, and inbox previews stay clean.
ALTER TABLE turns ADD COLUMN quoted_json TEXT NOT NULL DEFAULT '';
ALTER TABLE thread_inbox ADD COLUMN quoted_json TEXT NOT NULL DEFAULT '';
