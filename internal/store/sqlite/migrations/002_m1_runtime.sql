-- 002_m1_runtime.sql: Persist run worktree/checkpoint/fallback execution metadata.

ALTER TABLE runs ADD COLUMN workdir TEXT NOT NULL DEFAULT '';
ALTER TABLE runs ADD COLUMN repo_dir TEXT NOT NULL DEFAULT '';
ALTER TABLE runs ADD COLUMN base_ref TEXT NOT NULL DEFAULT '';
ALTER TABLE runs ADD COLUMN worktree_path TEXT NOT NULL DEFAULT '';
ALTER TABLE runs ADD COLUMN last_checkpoint_ref TEXT NOT NULL DEFAULT '';
ALTER TABLE runs ADD COLUMN readonly INTEGER NOT NULL DEFAULT 0;
ALTER TABLE runs ADD COLUMN fallback_harnesses_json TEXT NOT NULL DEFAULT '[]';
