-- 007_session_token_link.sql
-- Links browser sessions to the issuing access_token so revoking an access token
-- atomically cascades and invalidates every cached browser session minted from it.
-- Also records lightweight client metadata (user_agent, client_ip) for session audit/revocation.

ALTER TABLE sessions ADD COLUMN access_token_id TEXT REFERENCES access_tokens(id);
ALTER TABLE sessions ADD COLUMN user_agent TEXT NOT NULL DEFAULT '';
ALTER TABLE sessions ADD COLUMN client_ip TEXT NOT NULL DEFAULT '';

CREATE INDEX IF NOT EXISTS idx_sessions_token ON sessions (tenant_id, access_token_id, revoked_at);
CREATE INDEX IF NOT EXISTS idx_access_tokens_scope ON access_tokens (tenant_id, user_id, created_at DESC);
