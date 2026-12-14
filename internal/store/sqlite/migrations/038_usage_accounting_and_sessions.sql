-- Persist usage cost provenance, durable worktree scope, and mask/tool session fingerprints.
ALTER TABLE runs ADD COLUMN cost_source TEXT NOT NULL DEFAULT '';
ALTER TABLE runs ADD COLUMN worktree_scope TEXT NOT NULL DEFAULT '';
ALTER TABLE runs ADD COLUMN mask_fingerprint TEXT NOT NULL DEFAULT '';
ALTER TABLE runs ADD COLUMN tool_profile TEXT NOT NULL DEFAULT '';
ALTER TABLE threads ADD COLUMN worktree_scope TEXT NOT NULL DEFAULT '';
ALTER TABLE thread_sessions ADD COLUMN mask_fingerprint TEXT NOT NULL DEFAULT '';
ALTER TABLE thread_sessions ADD COLUMN tool_profile TEXT NOT NULL DEFAULT '';
