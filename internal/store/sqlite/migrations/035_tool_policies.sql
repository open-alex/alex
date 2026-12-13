CREATE TABLE tool_policies (
 tenant_id TEXT NOT NULL, owner_user_id TEXT NOT NULL, space_id TEXT NOT NULL,
 key TEXT NOT NULL, enabled INTEGER NOT NULL, nodes TEXT NOT NULL, version INTEGER NOT NULL,
 PRIMARY KEY(tenant_id,owner_user_id,space_id,key)
);
