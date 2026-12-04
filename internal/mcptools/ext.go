package mcptools

import (
	"context"
	"strings"
	"time"
)

// ExtPath is where Dash serves a run's calls to one of its user's remote
// MCP servers: ExtPath + the connection's id (internal/mcpext), with the
// run's board token.
const ExtPath = "/mcp/ext/"

// ExtPrefix starts the name of every remote MCP server in a run's MCP
// config, so none can take the place of Dash's own (ServerName and the
// permission prompts' server).
const ExtPrefix = "ext_"

// ExtServer is one of the remote MCP servers a run may use: its
// connection id and its name in the run's MCP config.
type ExtServer struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// Lookup is the scope of a board token, while its run lasts.
func (t *Tokens) Lookup(token string) (Scope, bool) {
	if t == nil {
		return Scope{}, false
	}
	return t.m.Lookup(token)
}

// extTimeout bounds listing a run's remote MCP servers (on a runner, an
// answer from the hub): the run starts without them rather than wait.
const extTimeout = 10 * time.Second

// ExtServers are the MCP config entries of the remote MCP servers the run
// with board token token may use (its user's: Ext decides), by name: each
// at baseURL + ExtPath + id, authenticated with the same token, so the
// run never holds the server's own token. None without Ext.
func (t *Tokens) ExtServers(ctx context.Context, token, baseURL string) map[string]any {
	if t == nil || t.Ext == nil || token == "" || baseURL == "" {
		return nil
	}
	sc, ok := t.Lookup(token)
	if !ok {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, extTimeout)
	defer cancel()
	out := map[string]any{}
	for _, s := range t.Ext(ctx, sc) {
		if !strings.HasPrefix(s.Name, ExtPrefix) || len(s.Name) == len(ExtPrefix) {
			continue // never in place of Dash's own
		}
		out[s.Name] = map[string]any{
			"type":    "http",
			"url":     strings.TrimRight(baseURL, "/") + ExtPath + s.ID,
			"headers": map[string]string{"Authorization": "Bearer " + token},
		}
	}
	return out
}
