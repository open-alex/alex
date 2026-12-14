-- Persist non-destructive Gate defer/snooze timestamps so "稍后" stays distinct from rejection.
ALTER TABLE gates ADD COLUMN deferred_until INTEGER;
