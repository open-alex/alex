-- 016_space_subscriptions_and_node_policy.sql: Decouple generic isolation Spaces from
-- fixed personal/work semantics by adding mutable display metadata, single-default marker,
-- space-level Node policy mode and boundary lock, per-user subscription state, and explicit
-- Space-to-Node bindings. Project/Repository/Artifact topology tables land in M2.9B/C.

ALTER TABLE spaces ADD COLUMN description TEXT NOT NULL DEFAULT '';
ALTER TABLE spaces ADD COLUMN tone TEXT NOT NULL DEFAULT 'accent';
ALTER TABLE spaces ADD COLUMN is_default INTEGER NOT NULL DEFAULT 0;
ALTER TABLE spaces ADD COLUMN node_policy_mode TEXT NOT NULL DEFAULT 'all';
ALTER TABLE spaces ADD COLUMN lock_node_boundary INTEGER NOT NULL DEFAULT 0;

CREATE UNIQUE INDEX IF NOT EXISTS idx_spaces_single_default
    ON spaces (tenant_id) WHERE is_default = 1;

CREATE TABLE IF NOT EXISTS user_space_subscriptions (
    tenant_id TEXT NOT NULL,
    user_id TEXT NOT NULL,
    space_id TEXT NOT NULL,
    state TEXT NOT NULL DEFAULT 'active',
    pinned INTEGER NOT NULL DEFAULT 0,
    sort_order INTEGER NOT NULL DEFAULT 0,
    notify_mode TEXT NOT NULL DEFAULT 'deliverables_only',
    last_viewed_at INTEGER,
    created_at INTEGER NOT NULL,
    updated_at INTEGER NOT NULL,
    PRIMARY KEY (tenant_id, user_id, space_id),
    FOREIGN KEY (tenant_id, space_id) REFERENCES spaces(tenant_id, id) ON DELETE CASCADE
);

CREATE INDEX IF NOT EXISTS idx_user_space_subs_user
    ON user_space_subscriptions (tenant_id, user_id, state, pinned DESC, sort_order ASC);

CREATE TABLE IF NOT EXISTS space_node_bindings (
    tenant_id TEXT NOT NULL,
    space_id TEXT NOT NULL,
    node_id TEXT NOT NULL,
    created_at INTEGER NOT NULL,
    PRIMARY KEY (tenant_id, space_id, node_id),
    FOREIGN KEY (tenant_id, space_id) REFERENCES spaces(tenant_id, id) ON DELETE CASCADE
);

-- Backfill implicit non-reserved space_ids referenced by existing domain rows so upgraded
-- instances surface every active/historical Space in Space listings without altering IDs or Vault AAD.
INSERT OR IGNORE INTO spaces (
    id, tenant_id, owner_user_id, name, description, tone,
    is_default, node_policy_mode, lock_node_boundary, default_requires_json,
    created_at, updated_at
)
SELECT
    refs.space_id,
    refs.tenant_id,
    (SELECT u.id FROM users u WHERE u.tenant_id = refs.tenant_id ORDER BY u.created_at ASC, u.id ASC LIMIT 1),
    refs.space_id,
    '',
    'accent',
    0,
    'all',
    0,
    '{}',
    CAST(strftime('%s', 'now') AS INTEGER) * 1000000000,
    CAST(strftime('%s', 'now') AS INTEGER) * 1000000000
FROM (
    SELECT tenant_id, space_id FROM threads
    UNION
    SELECT tenant_id, space_id FROM matters
    UNION
    SELECT tenant_id, space_id FROM projects
    UNION
    SELECT tenant_id, space_id FROM agent_profiles
    UNION
    SELECT tenant_id, space_id FROM event_admission_rules
    UNION
    SELECT tenant_id, space_id FROM gates
) refs
WHERE refs.space_id <> ''
  AND refs.space_id NOT IN ('shared', 'me', 'agents', 'system')
  AND refs.space_id NOT LIKE '\_%' ESCAPE '\'
  AND EXISTS (SELECT 1 FROM users u WHERE u.tenant_id = refs.tenant_id);

-- Promote one existing space per tenant to is_default = 1 (preserving existing 'personal' ID so
-- Vault XChaCha20-Poly1305 AAD stays intact). Fresh installs have zero rows here and are seeded
-- with neutral id = 'default' by EnsureDefaultTenantAndOwner.
UPDATE spaces
SET is_default = 1
WHERE NOT EXISTS (
    SELECT 1 FROM spaces s_def
    WHERE s_def.tenant_id = spaces.tenant_id AND s_def.is_default = 1
)
AND id = (
    SELECT s_pick.id
    FROM spaces s_pick
    WHERE s_pick.tenant_id = spaces.tenant_id
    ORDER BY
        CASE
            WHEN s_pick.id = 'personal' THEN 0
            WHEN s_pick.id = 'default' THEN 1
            ELSE 2
        END ASC,
        s_pick.created_at ASC,
        s_pick.id ASC
    LIMIT 1
);

-- Subscribe existing users to all existing spaces in their tenant without disturbing future overrides.
INSERT OR IGNORE INTO user_space_subscriptions (
    tenant_id, user_id, space_id, state, pinned, sort_order, notify_mode,
    last_viewed_at, created_at, updated_at
)
SELECT
    s.tenant_id,
    u.id,
    s.id,
    'active',
    0,
    CASE WHEN s.is_default = 1 THEN 0 ELSE 10 END,
    'deliverables_only',
    NULL,
    s.created_at,
    s.updated_at
FROM spaces s
JOIN users u ON u.tenant_id = s.tenant_id;
