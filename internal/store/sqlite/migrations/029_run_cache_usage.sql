-- NULL preserves unknown measurements for old runs and unsupported providers.
ALTER TABLE runs ADD COLUMN cache_read_tokens INTEGER;
ALTER TABLE runs ADD COLUMN cache_write_tokens INTEGER;
ALTER TABLE runs ADD COLUMN resume_requested INTEGER;
ALTER TABLE runs ADD COLUMN session_workspace TEXT NOT NULL DEFAULT '';
