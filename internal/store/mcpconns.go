package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

// ---- MCP connections ----
//
// A user's connections to remote MCP servers (internal/mcpext). Their
// client secret and tokens are sealed with the hub's secret key; a Dash
// without one keeps none (CanSeal).

// MCP connection statuses.
const (
	MCPPending   = "pending"   // the sign-in isn't finished
	MCPConnected = "connected" // it has tokens
	MCPSignIn    = "signin"    // a new sign-in is needed (refresh failed, or tokens cleared)
)

// MCPMeta is what a connection keeps that isn't secret.
type MCPMeta struct {
	Resource      string   `json:"resource,omitempty"` // RFC 8707 resource the tokens are for
	Issuer        string   `json:"issuer,omitempty"`
	AuthURL       string   `json:"authorization_endpoint,omitempty"`
	TokenURL      string   `json:"token_endpoint,omitempty"`
	RegisterURL   string   `json:"registration_endpoint,omitempty"`
	RevokeURL     string   `json:"revocation_endpoint,omitempty"`
	Scopes        []string `json:"scopes,omitempty"`
	ClientID      string   `json:"client_id,omitempty"`
	Registered    bool     `json:"registered,omitempty"`  // ClientID came from dynamic client registration
	AuthMethod    string   `json:"auth_method,omitempty"` // token endpoint auth: none, client_secret_post or client_secret_basic
	RedirectURI   string   `json:"redirect_uri,omitempty"`
	LastRefreshed int64    `json:"last_refreshed,omitempty"`
	// Org is the org the user worked in when they connected it: its
	// audit log gets the connection's events.
	Org int64 `json:"org,omitempty"`
}

// MCPConnection is one of a user's MCP servers. Its secrets are in the
// clear here: they never go to the browser (the JSON leaves them out).
type MCPConnection struct {
	ID           string    `json:"id"`
	UserID       int64     `json:"-"`
	Name         string    `json:"name"`
	URL          string    `json:"url"`
	Transport    string    `json:"transport"`
	Status       string    `json:"status"`
	Error        string    `json:"error,omitempty"`
	Meta         MCPMeta   `json:"-"`
	ClientSecret string    `json:"-"`
	AccessToken  string    `json:"-"`
	RefreshToken string    `json:"-"`
	Expires      time.Time `json:"expires,omitzero"`
	Created      time.Time `json:"created"`
	Updated      time.Time `json:"updated"`
}

func mcpContext(col, id string) string { return "mcp_connections." + col + ":" + id }

const mcpCols = `id, user_id, name, url, transport, status, error, meta, client_secret, access_token, refresh_token, expires_at, created_at, updated_at`

// CanSeal reports whether this store seals secrets (it has the hub's secret key).
func (s *Store) CanSeal() bool { return s.sealer != nil }

func (s *Store) scanMCP(row scanner) (MCPConnection, error) {
	var c MCPConnection
	var meta string
	var exp, created, updated int64
	err := row.Scan(&c.ID, &c.UserID, &c.Name, &c.URL, &c.Transport, &c.Status, &c.Error, &meta,
		&c.ClientSecret, &c.AccessToken, &c.RefreshToken, &exp, &created, &updated)
	if err != nil {
		return c, err
	}
	_ = json.Unmarshal([]byte(meta), &c.Meta)
	c.Expires, c.Created, c.Updated = unixOrZero(exp), time.Unix(created, 0).UTC(), time.Unix(updated, 0).UTC()
	if err := s.openOrMark(sealed{&c.ClientSecret, mcpContext("client_secret", c.ID)},
		sealed{&c.AccessToken, mcpContext("access_token", c.ID)}, sealed{&c.RefreshToken, mcpContext("refresh_token", c.ID)}); err != nil {
		c.Status, c.Error = MCPSignIn, "Dash can't read this connection's tokens any more (the secret key changed): reconnect it"
	}
	return c, nil
}

// MCPConnections are user's MCP connections, oldest first.
func (s *Store) MCPConnections(user int64) ([]MCPConnection, error) {
	return queryAll(s.db, s.scanMCP, "SELECT "+mcpCols+" FROM mcp_connections WHERE user_id = ? ORDER BY created_at, id", user)
}

// MCPExpiring are the connected connections whose access token expires
// before t and that have a refresh token.
func (s *Store) MCPExpiring(t time.Time) ([]MCPConnection, error) {
	return queryAll(s.db, s.scanMCP, "SELECT "+mcpCols+` FROM mcp_connections
		WHERE status = ? AND refresh_token != '' AND expires_at > 0 AND expires_at < ? ORDER BY expires_at`, MCPConnected, t.Unix())
}

// MCPConnection is connection id.
func (s *Store) MCPConnection(id string) (MCPConnection, error) {
	c, err := s.scanMCP(s.db.QueryRow("SELECT "+mcpCols+" FROM mcp_connections WHERE id = ?", id))
	if errors.Is(err, sql.ErrNoRows) {
		return c, ErrNotFound
	}
	return c, err
}

// SaveMCPConnection adds c (a new id when it has none) or replaces it,
// sealing its secrets. It refuses without a secret key: tokens are never
// stored in the clear.
func (s *Store) SaveMCPConnection(c MCPConnection) (MCPConnection, error) {
	if s.sealer == nil {
		return c, ErrNoSealer
	}
	now := time.Now().UTC().Truncate(time.Second)
	if c.ID == "" {
		c.ID = NewID()
		c.Created = now
	}
	if c.Transport == "" {
		c.Transport = "http"
	}
	c.Updated = now
	meta, err := json.Marshal(c.Meta)
	if err != nil {
		return c, err
	}
	var secrets [3]string
	for i, x := range []struct{ col, v string }{{"client_secret", c.ClientSecret}, {"access_token", c.AccessToken}, {"refresh_token", c.RefreshToken}} {
		if secrets[i], err = s.seal(x.v, mcpContext(x.col, c.ID)); err != nil {
			return c, err
		}
	}
	_, err = s.db.Exec(`INSERT INTO mcp_connections (`+mcpCols+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (id) DO UPDATE SET name = excluded.name, url = excluded.url, transport = excluded.transport,
			status = excluded.status, error = excluded.error, meta = excluded.meta, client_secret = excluded.client_secret,
			access_token = excluded.access_token, refresh_token = excluded.refresh_token, expires_at = excluded.expires_at,
			updated_at = excluded.updated_at`,
		c.ID, c.UserID, c.Name, c.URL, c.Transport, c.Status, c.Error, string(meta), secrets[0], secrets[1], secrets[2],
		zeroOrUnix(c.Expires), c.Created.Unix(), c.Updated.Unix())
	return c, err
}

// DeleteMCPConnection deletes connection id.
func (s *Store) DeleteMCPConnection(id string) error {
	res, err := s.db.Exec("DELETE FROM mcp_connections WHERE id = ?", id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// clearMCPTokens drops every MCP connection's tokens (incident response:
// the secret key that sealed them may have leaked): each needs a new
// sign-in. It returns how many had tokens.
func clearMCPTokens(tx *sql.Tx) (int, error) {
	res, err := tx.Exec(`UPDATE mcp_connections SET access_token = '', refresh_token = '', expires_at = 0, status = ?,
		error = 'Its tokens were cleared by incident response: reconnect it.' WHERE access_token != '' OR refresh_token != ''`, MCPSignIn)
	if err != nil {
		return 0, err
	}
	return count(res), nil
}
