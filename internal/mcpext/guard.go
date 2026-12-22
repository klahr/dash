// Package mcpext connects Dash users to remote MCP servers that sign in
// with OAuth, and lets their runs use them.
//
// The hub is the OAuth client: it finds the server's authorization server
// (protected-resource metadata, then authorization-server metadata, as the
// MCP authorization spec says), registers itself (dynamic client
// registration) or takes a client id the user gives, and runs the
// authorization-code flow with PKCE through the user's browser. It keeps
// the tokens per user and server, sealed with the hub's secret key, and
// refreshes them before they expire.
//
// Runs never see the tokens: their --mcp-config points at Dash's own
// /mcp/ext/{id} (with the run's board token), and Dash adds the upstream
// token as it passes the Streamable HTTP traffic on. On a runner that call
// goes to the hub (/runner/mcp/ext/{id}), which checks from its own records
// that the run is the connection owner's.
package mcpext

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/klahr/dash/internal/netutil"
)

// ErrPrivateAddress is a server URL (or an address one leads to) inside
// the network Dash runs in, when the admin hasn't allowed that.
var ErrPrivateAddress = errors.New("MCP servers on private, loopback or link-local addresses aren't allowed on this Dash")

// CheckURL checks a server URL a user gives: https, or http only to this
// computer when private addresses are allowed (development); no user info
// or fragment. Names that resolve inside are caught when dialling.
func CheckURL(raw string, allowPrivate bool) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" || u.User != nil || u.Fragment != "" {
		return nil, errors.New("enter the server's full URL, like https://mcp.example.com/mcp")
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	switch u.Scheme {
	case "https":
	case "http":
		if !allowPrivate || !netutil.LoopbackHost(host) {
			return nil, errors.New("the server's URL must start with https://")
		}
	default:
		return nil, errors.New("the server's URL must start with https://")
	}
	if !allowPrivate && netutil.BlockedHost(host) {
		return nil, ErrPrivateAddress
	}
	return u, nil
}

// checkEndpoint checks a URL a server's metadata names (an OAuth endpoint):
// as CheckURL, so metadata can't send Dash into its own network.
func checkEndpoint(raw string, allowPrivate bool) error {
	if raw == "" {
		return nil
	}
	if _, err := CheckURL(raw, allowPrivate); err != nil {
		return fmt.Errorf("%s: %w", raw, err)
	}
	return nil
}

// NewClient is the HTTP client Dash calls MCP and OAuth servers with:
// netutil.GuardedClient, which refuses blocked addresses unless
// allowPrivate. timeout 0 is none (a proxied stream).
func NewClient(timeout time.Duration, allowPrivate bool) *http.Client {
	blocked := ErrPrivateAddress
	if allowPrivate {
		blocked = nil
	}
	return netutil.GuardedClient(timeout, blocked)
}
