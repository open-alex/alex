-- 014_agent_delegate_worker.sql: Explicit delegation wiring from Router (receptionist)
-- profiles to background Worker profiles so alex_open_matter / Front-Desk rules bind and
-- dispatch the designated Worker deterministically.

ALTER TABLE agent_profiles ADD COLUMN delegate_worker_id TEXT NOT NULL DEFAULT '';

UPDATE agent_profiles
SET delegate_worker_id = 'code-worker'
WHERE id = 'personal-alex'
  AND role = 'router'
  AND delegate_worker_id = ''
  AND EXISTS (
    SELECT 1 FROM agent_profiles w
    WHERE w.id = 'code-worker' AND w.role = 'worker' AND w.enabled = 1
  );
