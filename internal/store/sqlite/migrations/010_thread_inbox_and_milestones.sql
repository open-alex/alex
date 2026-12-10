-- 010_thread_inbox_and_milestones.sql: Per-thread serial inbox queue + batching
-- and strict single-active-turn-run DB invariant per Thread to prevent concurrent --resume races.

CREATE TABLE IF NOT EXISTS thread_inbox (
    id TEXT PRIMARY KEY,
    tenant_id TEXT NOT NULL REFERENCES tenants(id),
    thread_id TEXT NOT NULL REFERENCES threads(id) ON DELETE CASCADE,
    source_channel TEXT NOT NULL DEFAULT 'web',
    source_actor TEXT NOT NULL DEFAULT '',
    source_message_id TEXT NOT NULL DEFAULT '',
    origin TEXT NOT NULL DEFAULT 'web',
    prompt TEXT NOT NULL,
    harness_instance_id TEXT NOT NULL DEFAULT '',
    model TEXT NOT NULL DEFAULT '',
    reasoning_effort TEXT NOT NULL DEFAULT '',
    workdir TEXT NOT NULL DEFAULT '',
    repo_dir TEXT NOT NULL DEFAULT '',
    base_ref TEXT NOT NULL DEFAULT '',
    readonly INTEGER NOT NULL DEFAULT 0,
    preferred_node_id TEXT NOT NULL DEFAULT '',
    selector_json TEXT NOT NULL DEFAULT '{}',
    fallback_harnesses_json TEXT NOT NULL DEFAULT '[]',
    status TEXT NOT NULL CHECK (status IN ('queued', 'consumed', 'canceled')),
    consumed_turn_id TEXT NOT NULL DEFAULT '',
    created_at INTEGER NOT NULL,
    updated_at INTEGER NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_thread_inbox_queue
    ON thread_inbox(tenant_id, thread_id, status, created_at ASC, id ASC);

CREATE UNIQUE INDEX IF NOT EXISTS idx_runs_one_active_per_thread
    ON runs(thread_id)
    WHERE turn_id IS NOT NULL
      AND state IN ('queued', 'dispatching', 'running', 'awaiting_approval', 'cancelling', 'outcome_unknown');
