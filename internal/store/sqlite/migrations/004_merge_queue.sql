-- Persistent serialized per-(tenant, repo, target_branch) FIFO MergeQueue.
-- Survives Hub restarts and guarantees at most one active merge lease per branch.
CREATE TABLE IF NOT EXISTS merge_queue (
    id TEXT PRIMARY KEY,
    tenant_id TEXT NOT NULL,
    repo_dir TEXT NOT NULL,
    target_branch TEXT NOT NULL,
    matter_id TEXT NOT NULL,
    node_id TEXT NOT NULL,
    worktree_path TEXT NOT NULL,
    upstream_intent TEXT NOT NULL DEFAULT '',
    state TEXT NOT NULL CHECK(state IN ('queued', 'active', 'done', 'canceled')),
    head_sha TEXT NOT NULL DEFAULT '',
    created_at INTEGER NOT NULL,
    updated_at INTEGER NOT NULL
);

CREATE UNIQUE INDEX IF NOT EXISTS idx_merge_queue_one_active
    ON merge_queue(tenant_id, repo_dir, target_branch)
    WHERE state = 'active';

CREATE UNIQUE INDEX IF NOT EXISTS idx_merge_queue_one_open_per_matter
    ON merge_queue(tenant_id, repo_dir, target_branch, matter_id)
    WHERE state IN ('queued', 'active');

CREATE INDEX IF NOT EXISTS idx_merge_queue_fifo
    ON merge_queue(tenant_id, repo_dir, target_branch, state, created_at ASC, id ASC);
