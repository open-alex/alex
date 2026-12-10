-- 005_run_model_effort.sql
-- Adds per-step / per-run model and reasoning effort overrides plus Node harness capability descriptors.

ALTER TABLE steps ADD COLUMN model TEXT NOT NULL DEFAULT '';
ALTER TABLE steps ADD COLUMN reasoning_effort TEXT NOT NULL DEFAULT '';

ALTER TABLE runs ADD COLUMN model TEXT NOT NULL DEFAULT '';
ALTER TABLE runs ADD COLUMN reasoning_effort TEXT NOT NULL DEFAULT '';

ALTER TABLE nodes ADD COLUMN harness_descriptors_json TEXT NOT NULL DEFAULT '[]';
