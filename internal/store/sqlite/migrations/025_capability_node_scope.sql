-- Add optional concrete Node scope to CapabilityProfiles so a dispatch rule can either
-- bind strictly to one Node (Node x Harness x Model) or remain a portable cross-node pool (node_id = '').
ALTER TABLE capability_profiles ADD COLUMN node_id TEXT NOT NULL DEFAULT '';
