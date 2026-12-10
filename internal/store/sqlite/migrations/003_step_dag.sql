-- 003_step_dag.sql: Persist per-step execution specification for deterministic DAG progression.

ALTER TABLE steps ADD COLUMN prompt TEXT NOT NULL DEFAULT '';
ALTER TABLE steps ADD COLUMN workdir TEXT NOT NULL DEFAULT '';
ALTER TABLE steps ADD COLUMN repo_dir TEXT NOT NULL DEFAULT '';
ALTER TABLE steps ADD COLUMN base_ref TEXT NOT NULL DEFAULT '';
ALTER TABLE steps ADD COLUMN readonly INTEGER NOT NULL DEFAULT 0;
ALTER TABLE steps ADD COLUMN fallback_harnesses_json TEXT NOT NULL DEFAULT '[]';
