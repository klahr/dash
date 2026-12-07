package mcpext

import (
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/klahr/dash/internal/auth"
	"github.com/klahr/dash/internal/store"
	"github.com/klahr/dash/internal/store/storetest"
)

// fakeServer is an MCP server with its own OAuth authorization server, on
// httptest: protected-resource and authorization-server metadata, dynamic
// client registration, the authorization-code flow with PKCE, refresh,
// revocation, and an MCP endpoint that wants a bearer token.
type fakeServer struct {
	*httptest.Server
	t *testing.T

	mu          sync.Mutex
	noRegister  bool              // no registration_endpoint
	noPRM       bool              // no protected-resource metadata at all
	headerPRM   bool              // the 401 names the metadata (else only the well-known place)
	failRefresh bool              // refresh_token grants get invalid_grant
	open        bool              // the MCP endpoint answers without a token
	clients     map[string]string // client id → redirect URI
	codes       map[string]fakeCode
	access      map[string]bool
	refresh     map[string]bool
	revoked     []string
	seen        []string // Authorization headers the MCP endpoint got
	n           int
	ttl         int64 // expires_in
}

type fakeCode struct{ client, redirect, challenge, resource string }

func newFake(t *testing.T) *fakeServer {
	f := &fakeServer{t: t, headerPRM: true, clients: map[string]string{}, codes: map[string]fakeCode{},
		access: map[string]bool{}, refresh: map[string]bool{}, ttl: 3600}
	f.Server = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.Close)
	return f
}

func (f *fakeServer) mcpURL() string { return f.URL + "/mcp" }

func (f *fakeServer) next(prefix string) string {
	f.n++
	return fmt.Sprintf("%s-%d", prefix, f.n)
}

func (f *fakeServer) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	switch r.URL.Path {
	case "/.well-known/oauth-protected-resource/mcp":
		if f.noPRM {
			http.NotFound(w, r)
			return
		}
		writeJSON(w, map[string]any{"resource": f.mcpURL(), "authorization_servers": []string{f.URL}, "scopes_supported": []string{"read", "write"}})
	case "/.well-known/oauth-authorization-server":
		if f.noPRM {
			http.NotFound(w, r)
			return
		}
		md := map[string]any{"issuer": f.URL, "authorization_endpoint": f.URL + "/authorize", "token_endpoint": f.URL + "/token",
			"revocation_endpoint": f.URL + "/revoke", "code_challenge_methods_supported": []string{"S256"}}
		if !f.noRegister {
			md["registration_endpoint"] = f.URL + "/register"
		}
		writeJSON(w, md)
	case "/register":
		var req struct {
			RedirectURIs []string `json:"redirect_uris"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		if f.noRegister || len(req.RedirectURIs) != 1 {
			http.Error(w, "no", http.StatusBadRequest)
			return
		}
		id := f.next("client")
		f.clients[id] = req.RedirectURIs[0]
		w.WriteHeader(http.StatusCreated)
		writeJSON(w, map[string]any{"client_id": id})
	case "/authorize":
		q := r.URL.Query()
		redirect, ok := f.clients[q.Get("client_id")]
		if !ok || redirect != q.Get("redirect_uri") || q.Get("code_challenge_method") != "S256" || q.Get("resource") != f.mcpURL() {
			http.Error(w, "bad authorization request", http.StatusBadRequest)
			return
		}
		code := f.next("code")
		f.codes[code] = fakeCode{client: q.Get("client_id"), redirect: redirect, challenge: q.Get("code_challenge"), resource: q.Get("resource")}
		http.Redirect(w, r, redirect+"?code="+code+"&state="+url.QueryEscape(q.Get("state")), http.StatusFound)
	case "/token":
		_ = r.ParseForm()
		switch r.Form.Get("grant_type") {
		case "authorization_code":
			c, ok := f.codes[r.Form.Get("code")]
			delete(f.codes, r.Form.Get("code"))
			sum := sha256.Sum256([]byte(r.Form.Get("code_verifier")))
			if !ok || c.client != r.Form.Get("client_id") || c.redirect != r.Form.Get("redirect_uri") ||
				c.challenge != base64.RawURLEncoding.EncodeToString(sum[:]) || r.Form.Get("resource") != c.resource {
				oauthError(w, "invalid_grant")
				return
			}
		case "refresh_token":
			if f.failRefresh || !f.refresh[r.Form.Get("refresh_token")] {
				oauthError(w, "invalid_grant")
				return
			}
			delete(f.refresh, r.Form.Get("refresh_token"))
		default:
			oauthError(w, "unsupported_grant_type")
			return
		}
		at, rt := f.next("access"), f.next("refresh")
		f.access[at], f.refresh[rt] = true, true
		writeJSON(w, map[string]any{"access_token": at, "token_type": "Bearer", "refresh_token": rt, "expires_in": f.ttl})
	case "/revoke":
		_ = r.ParseForm()
		f.revoked = append(f.revoked, r.Form.Get("token"))
		delete(f.access, r.Form.Get("token"))
		delete(f.refresh, r.Form.Get("token"))
	case "/mcp", "/other":
		tok, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		f.seen = append(f.seen, r.Header.Get("Authorization"))
		if !f.open && !f.access[tok] {
			if f.headerPRM {
				w.Header().Set("WWW-Authenticate", `Bearer realm="fake", resource_metadata="`+f.URL+`/.well-known/oauth-protected-resource/mcp"`)
			} else {
				w.Header().Set("WWW-Authenticate", `Bearer realm="fake"`)
			}
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		if r.Method == http.MethodGet {
			w.Header().Set("Content-Type", "text/event-stream")
			w.Header().Set("Mcp-Session-Id", "sess-1")
			fmt.Fprint(w, "event: message\ndata: {\"jsonrpc\":\"2.0\",\"method\":\"notifications/ping\"}\n\n")
			return
		}
		body, _ := io.ReadAll(r.Body)
		var req struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
		}
		_ = json.Unmarshal(body, &req)
		w.Header().Set("Mcp-Session-Id", "sess-1")
		writeJSON(w, map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{"echo": req.Method}})
	default:
		http.NotFound(w, r)
	}
}

func writeJSON(w http.ResponseWriter, v any) {
	if w.Header().Get("Content-Type") == "" {
		w.Header().Set("Content-Type", "application/json")
	}
	_ = json.NewEncoder(w).Encode(v)
}

func oauthError(w http.ResponseWriter, code string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusBadRequest)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": code})
}

// testManager is a Manager on a new store with a secret key, allowing the
// fake server's loopback address, and the user it has.
func testManager(t *testing.T) (*Manager, *store.Store, int64, *[]store.AuthEvent) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "dash.db")
	st, err := store.Open(path, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	dbPaths[st] = path
	_, owner := storetest.Bootstrap(t, st)
	sl, err := auth.NewSealer(make([]byte, auth.SecretKeySize))
	if err != nil {
		t.Fatal(err)
	}
	st.SetSealer(sl)
	var events []store.AuthEvent
	m := &Manager{Store: st, AllowPrivate: true, Audit: func(_ *http.Request, e store.AuthEvent) { events = append(events, e) }}
	return m, st, owner.User, &events
}

// dbPaths are the test stores' database files, for reading them raw.
var dbPaths = map[*store.Store]string{}

// rawDB opens st's database file as it is on disk.
func rawDB(t *testing.T, st *store.Store) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+dbPaths[st]+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

// signIn plays the browser: it follows authURL to the fake server's
// redirect back to Dash, and returns that redirect's query.
func signIn(t *testing.T, authURL string) url.Values {
	t.Helper()
	c := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }, Timeout: 10 * time.Second}
	res, err := c.Get(authURL)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusFound {
		t.Fatalf("authorize: %s", res.Status)
	}
	loc, err := url.Parse(res.Header.Get("Location"))
	if err != nil {
		t.Fatal(err)
	}
	return loc.Query()
}
