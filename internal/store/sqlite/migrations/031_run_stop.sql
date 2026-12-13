-- A disconnect changes cancelling into outcome_unknown. Retain the owner's intent.
ALTER TABLE runs ADD COLUMN stop_requested INTEGER NOT NULL DEFAULT 0;
