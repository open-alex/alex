-- 021_matter_attenuation.sql: persist monotonic delegation ceilings and root linkage on matters.
ALTER TABLE matters ADD COLUMN root_matter_id TEXT NOT NULL DEFAULT '';
ALTER TABLE matters ADD COLUMN visibility_ceiling TEXT NOT NULL DEFAULT '';
ALTER TABLE matters ADD COLUMN readonly_locked INTEGER NOT NULL DEFAULT 0;
ALTER TABLE matters ADD COLUMN allowed_tools_restricted INTEGER NOT NULL DEFAULT 0;
ALTER TABLE matters ADD COLUMN allowed_tools_json TEXT NOT NULL DEFAULT '[]';
