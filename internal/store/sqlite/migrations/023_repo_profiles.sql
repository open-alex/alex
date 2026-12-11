-- 023_repo_profiles.sql: Lightweight repository/directory auto-profiling and periodic fetch state.

ALTER TABLE repositories ADD COLUMN profile_path TEXT NOT NULL DEFAULT '';
ALTER TABLE repositories ADD COLUMN profile_tags_json TEXT NOT NULL DEFAULT '[]';
ALTER TABLE repositories ADD COLUMN profile_summary TEXT NOT NULL DEFAULT '';
ALTER TABLE repositories ADD COLUMN profile_revision TEXT NOT NULL DEFAULT '';
ALTER TABLE repositories ADD COLUMN profile_node_id TEXT NOT NULL DEFAULT '';
ALTER TABLE repositories ADD COLUMN auto_fetch_enabled INTEGER NOT NULL DEFAULT 1;
ALTER TABLE repositories ADD COLUMN last_fetched_at INTEGER;
ALTER TABLE repositories ADD COLUMN last_profiled_at INTEGER;
ALTER TABLE repositories ADD COLUMN last_profile_error TEXT NOT NULL DEFAULT '';
