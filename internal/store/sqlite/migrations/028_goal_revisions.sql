CREATE TABLE goal_revisions (
 tenant_id TEXT NOT NULL, owner_user_id TEXT NOT NULL, space_id TEXT NOT NULL,
 goal_id TEXT NOT NULL, revision INTEGER NOT NULL CHECK(revision > 0),
 entry_id TEXT NOT NULL DEFAULT '', request_id TEXT NOT NULL, digest TEXT NOT NULL, snapshot TEXT NOT NULL,
 created_at INTEGER NOT NULL,
 PRIMARY KEY(tenant_id,owner_user_id,space_id,goal_id,revision)
);
CREATE INDEX goal_requests ON goal_revisions(tenant_id,owner_user_id,space_id,request_id);
CREATE INDEX goal_recent ON goal_revisions(tenant_id,owner_user_id,space_id,created_at DESC,goal_id DESC);
CREATE UNIQUE INDEX goal_shared_source ON goal_revisions(tenant_id,owner_user_id,space_id,goal_id,entry_id) WHERE entry_id <> '';
