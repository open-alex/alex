-- 018_node_specs.sql: Persist real OS identity, hardware totals, build version, and advertised
-- WebSocket capabilities reported by execution Nodes (older nodes keep safe zero/empty defaults).

ALTER TABLE nodes ADD COLUMN hostname TEXT NOT NULL DEFAULT '';
ALTER TABLE nodes ADD COLUMN os_version TEXT NOT NULL DEFAULT '';
ALTER TABLE nodes ADD COLUMN arch TEXT NOT NULL DEFAULT '';
ALTER TABLE nodes ADD COLUMN cpu_cores INTEGER NOT NULL DEFAULT 0;
ALTER TABLE nodes ADD COLUMN mem_total_bytes INTEGER NOT NULL DEFAULT 0;
ALTER TABLE nodes ADD COLUMN disk_total_bytes INTEGER NOT NULL DEFAULT 0;
ALTER TABLE nodes ADD COLUMN node_version TEXT NOT NULL DEFAULT '';
ALTER TABLE nodes ADD COLUMN node_commit TEXT NOT NULL DEFAULT '';
ALTER TABLE nodes ADD COLUMN capabilities_json TEXT NOT NULL DEFAULT '[]';
