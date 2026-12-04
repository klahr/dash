package mcpext

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/klahr/dash/internal/mcptools"
	"github.com/klahr/dash/internal/store"
)

// Manager keeps users' MCP connections: it signs them in, refreshes their
// tokens and proxies their runs' calls.
type Manager struct {
	Store *store.Store
	// AllowPrivate lets servers (and the OAuth endpoints they name) be on
	// private, loopback and link-local addresses, and http on localhost.
	AllowPrivate bool
	// Audit adds an event to the audit log (r may be nil); nil: none.
	Audit func(r *http.Request, e store.AuthEvent)
	// Client calls OAuth endpoints and metadata; Proxy passes runs' MCP
	// traffic on (no timeout: a stream lasts). Nil: NewClient's.
	Client, Proxy *http.Client
	Now           func() time.Time

	once  sync.Once
	mu    sync.Mutex
	flows map[string]pending     // by state
	locks map[string]*sync.Mutex // by connection, while refreshing
}

// pending is a sign-in under way, bound to the browser session that
// started it.
type pending struct {
	Flow
	User    int64
	Session string
	Conn    string
	Expires time.Time
}

// flowTTL is how long a sign-in may take.
const flowTTL = 15 * time.Minute

// refreshBefore is how long before its access token expires a connection
// is refreshed.
const refreshBefore = 5 * time.Minute

func (m *Manager) init() {
	m.once.Do(func() {
		if m.Client == nil {
			m.Client = NewClient(20*time.Second, m.AllowPrivate)
		}
		if m.Proxy == nil {
			m.Proxy = NewClient(0, m.AllowPrivate)
		}
		if m.Now == nil {
			m.Now = time.Now
		}
		m.flows = map[string]pending{}
		m.locks = map[string]*sync.Mutex{}
	})
}

func (m *Manager) audit(r *http.Request, user int64, kind string, c store.MCPConnection, detail string) {
	if m.Audit == nil {
		return
	}
	d := c.Name + " (" + hostOf(c.URL) + ")"
	if detail != "" {
		d += ": " + detail
	}
	m.Audit(r, store.AuthEvent{OrgID: c.Meta.Org, UserID: user, Actor: user, Kind: kind, Detail: clip(d)})
}

func hostOf(raw string) string {
	if u, err := url.Parse(raw); err == nil {
		return u.Host
	}
	return raw
}

// ErrNeedsClient asks the user for a client id: the server has no dynamic
// client registration. RedirectURI is the one to register there.
type ErrNeedsClient struct{ RedirectURI string }

func (e *ErrNeedsClient) Error() string { return ErrNoRegistration.Error() }

// ErrNotFound is a connection that isn't the user's (or is gone).
var ErrNotFound = errors.New("no such MCP server connection")

// ConnectRequest is a new connection a user asks for.
type ConnectRequest struct {
	User        int64
	Org         int64  // the org they work in (its audit log gets the events)
	Session     string // the browser session the sign-in is bound to
	URL         string
	Name        string // "" for one made from the URL
	ClientID    string // for a server without dynamic client registration
	Secret      string
	RedirectURI string // Dash's callback, on the host the browser uses
}

// Connect adds a connection and starts its sign-in: it returns the URL to
// send the browser to ("" when the server needs no sign-in).
func (m *Manager) Connect(ctx context.Context, r *http.Request, q ConnectRequest) (store.MCPConnection, string, error) {
	m.init()
	if !m.Available() {
		return store.MCPConnection{}, "", errors.New("this Dash has no secret key to keep MCP tokens encrypted with (DASH_SECRET_KEY)")
	}
	if q.Session == "" {
		return store.MCPConnection{}, "", errors.New("connect MCP servers from a browser session")
	}
	u, err := CheckURL(q.URL, m.AllowPrivate)
	if err != nil {
		return store.MCPConnection{}, "", err
	}
	d, err := Discover(ctx, m.Client, u.String(), m.AllowPrivate)
	if err != nil {
		return store.MCPConnection{}, "", err
	}
	name := strings.TrimSpace(q.Name)
	if name == "" {
		name = NameFor(u)
	}
	if len(name) > 60 {
		name = name[:60]
	}
	c := store.MCPConnection{UserID: q.User, Name: name, URL: u.String(), Status: store.MCPPending, Meta: d.Meta()}
	c.Meta.Org = q.Org
	if d.NoAuthNeeded {
		c.Status = store.MCPConnected
		if c, err = m.Store.SaveMCPConnection(c); err != nil {
			return c, "", err
		}
		m.audit(r, q.User, "mcp.connect", c, "no sign-in needed")
		return c, "", nil
	}
	if err := m.setClient(ctx, &c, d, q.ClientID, q.Secret, q.RedirectURI); err != nil {
		return c, "", err
	}
	if c, err = m.Store.SaveMCPConnection(c); err != nil {
		return c, "", err
	}
	to, err := m.startFlow(c, q.User, q.Session, q.RedirectURI)
	return c, to, err
}

// setClient sets how c's Dash is registered: the client id given, else a
// new dynamic registration.
func (m *Manager) setClient(ctx context.Context, c *store.MCPConnection, d Discovery, id, secret, redirectURI string) error {
	c.Meta.RedirectURI = redirectURI
	if id = strings.TrimSpace(id); id != "" {
		c.Meta.ClientID, c.ClientSecret, c.Meta.Registered = id, strings.TrimSpace(secret), false
		c.Meta.AuthMethod = "none"
		if c.ClientSecret != "" {
			c.Meta.AuthMethod = "client_secret_post"
			if len(d.AuthMethods) > 0 && !slices.Contains(d.AuthMethods, "client_secret_post") && slices.Contains(d.AuthMethods, "client_secret_basic") {
				c.Meta.AuthMethod = "client_secret_basic"
			}
		}
		return nil
	}
	cl, err := Register(ctx, m.Client, d, redirectURI)
	if errors.Is(err, ErrNoRegistration) {
		return &ErrNeedsClient{RedirectURI: redirectURI}
	}
	if err != nil {
		return err
	}
	c.Meta.ClientID, c.ClientSecret, c.Meta.AuthMethod, c.Meta.Registered = cl.ID, cl.Secret, cl.AuthMethod, true
	return nil
}

// Reconnect starts a new sign-in for user's connection id. Its server's
// metadata is read again; a client Dash registered is registered again
// when the redirect URI changed (another host).
func (m *Manager) Reconnect(ctx context.Context, user int64, session, id, redirectURI string) (string, error) {
	m.init()
	if session == "" {
		return "", errors.New("reconnect MCP servers from a browser session")
	}
	c, err := m.own(user, id)
	if err != nil {
		return "", err
	}
	d, err := Discover(ctx, m.Client, c.URL, m.AllowPrivate)
	if err != nil {
		return "", err
	}
	if d.NoAuthNeeded {
		org := c.Meta.Org
		c.Status, c.Error, c.Meta = store.MCPConnected, "", d.Meta()
		c.Meta.Org = org
		_, err := m.Store.SaveMCPConnection(c)
		return "", err
	}
	old := c.Meta
	c.Meta = d.Meta()
	c.Meta.Org = old.Org
	if old.ClientID != "" && (!old.Registered || old.RedirectURI == redirectURI) {
		c.Meta.ClientID, c.Meta.Registered, c.Meta.AuthMethod, c.Meta.RedirectURI = old.ClientID, old.Registered, old.AuthMethod, old.RedirectURI
		if !old.Registered {
			c.Meta.RedirectURI = redirectURI
		}
	} else if err := m.setClient(ctx, &c, d, "", "", redirectURI); err != nil {
		return "", err
	}
	if c, err = m.Store.SaveMCPConnection(c); err != nil {
		return "", err
	}
	return m.startFlow(c, user, session, c.Meta.RedirectURI)
}

func (m *Manager) startFlow(c store.MCPConnection, user int64, session, redirectURI string) (string, error) {
	f := NewFlow(redirectURI)
	to, err := AuthCodeURL(c.Meta, f)
	if err != nil {
		return "", err
	}
	now := m.Now()
	m.mu.Lock()
	for k, p := range m.flows {
		if now.After(p.Expires) {
			delete(m.flows, k)
		}
	}
	m.flows[f.State] = pending{Flow: f, User: user, Session: session, Conn: c.ID, Expires: now.Add(flowTTL)}
	m.mu.Unlock()
	return to, nil
}

// ErrBadState is a callback whose state isn't a sign-in this browser
// session started (or it took too long).
var ErrBadState = errors.New("this sign-in wasn't started here, or took too long: start it again from Account → MCP servers")

// Finish completes a sign-in from its callback (the query of the redirect
// to Dash): the state must be one user's browser session started.
func (m *Manager) Finish(ctx context.Context, r *http.Request, user int64, session string, q url.Values) (store.MCPConnection, error) {
	m.init()
	state := q.Get("state")
	m.mu.Lock()
	p, ok := m.flows[state]
	if ok && p.User == user && p.Session == session && session != "" {
		delete(m.flows, state) // used once
	} else {
		ok = false
	}
	m.mu.Unlock()
	if !ok || state == "" || m.Now().After(p.Expires) {
		return store.MCPConnection{}, ErrBadState
	}
	c, err := m.own(user, p.Conn)
	if err != nil {
		return c, err
	}
	if e := q.Get("error"); e != "" {
		msg := e
		if d := q.Get("error_description"); d != "" {
			msg += ": " + d
		}
		c.Error = clip("The sign-in failed: " + msg)
		_, _ = m.Store.SaveMCPConnection(c)
		return c, errors.New(c.Error)
	}
	code := q.Get("code")
	if code == "" {
		return c, errors.New("the server sent no authorization code")
	}
	t, err := Exchange(ctx, m.Client, c.Meta, c.ClientSecret, p.Flow, code, m.Now())
	if err != nil {
		c.Error = clip("The sign-in failed: " + err.Error())
		_, _ = m.Store.SaveMCPConnection(c)
		return c, errors.New(c.Error)
	}
	c.AccessToken, c.RefreshToken, c.Expires = t.Access, t.Refresh, t.Expires
	c.Status, c.Error = store.MCPConnected, ""
	c.Meta.LastRefreshed = m.Now().Unix()
	if c, err = m.Store.SaveMCPConnection(c); err != nil {
		return c, err
	}
	m.audit(r, user, "mcp.connect", c, "")
	return c, nil
}

// own is connection id, if it is user's.
func (m *Manager) own(user int64, id string) (store.MCPConnection, error) {
	c, err := m.Store.MCPConnection(id)
	if errors.Is(err, store.ErrNotFound) || (err == nil && c.UserID != user) || user == 0 {
		return store.MCPConnection{}, ErrNotFound
	}
	return c, err
}

// List is user's connections.
func (m *Manager) List(user int64) ([]store.MCPConnection, error) {
	return m.Store.MCPConnections(user)
}

// Remove revokes the tokens of user's connection id where its server
// supports that, and deletes it.
func (m *Manager) Remove(ctx context.Context, r *http.Request, user int64, id string) error {
	m.init()
	c, err := m.own(user, id)
	if err != nil {
		return err
	}
	for _, x := range []struct{ tok, hint string }{{c.RefreshToken, "refresh_token"}, {c.AccessToken, "access_token"}} {
		if err := Revoke(ctx, m.Client, c.Meta, c.ClientSecret, x.tok, x.hint); err != nil {
			slog.Info("mcp: revoking a token failed", "connection", c.ID, "server", hostOf(c.URL), "err", err)
		}
	}
	if err := m.Store.DeleteMCPConnection(c.ID); err != nil {
		return err
	}
	m.audit(r, user, "mcp.remove", c, "")
	return nil
}

// Server is a connection as a run gets it.
type Server struct {
	ID   string `json:"id"`
	Name string `json:"name"` // its name in the run's --mcp-config (ServerKey)
}

// Servers are user's connections a run can use (connected ones), named
// for the run's MCP config.
func (m *Manager) Servers(user int64) ([]Server, error) {
	cs, err := m.Store.MCPConnections(user)
	if err != nil {
		return nil, err
	}
	out := []Server{}
	used := map[string]bool{}
	for _, c := range cs {
		if c.Status != store.MCPConnected {
			continue
		}
		key := ServerKey(c.Name)
		for i := 2; used[key]; i++ {
			key = fmt.Sprintf("%s_%d", ServerKey(c.Name), i)
		}
		used[key] = true
		out = append(out, Server{ID: c.ID, Name: key})
	}
	return out, nil
}

// ServerPrefix starts every connection's name in a run's MCP config: it
// can't clash with Dash's own servers (dash_board, dash_permissions).
const ServerPrefix = mcptools.ExtPrefix

var notSlug = regexp.MustCompile(`[^a-z0-9]+`)

// ServerKey is the run's MCP config name of a connection named name.
func ServerKey(name string) string {
	s := strings.Trim(notSlug.ReplaceAllString(strings.ToLower(name), "_"), "_")
	if len(s) > 40 {
		s = s[:40]
	}
	if s == "" {
		s = "server"
	}
	return ServerPrefix + s
}

// NameFor is the name of a server at u: its host without www., mcp., api.
// and its top-level domain (mcp.example.com: example).
func NameFor(u *url.URL) string {
	host := strings.ToLower(u.Hostname())
	parts := strings.Split(host, ".")
	for len(parts) > 2 && (parts[0] == "www" || parts[0] == "mcp" || parts[0] == "api") {
		parts = parts[1:]
	}
	if len(parts) >= 2 {
		parts = parts[:len(parts)-1]
	}
	return strings.Join(parts, ".")
}

// Token is a valid access token of c ("" for a server that needs none),
// refreshed when it expires within a minute (or force).
func (m *Manager) Token(ctx context.Context, c store.MCPConnection, force bool) (string, error) {
	m.init()
	if c.Status != store.MCPConnected {
		return "", errSignIn
	}
	if c.AccessToken == "" && c.RefreshToken == "" {
		return "", nil
	}
	if !force && c.AccessToken != "" && (c.Expires.IsZero() || c.Expires.After(m.Now().Add(time.Minute))) {
		return c.AccessToken, nil
	}
	c, err := m.refresh(ctx, c.ID, c.AccessToken)
	return c.AccessToken, err
}

var errSignIn = errors.New("this MCP server needs a new sign-in: reconnect it in Dash, under Account → MCP servers")

// refresh refreshes connection id's tokens, unless another call did since
// its access token was stale.
func (m *Manager) refresh(ctx context.Context, id, stale string) (store.MCPConnection, error) {
	m.mu.Lock()
	l := m.locks[id]
	if l == nil {
		l = &sync.Mutex{}
		m.locks[id] = l
	}
	m.mu.Unlock()
	l.Lock()
	defer l.Unlock()
	c, err := m.Store.MCPConnection(id)
	if err != nil {
		return c, err
	}
	if c.Status != store.MCPConnected {
		return c, errSignIn
	}
	if c.AccessToken != stale && c.AccessToken != "" {
		return c, nil // refreshed meanwhile
	}
	if c.RefreshToken == "" {
		return m.needSignIn(c, "Its access token expired and the server gave no refresh token.")
	}
	t, err := Refresh(ctx, m.Client, c.Meta, c.ClientSecret, c.RefreshToken, m.Now())
	if Refused(err) {
		return m.needSignIn(c, "Refreshing its token failed: "+err.Error())
	}
	if err != nil {
		slog.Info("mcp: refreshing a token failed; trying again later", "connection", c.ID, "server", hostOf(c.URL), "err", err)
		return c, fmt.Errorf("refreshing the MCP server's token: %w", err)
	}
	c.AccessToken, c.RefreshToken, c.Expires, c.Error = t.Access, t.Refresh, t.Expires, ""
	c.Meta.LastRefreshed = m.Now().Unix()
	return m.Store.SaveMCPConnection(c)
}

// needSignIn marks c as needing a new sign-in, without its tokens.
func (m *Manager) needSignIn(c store.MCPConnection, why string) (store.MCPConnection, error) {
	c.Status, c.Error = store.MCPSignIn, clip(why)
	c.AccessToken, c.RefreshToken, c.Expires = "", "", time.Time{}
	if _, err := m.Store.SaveMCPConnection(c); err != nil {
		return c, err
	}
	slog.Warn("mcp: a connection needs a new sign-in", "connection", c.ID, "server", hostOf(c.URL), "why", why)
	m.audit(nil, c.UserID, "mcp.refresh_failed", c, why)
	return c, errSignIn
}

// RefreshDue refreshes the connections whose tokens expire soon.
func (m *Manager) RefreshDue(ctx context.Context) {
	m.init()
	cs, err := m.Store.MCPExpiring(m.Now().Add(refreshBefore))
	if err != nil {
		slog.Warn("mcp: list connections to refresh", "err", err)
		return
	}
	for _, c := range cs {
		if ctx.Err() != nil {
			return
		}
		_, _ = m.refresh(ctx, c.ID, c.AccessToken)
	}
}

// Run refreshes tokens before they expire, every minute until ctx ends.
func (m *Manager) Run(ctx context.Context) {
	t := time.NewTicker(time.Minute)
	defer t.Stop()
	for {
		m.RefreshDue(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// Available reports whether connections can be made: tokens are only
// kept sealed with the hub's secret key.
func (m *Manager) Available() bool { return m.Store != nil && m.Store.CanSeal() }
