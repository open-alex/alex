-- Evolve capability_profiles into user-defined Dispatch Roles with ordered multi-node allowlists,
-- ordered candidate chains (primary + fallback models inside one role), optional follow_capability_id
-- inheritance, and recommendation tier hint.
ALTER TABLE capability_profiles ADD COLUMN allowed_node_ids_json TEXT NOT NULL DEFAULT '[]';
ALTER TABLE capability_profiles ADD COLUMN candidates_json TEXT NOT NULL DEFAULT '[]';
ALTER TABLE capability_profiles ADD COLUMN follow_capability_id TEXT NOT NULL DEFAULT '';
ALTER TABLE capability_profiles ADD COLUMN tier TEXT NOT NULL DEFAULT '';

-- Migrate any legacy single-node pin into ordered allowed_node_ids_json.
UPDATE capability_profiles
SET allowed_node_ids_json = json_array(node_id)
WHERE trim(node_id) <> '' AND allowed_node_ids_json = '[]';

-- Backfill single-entry candidates_json for existing profiles so every role has a uniform candidate chain.
UPDATE capability_profiles
SET candidates_json = json_array(
    json_object(
        'harness_instance_id', harness_instance_id,
        'model', model,
        'reasoning_effort', reasoning_effort,
        'allowed_node_ids', json(allowed_node_ids_json)
    )
)
WHERE trim(harness_instance_id) <> '' AND candidates_json = '[]';
