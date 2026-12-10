-- 017_topology_projects_repos_artifacts.sql: Add Space-scoped Project Node policy columns,
-- Project explicit Node bindings, Space-owned Repositories, Project M:N Repository links,
-- per-Node Repository bindings with Git probe snapshot fields, Hub-mediated transfer Artifacts,
-- logical Thread/Step repository anchors, and Node cached bare-mirror keys.

ALTER TABLE projects ADD COLUMN slug TEXT NOT NULL DEFAULT '';
ALTER TABLE projects ADD COLUMN status TEXT NOT NULL DEFAULT 'active';
ALTER TABLE projects ADD COLUMN node_policy_mode TEXT NOT NULL DEFAULT 'inherit';
ALTER TABLE projects ADD COLUMN default_requires_json TEXT NOT NULL DEFAULT '{}';

UPDATE projects
SET slug = lower(id)
WHERE slug = '';

CREATE UNIQUE INDEX IF NOT EXISTS idx_projects_space_slug
    ON projects (tenant_id, space_id, slug) WHERE slug <> '';

CREATE TABLE IF NOT EXISTS project_node_bindings (
    tenant_id TEXT NOT NULL,
    project_id TEXT NOT NULL,
    node_id TEXT NOT NULL,
    created_at INTEGER NOT NULL,
    PRIMARY KEY (tenant_id, project_id, node_id),
    FOREIGN KEY (project_id) REFERENCES projects(id) ON DELETE CASCADE
);

CREATE TABLE IF NOT EXISTS repositories (
    id TEXT PRIMARY KEY,
    tenant_id TEXT NOT NULL,
    space_id TEXT NOT NULL,
    owner_user_id TEXT NOT NULL,
    slug TEXT NOT NULL,
    name TEXT NOT NULL,
    vcs_type TEXT NOT NULL DEFAULT 'git',
    remote_url TEXT NOT NULL DEFAULT '',
    normalized_remote TEXT NOT NULL DEFAULT '',
    default_branch TEXT NOT NULL DEFAULT '',
    created_at INTEGER NOT NULL,
    updated_at INTEGER NOT NULL,
    UNIQUE (tenant_id, space_id, slug),
    FOREIGN KEY (tenant_id, space_id) REFERENCES spaces(tenant_id, id) ON DELETE RESTRICT
);

CREATE INDEX IF NOT EXISTS idx_repositories_space_remote
    ON repositories (tenant_id, space_id, normalized_remote) WHERE normalized_remote <> '';

CREATE TABLE IF NOT EXISTS project_repositories (
    tenant_id TEXT NOT NULL,
    project_id TEXT NOT NULL,
    repository_id TEXT NOT NULL,
    alias TEXT NOT NULL,
    is_primary INTEGER NOT NULL DEFAULT 0,
    created_at INTEGER NOT NULL,
    PRIMARY KEY (tenant_id, project_id, repository_id),
    UNIQUE (tenant_id, project_id, alias),
    FOREIGN KEY (project_id) REFERENCES projects(id) ON DELETE CASCADE,
    FOREIGN KEY (repository_id) REFERENCES repositories(id) ON DELETE RESTRICT
);

CREATE TABLE IF NOT EXISTS repo_node_bindings (
    id TEXT PRIMARY KEY,
    tenant_id TEXT NOT NULL,
    repository_id TEXT NOT NULL,
    node_id TEXT NOT NULL,
    mount_mode TEXT NOT NULL,
    local_path TEXT NOT NULL DEFAULT '',
    access_mode TEXT NOT NULL DEFAULT 'read_write',
    verify_status TEXT NOT NULL DEFAULT 'pending',
    resolved_default_branch TEXT NOT NULL DEFAULT '',
    last_error TEXT NOT NULL DEFAULT '',
    verified_at INTEGER,
    created_at INTEGER NOT NULL,
    updated_at INTEGER NOT NULL,
    UNIQUE (tenant_id, repository_id, node_id),
    FOREIGN KEY (repository_id) REFERENCES repositories(id) ON DELETE CASCADE
);

CREATE INDEX IF NOT EXISTS idx_repo_node_bindings_node
    ON repo_node_bindings (tenant_id, node_id);

CREATE TABLE IF NOT EXISTS artifacts (
    id TEXT PRIMARY KEY,
    tenant_id TEXT NOT NULL,
    space_id TEXT NOT NULL,
    project_id TEXT NOT NULL DEFAULT '',
    matter_id TEXT NOT NULL DEFAULT '',
    run_id TEXT NOT NULL DEFAULT '',
    visibility TEXT NOT NULL DEFAULT 'private',
    name TEXT NOT NULL,
    media_type TEXT NOT NULL DEFAULT 'application/octet-stream',
    blob_rel_path TEXT NOT NULL,
    sha256 TEXT NOT NULL,
    size_bytes INTEGER NOT NULL,
    created_at INTEGER NOT NULL,
    expires_at INTEGER,
    FOREIGN KEY (tenant_id, space_id) REFERENCES spaces(tenant_id, id) ON DELETE RESTRICT
);

CREATE INDEX IF NOT EXISTS idx_artifacts_matter
    ON artifacts (tenant_id, matter_id, created_at DESC);

CREATE INDEX IF NOT EXISTS idx_artifacts_space
    ON artifacts (tenant_id, space_id, created_at DESC);

ALTER TABLE threads ADD COLUMN project_id TEXT NOT NULL DEFAULT '';
ALTER TABLE threads ADD COLUMN repo_ids_json TEXT NOT NULL DEFAULT '[]';

ALTER TABLE steps ADD COLUMN repo_ids_json TEXT NOT NULL DEFAULT '[]';
ALTER TABLE steps ADD COLUMN repo_access_mode TEXT NOT NULL DEFAULT '';

ALTER TABLE nodes ADD COLUMN cached_repo_keys_json TEXT NOT NULL DEFAULT '[]';
