CREATE TABLE external_agents (
 tenant_id TEXT NOT NULL,owner_user_id TEXT NOT NULL,space_id TEXT NOT NULL,
 id TEXT NOT NULL,name TEXT NOT NULL,endpoint TEXT NOT NULL,version TEXT NOT NULL,skills TEXT NOT NULL,
 retired INTEGER NOT NULL DEFAULT 0, enabled INTEGER NOT NULL DEFAULT 0, created_at INTEGER NOT NULL,
 PRIMARY KEY(tenant_id,owner_user_id,space_id,id)
);
CREATE UNIQUE INDEX active_agent_endpoint ON external_agents(tenant_id,owner_user_id,space_id,endpoint) WHERE retired=0;
CREATE TABLE agent_deliveries (
 tenant_id TEXT NOT NULL,owner_user_id TEXT NOT NULL,space_id TEXT NOT NULL,
 id TEXT NOT NULL,agent_id TEXT NOT NULL,digest TEXT NOT NULL,body TEXT NOT NULL,
 remote_id TEXT NOT NULL DEFAULT '',state TEXT NOT NULL DEFAULT 'queued',result TEXT NOT NULL DEFAULT '',
 recorded INTEGER NOT NULL,
 PRIMARY KEY(tenant_id,owner_user_id,space_id,id),
 FOREIGN KEY(tenant_id,owner_user_id,space_id,agent_id)
 REFERENCES external_agents(tenant_id,owner_user_id,space_id,id)
);
CREATE INDEX agent_receipts ON agent_deliveries(tenant_id,owner_user_id,space_id,recorded DESC,id DESC);
