-- 024_repo_deep_profile.sql: Track agentic multi-step deep repository profile status and base revision for drift detection.

ALTER TABLE repositories ADD COLUMN deep_profile_revision TEXT NOT NULL DEFAULT '';
ALTER TABLE repositories ADD COLUMN deep_profile_status TEXT NOT NULL DEFAULT '';
ALTER TABLE repositories ADD COLUMN deep_profile_matter_id TEXT NOT NULL DEFAULT '';
ALTER TABLE repositories ADD COLUMN deep_profiled_at INTEGER;
