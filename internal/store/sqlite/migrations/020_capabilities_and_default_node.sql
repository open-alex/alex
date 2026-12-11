-- 020_capabilities_and_default_node.sql: Hub-managed Harness+Model capability profiles,
-- configurable Space-level default execution node (soft preference), semantic routing
-- columns on DAG steps, and persisted delegation attenuation bounds on matters.

CREATE TABLE IF NOT EXISTS capability_profiles (
    id TEXT NOT NULL,
    tenant_id TEXT NOT NULL REFERENCES tenants(id),
    name TEXT NOT NULL,
    harness_instance_id TEXT NOT NULL,
    model TEXT NOT NULL DEFAULT '',
    reasoning_effort TEXT NOT NULL DEFAULT '',
    tags_json TEXT NOT NULL DEFAULT '[]',
    when_to_use TEXT NOT NULL DEFAULT '',
    cost_tier TEXT NOT NULL DEFAULT 'medium' CHECK (cost_tier IN ('low', 'medium', 'high')),
    speed_tier TEXT NOT NULL DEFAULT 'medium' CHECK (speed_tier IN ('fast', 'medium', 'slow')),
    supports_vision INTEGER NOT NULL DEFAULT 0,
    fallback_ids_json TEXT NOT NULL DEFAULT '[]',
    priority INTEGER NOT NULL DEFAULT 100,
    is_default INTEGER NOT NULL DEFAULT 0,
    enabled INTEGER NOT NULL DEFAULT 1,
    created_at INTEGER NOT NULL,
    updated_at INTEGER NOT NULL,
    PRIMARY KEY (tenant_id, id)
);

CREATE INDEX IF NOT EXISTS idx_capability_profiles_tenant_priority
    ON capability_profiles(tenant_id, enabled, priority, id);

ALTER TABLE spaces ADD COLUMN default_node_id TEXT NOT NULL DEFAULT '';

ALTER TABLE steps ADD COLUMN capability_id TEXT NOT NULL DEFAULT '';
ALTER TABLE steps ADD COLUMN prefer_tags_json TEXT NOT NULL DEFAULT '[]';
ALTER TABLE steps ADD COLUMN preferred_node_id TEXT NOT NULL DEFAULT '';

-- Seed starter capability profiles once for any already-initialized tenant.
INSERT OR IGNORE INTO capability_profiles (
    id, tenant_id, name, harness_instance_id, model, reasoning_effort,
    tags_json, when_to_use, cost_tier, speed_tier, supports_vision,
    fallback_ids_json, priority, is_default, enabled, created_at, updated_at
)
SELECT
    'general-multimodal', t.id, '方案 · 文档 · 多模态', 'agy', '', '',
    '["general","architecture","docs","multimodal"]',
    '适合架构调研、技术方案设计、文档润色以及包含截图或视频的多模态理解。',
    'medium', 'medium', 1, '["deep-coding","strict-review"]', 10, 1, 1,
    CAST(unixepoch('now') * 1000000000 AS INTEGER),
    CAST(unixepoch('now') * 1000000000 AS INTEGER)
FROM tenants t;

INSERT OR IGNORE INTO capability_profiles (
    id, tenant_id, name, harness_instance_id, model, reasoning_effort,
    tags_json, when_to_use, cost_tier, speed_tier, supports_vision,
    fallback_ids_json, priority, is_default, enabled, created_at, updated_at
)
SELECT
    'deep-coding', t.id, '深度编码与重构', 'claude-code', '', '',
    '["coding","refactor","debug"]',
    '适合跨多文件功能开发、复杂上下文排错与结构重构。',
    'high', 'medium', 1, '["strict-review","general-multimodal"]', 20, 0, 1,
    CAST(unixepoch('now') * 1000000000 AS INTEGER),
    CAST(unixepoch('now') * 1000000000 AS INTEGER)
FROM tenants t;

INSERT OR IGNORE INTO capability_profiles (
    id, tenant_id, name, harness_instance_id, model, reasoning_effort,
    tags_json, when_to_use, cost_tier, speed_tier, supports_vision,
    fallback_ids_json, priority, is_default, enabled, created_at, updated_at
)
SELECT
    'strict-review', t.id, '严格评审 · 测试 · CLI', 'codex', '', '',
    '["review","testing","verification","cli"]',
    '适合严格代码评审、边界与并发测试补齐以及精准终端命令执行。',
    'medium', 'fast', 1, '["deep-coding","general-multimodal"]', 30, 0, 1,
    CAST(unixepoch('now') * 1000000000 AS INTEGER),
    CAST(unixepoch('now') * 1000000000 AS INTEGER)
FROM tenants t;
