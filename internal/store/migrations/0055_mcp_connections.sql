-- A user's connections to remote MCP servers (internal/mcpext): Dash is
-- the OAuth client, keeps the tokens (sealed with the hub's secret key) and
-- proxies their runs' calls, so the tokens never reach a runner.
-- transport is "http" (Streamable HTTP); stdio servers may come later.
-- meta is what isn't secret, as JSON: the OAuth endpoints, client id,
-- resource, scopes and redirect URI. status is pending (sign-in not
-- finished), connected or signin (a new sign-in is needed).
CREATE TABLE IF NOT EXISTS mcp_connections (
	id            TEXT PRIMARY KEY,
	user_id       INTEGER NOT NULL REFERENCES users (id) ON DELETE CASCADE,
	name          TEXT NOT NULL,
	url           TEXT NOT NULL,
	transport     TEXT NOT NULL DEFAULT 'http',
	status        TEXT NOT NULL,
	error         TEXT NOT NULL DEFAULT '',
	meta          TEXT NOT NULL DEFAULT '{}',
	client_secret TEXT NOT NULL DEFAULT '',
	access_token  TEXT NOT NULL DEFAULT '',
	refresh_token TEXT NOT NULL DEFAULT '',
	expires_at    INTEGER NOT NULL DEFAULT 0,
	created_at    INTEGER NOT NULL,
	updated_at    INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS mcp_connections_user ON mcp_connections (user_id);
