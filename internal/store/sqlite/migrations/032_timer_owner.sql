ALTER TABLE timers ADD COLUMN owner_user_id TEXT NOT NULL DEFAULT 'owner';
UPDATE timers SET owner_user_id = json_extract(payload_json,'$.user_id')
WHERE json_valid(payload_json) AND json_type(payload_json,'$.user_id') = 'text'
AND length(json_extract(payload_json,'$.user_id')) > 0;
CREATE INDEX timers_by_owner ON timers(tenant_id, owner_user_id, state, fire_at, id);
