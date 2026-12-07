package mcpext

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/klahr/dash/internal/store"
)

const redirect = "https://dash.example.com/api/account/mcp-servers/callback"

func TestCheckURL(t *testing.T) {
	for _, c := range []struct {
		url   string
		allow bool
		ok    bool
	}{
		{"https://mcp.example.com/mcp", false, true},
		{"http://mcp.example.com/mcp", false, false},
		{"http://localhost:8080/mcp", false, false},
		{"http://localhost:8080/mcp", true, true},
		{"http://mcp.example.com/mcp", true, false}, // http only to this computer
		{"https://127.0.0.1/mcp", false, false},
		{"https://10.0.0.5/mcp", false, false},
		{"https://169.254.169.254/latest", false, false},
		{"https://[::1]/mcp", false, false},
		{"https://user:pw@mcp.example.com/mcp", false, false},
		{"ftp://mcp.example.com/", false, false},
		{"mcp.example.com", false, false},
	} {
		_, err := CheckURL(c.url, c.allow)
		if (err == nil) != c.ok {
			t.Errorf("CheckURL(%q, %v) = %v, want ok %v", c.url, c.allow, err, c.ok)
		}
	}
}

func TestClientRefusesPrivateAddresses(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer srv.Close()
	_, err := NewClient(5*time.Second, false).Get(srv.URL) // 127.0.0.1: blocked when dialled
	if !errors.Is(err, ErrPrivateAddress) {
		t.Fatalf("Get(loopback) = %v, want ErrPrivateAddress", err)
	}
	if res, err := NewClient(5*time.Second, true).Get(srv.URL); err != nil {
		t.Fatalf("allowed: %v", err)
	} else {
		res.Body.Close()
	}
}

func TestDiscover(t *testing.T) {
	ctx, client := context.Background(), NewClient(5*time.Second, true)
	t.Run("401 names the metadata", func(t *testing.T) {
		f := newFake(t)
		d, err := Discover(ctx, client, f.mcpURL(), true)
		if err != nil {
			t.Fatal(err)
		}
		if d.Resource != f.mcpURL() || d.Issuer != f.URL || d.AuthURL != f.URL+"/authorize" || d.TokenURL != f.URL+"/token" ||
			d.RegisterURL != f.URL+"/register" || d.RevokeURL != f.URL+"/revoke" || d.FromWellKnown {
			t.Fatalf("Discover = %+v", d)
		}
		if strings.Join(d.Scopes, " ") != "read write" {
			t.Errorf("scopes = %v, want the protected resource's", d.Scopes)
		}
	})
	t.Run("well-known place", func(t *testing.T) {
		f := newFake(t)
		f.headerPRM = false
		d, err := Discover(ctx, client, f.mcpURL(), true)
		if err != nil || !d.FromWellKnown || d.TokenURL != f.URL+"/token" {
			t.Fatalf("Discover = %+v, %v", d, err)
		}
	})
	t.Run("no metadata: default endpoints", func(t *testing.T) {
		f := newFake(t)
		f.headerPRM, f.noPRM = false, true
		d, err := Discover(ctx, client, f.mcpURL(), true)
		if err != nil || d.AuthURL != f.URL+"/authorize" || d.RegisterURL != f.URL+"/register" {
			t.Fatalf("Discover = %+v, %v", d, err)
		}
	})
	t.Run("metadata of another resource", func(t *testing.T) {
		f := newFake(t)
		if _, err := Discover(ctx, client, f.URL+"/other", true); err == nil {
			t.Fatal("metadata for /mcp taken for /other")
		}
	})
	t.Run("private addresses refused", func(t *testing.T) {
		f := newFake(t)
		if _, err := Discover(ctx, client, f.mcpURL(), false); err == nil {
			t.Fatal("a loopback server was discovered without AllowPrivate")
		}
	})
}

// publicMetadata is what a server at https://example.com publishes about
// its sign-in, for TestDiscoverMetadataChecks to bend one field of.
type publicMetadata struct {
	resourceMetadata string // the 401's resource_metadata
	authServer       string // authorization_servers[0]
	issuer           string
	tokenEndpoint    string
	pkce             []string // code_challenge_methods_supported
}

// TestDiscoverMetadataChecks runs Discover without allowPrivate against a
// server that looks public (https://example.com, though the test client
// dials it on loopback), so the checks on the URLs its metadata names are
// what refuses it.
func TestDiscoverMetadataChecks(t *testing.T) {
	const origin = "https://example.com" // in httptest's certificate
	good := publicMetadata{
		resourceMetadata: origin + "/.well-known/oauth-protected-resource/mcp",
		authServer:       origin,
		issuer:           origin,
		tokenEndpoint:    origin + "/token",
		pkce:             []string{"S256"},
	}
	discover := func(t *testing.T, md publicMetadata) (Discovery, error) {
		t.Helper()
		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/mcp":
				w.Header().Set("WWW-Authenticate", `Bearer realm="fake", resource_metadata="`+md.resourceMetadata+`"`)
				http.Error(w, "unauthorized", http.StatusUnauthorized)
			case "/.well-known/oauth-protected-resource/mcp":
				writeJSON(w, map[string]any{"resource": origin + "/mcp", "authorization_servers": []string{md.authServer}})
			case "/.well-known/oauth-authorization-server":
				writeJSON(w, map[string]any{"issuer": md.issuer, "authorization_endpoint": origin + "/authorize",
					"token_endpoint": md.tokenEndpoint, "code_challenge_methods_supported": md.pkce})
			default:
				http.NotFound(w, r)
			}
		}))
		t.Cleanup(srv.Close)
		// Every request goes to srv, whatever host it names: a private
		// address Discover wrongly called would reach srv, not fail to dial.
		client := srv.Client()
		tr := client.Transport.(*http.Transport).Clone()
		tr.DialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, network, srv.Listener.Addr().String())
		}
		client.Transport, client.Timeout = tr, 5*time.Second
		return Discover(context.Background(), client, origin+"/mcp", false)
	}

	t.Run("public metadata", func(t *testing.T) {
		d, err := discover(t, good)
		if err != nil || d.TokenURL != good.tokenEndpoint || d.Issuer != origin {
			t.Fatalf("Discover = %+v, %v", d, err)
		}
	})
	for _, c := range []struct {
		name string
		bend func(*publicMetadata)
	}{
		{"resource_metadata on a private address", func(m *publicMetadata) {
			m.resourceMetadata = "https://10.0.0.1/.well-known/oauth-protected-resource"
		}},
		{"authorization server on loopback", func(m *publicMetadata) { m.authServer = "https://127.0.0.1" }},
		{"token endpoint on a link-local address", func(m *publicMetadata) { m.tokenEndpoint = "https://169.254.169.254/token" }},
	} {
		t.Run(c.name, func(t *testing.T) {
			md := good
			c.bend(&md)
			if _, err := discover(t, md); !errors.Is(err, ErrPrivateAddress) {
				t.Fatalf("Discover = %v, want ErrPrivateAddress", err)
			}
		})
	}
	t.Run("issuer mismatch", func(t *testing.T) {
		md := good
		md.issuer = "https://other.example.com"
		if _, err := discover(t, md); err == nil || !strings.Contains(err.Error(), "metadata is for") {
			t.Fatalf("Discover = %v, want the issuer refused", err)
		}
	})
	t.Run("no S256 PKCE", func(t *testing.T) {
		md := good
		md.pkce = []string{"plain"}
		if _, err := discover(t, md); err == nil || !strings.Contains(err.Error(), "S256") {
			t.Fatalf("Discover = %v, want PKCE without S256 refused", err)
		}
	})
}

func TestAuthParams(t *testing.T) {
	p := authParams(`Bearer realm="x", resource_metadata="https://a.example.com/.well-known/oauth-protected-resource", scope="a b", error=invalid_token`)
	if p["realm"] != "x" || p["resource_metadata"] != "https://a.example.com/.well-known/oauth-protected-resource" || p["scope"] != "a b" || p["error"] != "invalid_token" {
		t.Fatalf("authParams = %v", p)
	}
}

func TestRegister(t *testing.T) {
	f := newFake(t)
	ctx, client := context.Background(), NewClient(5*time.Second, true)
	d, err := Discover(ctx, client, f.mcpURL(), true)
	if err != nil {
		t.Fatal(err)
	}
	c, err := Register(ctx, client, d, redirect)
	if err != nil || c.ID == "" || !c.Registered || c.AuthMethod != "none" {
		t.Fatalf("Register = %+v, %v", c, err)
	}
	if f.clients[c.ID] != redirect {
		t.Errorf("registered redirect URIs = %v", f.clients)
	}
	d.RegisterURL = ""
	if _, err := Register(ctx, client, d, redirect); !errors.Is(err, ErrNoRegistration) {
		t.Fatalf("Register without an endpoint = %v", err)
	}
}

func TestConnectNeedsClientWithoutRegistration(t *testing.T) {
	m, _, user, _ := testManager(t)
	f := newFake(t)
	f.noRegister = true
	_, _, err := m.Connect(context.Background(), nil, ConnectRequest{User: user, Session: "s1", URL: f.mcpURL(), RedirectURI: redirect})
	var needs *ErrNeedsClient
	if !errors.As(err, &needs) || needs.RedirectURI != redirect {
		t.Fatalf("Connect = %v, want ErrNeedsClient", err)
	}
	// With a client id the user registered there, it signs in.
	f.clients["mine"] = redirect
	_, to, err := m.Connect(context.Background(), nil, ConnectRequest{User: user, Session: "s1", URL: f.mcpURL(), RedirectURI: redirect, ClientID: "mine"})
	if err != nil || !strings.Contains(to, "client_id=mine") {
		t.Fatalf("Connect with a client id = %q, %v", to, err)
	}
}

func TestConnectWithoutSecretKey(t *testing.T) {
	m, st, user, _ := testManager(t)
	st.SetSealer(nil)
	if _, _, err := m.Connect(context.Background(), nil, ConnectRequest{User: user, Session: "s", URL: "https://mcp.example.com/mcp"}); err == nil {
		t.Fatal("connected without a key to seal tokens with")
	}
}

// connect connects user to f through a whole sign-in, and returns the connection.
func connect(t *testing.T, m *Manager, f *fakeServer, user int64, session string) store.MCPConnection {
	t.Helper()
	ctx := context.Background()
	c, to, err := m.Connect(ctx, nil, ConnectRequest{User: user, Org: 1, Session: session, URL: f.mcpURL(), RedirectURI: redirect})
	if err != nil {
		t.Fatal(err)
	}
	if c.Status != store.MCPPending || to == "" {
		t.Fatalf("Connect = %+v, %q", c, to)
	}
	c, err = m.Finish(ctx, nil, user, session, signIn(t, to))
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestCallback(t *testing.T) {
	m, st, user, events := testManager(t)
	f := newFake(t)
	ctx := context.Background()
	_, to, err := m.Connect(ctx, nil, ConnectRequest{User: user, Org: 1, Session: "s1", URL: f.mcpURL(), RedirectURI: redirect})
	if err != nil {
		t.Fatal(err)
	}
	q := signIn(t, to)
	bad := url.Values{"code": {q.Get("code")}, "state": {"forged"}}
	if _, err := m.Finish(ctx, nil, user, "s1", bad); !errors.Is(err, ErrBadState) {
		t.Fatalf("Finish with a forged state = %v", err)
	}
	if _, err := m.Finish(ctx, nil, user, "another-session", q); !errors.Is(err, ErrBadState) {
		t.Fatalf("Finish in another session = %v", err)
	}
	if _, err := m.Finish(ctx, nil, user+1, "s1", q); !errors.Is(err, ErrBadState) {
		t.Fatalf("Finish by another user = %v", err)
	}
	// The state still works for its own session: the refusals didn't use it up.
	c, err := m.Finish(ctx, nil, user, "s1", q)
	if err != nil || c.Status != store.MCPConnected || c.AccessToken == "" || c.RefreshToken == "" {
		t.Fatalf("Finish = %+v, %v", c, err)
	}
	if _, err := m.Finish(ctx, nil, user, "s1", q); !errors.Is(err, ErrBadState) {
		t.Fatalf("Finish twice = %v", err)
	}
	if len(*events) != 1 || (*events)[0].Kind != "mcp.connect" || (*events)[0].OrgID != 1 {
		t.Errorf("audit = %+v", *events)
	}
	// Sealed at rest.
	var raw string
	if err := rawDB(t, st).QueryRow("SELECT access_token FROM mcp_connections WHERE id = ?", c.ID).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	if !store.IsSealed(raw) || strings.Contains(raw, c.AccessToken) {
		t.Fatalf("access token stored as %q", raw)
	}
}

func TestCallbackError(t *testing.T) {
	m, _, user, _ := testManager(t)
	f := newFake(t)
	ctx := context.Background()
	c, to, err := m.Connect(ctx, nil, ConnectRequest{User: user, Session: "s1", URL: f.mcpURL(), RedirectURI: redirect})
	if err != nil {
		t.Fatal(err)
	}
	u, _ := url.Parse(to)
	q := url.Values{"state": {u.Query().Get("state")}, "error": {"access_denied"}}
	if _, err := m.Finish(ctx, nil, user, "s1", q); err == nil {
		t.Fatal("a denied sign-in finished")
	}
	got, _ := m.Store.MCPConnection(c.ID)
	if got.Status != store.MCPPending || !strings.Contains(got.Error, "access_denied") {
		t.Fatalf("after a denied sign-in: %+v", got)
	}
}

func TestRefresh(t *testing.T) {
	m, st, user, events := testManager(t)
	f := newFake(t)
	c := connect(t, m, f, user, "s1")
	ctx := context.Background()
	now := time.Now()
	m.Now = func() time.Time { return now.Add(2 * time.Hour) } // past expiry
	m.RefreshDue(ctx)
	got, _ := st.MCPConnection(c.ID)
	if got.AccessToken == c.AccessToken || got.RefreshToken == c.RefreshToken || got.Status != store.MCPConnected {
		t.Fatalf("after refresh: %+v", got)
	}
	// Token refreshes on demand too, once for concurrent callers.
	m.Now = func() time.Time { return now.Add(4 * time.Hour) }
	tok, err := m.Token(ctx, got, false)
	if err != nil || tok == got.AccessToken {
		t.Fatalf("Token = %q, %v", tok, err)
	}
	// A refused refresh: a new sign-in is needed, and the audit log says so.
	f.failRefresh = true
	m.Now = func() time.Time { return now.Add(8 * time.Hour) }
	cur, _ := st.MCPConnection(c.ID)
	if _, err := m.Token(ctx, cur, false); err == nil {
		t.Fatal("Token after a refused refresh")
	}
	got, _ = st.MCPConnection(c.ID)
	if got.Status != store.MCPSignIn || got.AccessToken != "" || got.RefreshToken != "" || got.Error == "" {
		t.Fatalf("after a refused refresh: %+v", got)
	}
	if last := (*events)[len(*events)-1]; last.Kind != "mcp.refresh_failed" {
		t.Errorf("audit = %+v", *events)
	}
	if list, _ := m.Servers(user); len(list) != 0 {
		t.Errorf("runs get a connection that needs a sign-in: %v", list)
	}
}

func TestRemoveRevokes(t *testing.T) {
	m, st, user, events := testManager(t)
	f := newFake(t)
	c := connect(t, m, f, user, "s1")
	if err := m.Remove(context.Background(), nil, user+1, c.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("another user removed it: %v", err)
	}
	if err := m.Remove(context.Background(), nil, user, c.ID); err != nil {
		t.Fatal(err)
	}
	if len(f.revoked) != 2 {
		t.Errorf("revoked %v, want the refresh and access tokens", f.revoked)
	}
	if _, err := st.MCPConnection(c.ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("still there: %v", err)
	}
	if last := (*events)[len(*events)-1]; last.Kind != "mcp.remove" {
		t.Errorf("audit = %+v", *events)
	}
}

// redirect2 is Dash's callback on another host than redirect.
const redirect2 = "https://dash.example.dev/api/account/mcp-servers/callback"

// reconnect reconnects user's connection id in session s1 and returns the
// authorization URL and its query.
func reconnect(t *testing.T, m *Manager, user int64, id, redirectURI string) (string, url.Values) {
	t.Helper()
	to, err := m.Reconnect(context.Background(), user, "s1", id, redirectURI)
	if err != nil {
		t.Fatalf("Reconnect = %v", err)
	}
	u, err := url.Parse(to)
	if err != nil || to == "" {
		t.Fatalf("Reconnect URL = %q, %v", to, err)
	}
	return to, u.Query()
}

func TestReconnect(t *testing.T) {
	m, st, user, events := testManager(t)
	f := newFake(t)
	c := connect(t, m, f, user, "s1")
	ctx := context.Background()

	if _, err := m.Reconnect(ctx, user+1, "s1", c.ID, redirect); !errors.Is(err, ErrNotFound) {
		t.Fatalf("another user reconnected it: %v", err)
	}
	if _, err := m.Reconnect(ctx, 0, "s1", c.ID, redirect); !errors.Is(err, ErrNotFound) {
		t.Fatalf("no user reconnected it: %v", err)
	}
	if _, err := m.Reconnect(ctx, user, "", c.ID, redirect); err == nil {
		t.Fatal("reconnected without a browser session")
	}

	// The same redirect URI: the client Dash registered is used again.
	clients := len(f.clients)
	_, q := reconnect(t, m, user, c.ID, redirect)
	if q.Get("client_id") != c.Meta.ClientID || q.Get("redirect_uri") != redirect {
		t.Fatalf("Reconnect on the same host: %v, want client %q", q, c.Meta.ClientID)
	}
	if len(f.clients) != clients {
		t.Fatalf("registered again on the same host: %v", f.clients)
	}

	// Another host: a client Dash registered is registered again for it.
	to, q := reconnect(t, m, user, c.ID, redirect2)
	id := q.Get("client_id")
	if id == c.Meta.ClientID || f.clients[id] != redirect2 || q.Get("redirect_uri") != redirect2 || len(f.clients) != clients+1 {
		t.Fatalf("Reconnect on another host: %v, clients %v", q, f.clients)
	}
	got, _ := st.MCPConnection(c.ID)
	if got.Meta.ClientID != id || !got.Meta.Registered || got.Meta.RedirectURI != redirect2 || got.Meta.Org != 1 {
		t.Fatalf("after Reconnect: %+v", got.Meta)
	}

	// Its sign-in finishes as a first one does, in the org it was made in.
	got, err := m.Finish(ctx, nil, user, "s1", signIn(t, to))
	if err != nil || got.Status != store.MCPConnected || got.AccessToken == "" || got.AccessToken == c.AccessToken {
		t.Fatalf("Finish after Reconnect = %+v, %v", got, err)
	}
	if got.Meta.Org != 1 || got.Meta.ClientID != id {
		t.Fatalf("after the new sign-in: %+v", got.Meta)
	}
	if last := (*events)[len(*events)-1]; last.Kind != "mcp.connect" || last.OrgID != 1 {
		t.Errorf("audit = %+v", *events)
	}
}

func TestReconnectUserClient(t *testing.T) {
	m, st, user, _ := testManager(t)
	f := newFake(t)
	f.noRegister = true
	f.clients["mine"] = redirect
	ctx := context.Background()
	c, to, err := m.Connect(ctx, nil, ConnectRequest{User: user, Org: 1, Session: "s1", URL: f.mcpURL(), RedirectURI: redirect, ClientID: "mine"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.Finish(ctx, nil, user, "s1", signIn(t, to)); err != nil {
		t.Fatal(err)
	}
	// A client id the user gave is kept on another host too (it can't be
	// registered again), with Dash's callback there.
	_, q := reconnect(t, m, user, c.ID, redirect2)
	if q.Get("client_id") != "mine" || q.Get("redirect_uri") != redirect2 || len(f.clients) != 1 {
		t.Fatalf("Reconnect = %v, clients %v", q, f.clients)
	}
	got, _ := st.MCPConnection(c.ID)
	if got.Meta.ClientID != "mine" || got.Meta.Registered || got.Meta.RedirectURI != redirect2 || got.Meta.Org != 1 {
		t.Fatalf("after Reconnect: %+v", got.Meta)
	}
}

func TestReconnectNoAuthNeeded(t *testing.T) {
	m, st, user, _ := testManager(t)
	f := newFake(t)
	c := connect(t, m, f, user, "s1")
	c.Status, c.Error = store.MCPSignIn, "Its access token expired."
	if _, err := st.SaveMCPConnection(c); err != nil {
		t.Fatal(err)
	}
	// The server now answers without a sign-in: it is connected at once.
	f.mu.Lock()
	f.open = true
	f.mu.Unlock()
	to, err := m.Reconnect(context.Background(), user, "s1", c.ID, redirect)
	if err != nil || to != "" {
		t.Fatalf("Reconnect = %q, %v", to, err)
	}
	got, _ := st.MCPConnection(c.ID)
	if got.Status != store.MCPConnected || got.Error != "" || got.Meta.Org != 1 {
		t.Fatalf("after Reconnect: %+v", got)
	}
}

func TestServersNames(t *testing.T) {
	m, _, user, _ := testManager(t)
	f := newFake(t)
	connect(t, m, f, user, "s1")
	connect(t, m, f, user, "s1")
	list, err := m.Servers(user)
	if err != nil || len(list) != 2 || list[0].Name != "ext_127_0_0" || list[1].Name != "ext_127_0_0_2" {
		t.Fatalf("Servers = %+v, %v", list, err)
	}
	if ServerKey("dash_board") != "ext_dash_board" || ServerKey("!!") != "ext_server" {
		t.Errorf("ServerKey: %q %q", ServerKey("dash_board"), ServerKey("!!"))
	}
	u, _ := url.Parse("https://mcp.linear.app/sse")
	if NameFor(u) != "linear" {
		t.Errorf("NameFor = %q", NameFor(u))
	}
}

func TestProxy(t *testing.T) {
	m, st, user, _ := testManager(t)
	f := newFake(t)
	c := connect(t, m, f, user, "s1")

	post := func(user int64, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodPost, "/mcp/ext/"+c.ID, strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer the-runs-own-token")
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Accept", "application/json, text/event-stream")
		r.Header.Set("Cookie", "dash_session=x")
		w := httptest.NewRecorder()
		m.Serve(w, r, user, c.ID)
		return w
	}
	w := post(user, `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"echo":"tools/list"`) || w.Header().Get("Mcp-Session-Id") != "sess-1" {
		t.Fatalf("proxy = %d %q %v", w.Code, w.Body, w.Header())
	}
	if got := f.seen[len(f.seen)-1]; got != "Bearer "+c.AccessToken {
		t.Errorf("upstream got Authorization %q, want the connection's token, never the run's", got)
	}
	// Another user's run can't use it.
	if w := post(user+1, `{}`); w.Code != http.StatusNotFound {
		t.Fatalf("another user's run: %d %s", w.Code, w.Body)
	}
	// The server revoked the token early: refreshed once, and the call goes through.
	f.mu.Lock()
	delete(f.access, c.AccessToken)
	f.mu.Unlock()
	if w := post(user, `{"jsonrpc":"2.0","id":2,"method":"ping"}`); w.Code != http.StatusOK {
		t.Fatalf("after an early revocation: %d %s", w.Code, w.Body)
	}
	// A server event stream comes through.
	r := httptest.NewRequest(http.MethodGet, "/mcp/ext/"+c.ID, nil)
	r.Header.Set("Accept", "text/event-stream")
	rec := httptest.NewRecorder()
	cur, _ := st.MCPConnection(c.ID)
	m.Serve(rec, r, user, cur.ID)
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "text/event-stream" || !strings.Contains(rec.Body.String(), "notifications/ping") {
		t.Fatalf("stream = %d %v %q", rec.Code, rec.Header(), rec.Body)
	}
}

// TestIntegration runs a connection end to end against the fake server
// through a real HTTP listener: discovery, registration, the browser's
// sign-in, and a proxied MCP call.
func TestIntegration(t *testing.T) {
	m, _, user, _ := testManager(t)
	f := newFake(t)
	c := connect(t, m, f, user, "s1")
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		m.Serve(w, r, user, strings.TrimPrefix(r.URL.Path, "/mcp/ext/"))
	}))
	defer proxy.Close()
	req, _ := http.NewRequest(http.MethodPost, proxy.URL+"/mcp/ext/"+c.ID, strings.NewReader(`{"jsonrpc":"2.0","id":7,"method":"initialize"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	if res.StatusCode != http.StatusOK || !strings.Contains(string(b), `"id":7`) {
		t.Fatalf("proxied initialize = %s %s", res.Status, b)
	}
}

// A token endpoint that moves with a 307 or 308 gets the form again, and a
// revocation sends Accept: application/json as a token request does.
func TestPostFormRedirect(t *testing.T) {
	var accept string
	mux := http.NewServeMux()
	mux.HandleFunc("/old", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/new", http.StatusTemporaryRedirect)
	})
	mux.HandleFunc("/new", func(w http.ResponseWriter, r *http.Request) {
		accept = r.Header.Get("Accept")
		if err := r.ParseForm(); err != nil || r.PostForm.Get("refresh_token") != "r1" && r.PostForm.Get("token") != "t1" {
			http.Error(w, `{"error":"invalid_request"}`, http.StatusBadRequest)
			return
		}
		io.WriteString(w, `{"access_token":"a2","token_type":"Bearer"}`)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	m := store.MCPMeta{ClientID: "c1", TokenURL: srv.URL + "/old", RevokeURL: srv.URL + "/old"}
	tok, err := Refresh(context.Background(), srv.Client(), m, "", "r1", time.Now())
	if err != nil || tok.Access != "a2" || tok.Refresh != "r1" {
		t.Fatalf("Refresh = %+v, %v", tok, err)
	}
	if err := Revoke(context.Background(), srv.Client(), m, "", "t1", "access_token"); err != nil {
		t.Fatalf("Revoke = %v", err)
	}
	if accept != "application/json" {
		t.Errorf("Revoke's Accept = %q", accept)
	}
}
