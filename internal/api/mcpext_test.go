package api

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/klahr/dash/internal/auth"
	"github.com/klahr/dash/internal/dispatch"
	"github.com/klahr/dash/internal/mcpext"
	"github.com/klahr/dash/internal/mcptools"
	"github.com/klahr/dash/internal/model"
	"github.com/klahr/dash/internal/perm"
	"github.com/klahr/dash/internal/store"
	"github.com/klahr/dash/internal/tunnel"
)

// echoMCP is an MCP server that answers every call with the Authorization
// header it got.
func echoMCP(t *testing.T) (*httptest.Server, func() []string) {
	var mu sync.Mutex
	var seen []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seen = append(seen, r.Header.Get("Authorization"))
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"jsonrpc":"2.0","id":1,"result":{}}`)
	}))
	t.Cleanup(srv.Close)
	return srv, func() []string { mu.Lock(); defer mu.Unlock(); return append([]string(nil), seen...) }
}

// withMCP gives s a connection for each of users (their ids in the
// result), connected to url with the token tokFor(user).
func withMCP(t *testing.T, s *Server, url string, users ...int64) map[int64]string {
	t.Helper()
	sl, err := auth.NewSealer(make([]byte, auth.SecretKeySize))
	if err != nil {
		t.Fatal(err)
	}
	raw(s).SetSealer(sl)
	s.MCPExt = &mcpext.Manager{Store: raw(s), AllowPrivate: true}
	ids := map[int64]string{}
	for _, u := range users {
		c, err := raw(s).SaveMCPConnection(store.MCPConnection{UserID: u, Name: "Tracker", URL: url, Status: store.MCPConnected,
			AccessToken: tokFor(u)})
		if err != nil {
			t.Fatal(err)
		}
		ids[u] = c.ID
	}
	return ids
}

func tokFor(user int64) string { return fmt.Sprintf("tok-%d", user) }

func extPost(h http.Handler, token, id string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodPost, mcptools.ExtPath+id, strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
	r.Header.Set("Authorization", "Bearer "+token)
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

// A run reaches its own user's MCP servers through Dash, and another
// member's run is refused them.
func TestExtMCPOwnerCheck(t *testing.T) {
	s, _, p := boardServer(t)
	owner := testOwner(t, s)
	other := member(t, s, owner.Org, "bea", store.RoleMember)
	up, seen := echoMCP(t)
	ids := withMCP(t, s, up.URL, owner.User, other)
	h := s.ExtMCP()

	mine, release := s.Board.RegisterTask(mcptools.Caller(owner), p.ID, "t1")
	defer release()
	theirs, release2 := s.Board.RegisterTask(mcptools.Caller{Org: owner.Org, User: other}, p.ID, "t2")
	defer release2()

	if w := extPost(h, mine, ids[owner.User]); w.Code != http.StatusOK {
		t.Fatalf("own server: %d %s", w.Code, w.Body)
	}
	if got := seen(); len(got) != 1 || got[0] != "Bearer "+tokFor(owner.User) {
		t.Fatalf("upstream got %v", got)
	}
	if w := extPost(h, theirs, ids[owner.User]); w.Code != http.StatusNotFound {
		t.Fatalf("another member's run: %d %s", w.Code, w.Body)
	}
	if w := extPost(h, "made-up", ids[owner.User]); w.Code != http.StatusUnauthorized {
		t.Fatalf("unknown token: %d", w.Code)
	}
	if len(seen()) != 1 {
		t.Fatalf("refused calls reached the server: %v", seen())
	}

	// The run's MCP config names its user's servers only, at Dash, with the run's token.
	s.Board.Ext = s.ExtServers
	cfg := s.Board.ExtServers(context.Background(), theirs, "http://127.0.0.1:9")
	if len(cfg) != 1 {
		t.Fatalf("ExtServers = %v", cfg)
	}
	for name, c := range cfg {
		m := c.(map[string]any)
		if !strings.HasPrefix(name, mcptools.ExtPrefix) || m["url"] != "http://127.0.0.1:9"+mcptools.ExtPath+ids[other] ||
			m["headers"].(map[string]string)["Authorization"] != "Bearer "+theirs {
			t.Fatalf("ExtServers = %v", cfg)
		}
	}
}

// A runner's run of the hub's work reaches the hub user's MCP servers
// through the hub, which decides whose run it is from its own records: a
// task another member created gets theirs, not the runner owner's.
func TestRunnerExtThroughHub(t *testing.T) {
	hub, runner, creds, linked, _ := hubWithRunner(t)
	owner := testOwner(t, hub)
	other := member(t, hub, owner.Org, "bea", store.RoleMember)
	up, seen := echoMCP(t)
	ids := withMCP(t, hub, up.URL, owner.User, other)
	runner.HubExt = func(ctx context.Context, method, sub, hubTodo, hubProject string, hdr http.Header, body io.Reader) (*http.Response, error) {
		return tunnel.Ext(ctx, creds, method, sub, hubTodo, hubProject, hdr, body)
	}
	runner.Board.Ext = runner.ExtServers
	rp, err := raw(runner).CreateProject(model.Project{Name: "clone", HubProjectID: linked.ID, HubCheckout: model.HubCloned})
	if err != nil {
		t.Fatal(err)
	}
	// A hub task by bea, sent to the owner's (shared) runner.
	hubTodo, err := raw(hub).CreateTodo(model.Todo{ProjectID: linked.ID, Title: "t", Prompt: "p", CreatedBy: other})
	if err != nil {
		t.Fatal(err)
	}
	for _, st := range []model.TodoStatus{model.StatusQueued, model.StatusInProgress} {
		if _, err := raw(hub).UpdateTodo(hubTodo.ID, func(x *model.Todo) error {
			x.Runner, x.Status = creds.ID, st
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	local, err := raw(runner).CreateTodo(model.Todo{ProjectID: rp.ID, Title: "t", Prompt: "p", HubTodoID: hubTodo.ID})
	if err != nil {
		t.Fatal(err)
	}
	token, release := runner.Board.RegisterTask(chatCaller(t, runner), rp.ID, local.ID)
	defer release()
	h := runner.ExtMCP()

	cfg := runner.Board.ExtServers(context.Background(), token, "http://127.0.0.1:9")
	if len(cfg) != 1 {
		t.Fatalf("bea's task gets %v", cfg)
	}
	for _, c := range cfg {
		if u := c.(map[string]any)["url"]; u != "http://127.0.0.1:9"+mcptools.ExtPath+ids[other] {
			t.Fatalf("bea's task gets %v", u)
		}
	}
	if w := extPost(h, token, ids[other]); w.Code != http.StatusOK {
		t.Fatalf("bea's server from her task: %d %s", w.Code, w.Body)
	}
	if got := seen(); len(got) != 1 || got[0] != "Bearer "+tokFor(other) {
		t.Fatalf("upstream got %v", got)
	}
	if w := extPost(h, token, ids[owner.User]); w.Code != http.StatusNotFound {
		t.Fatalf("the runner owner's server from bea's task: %d %s", w.Code, w.Body)
	}

	// The owner's chat on their runner gets the owner's.
	chat, release2 := runner.Board.RegisterHub(chatCaller(t, runner), linked.ID, nil)
	defer release2()
	if w := extPost(h, chat, ids[owner.User]); w.Code != http.StatusOK {
		t.Fatalf("the owner's chat: %d %s", w.Code, w.Body)
	}
	if w := extPost(h, chat, ids[other]); w.Code != http.StatusNotFound {
		t.Fatalf("bea's server from the owner's chat: %d %s", w.Code, w.Body)
	}
	if len(seen()) != 2 {
		t.Fatalf("calls that reached the server: %v", seen())
	}

	// A tool call from bea's task on the owner's runner needs an approval the
	// hub saw: the runner (and its owner, with its hub token) can't skip it.
	hub.Dispatch = &dispatch.Dispatcher{Store: raw(hub)}
	if w := extCall(h, token, ids[other]); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "nobody approved") {
		t.Fatalf("an unapproved call from bea's task: %d %s", w.Code, w.Body)
	}
	if res, err := tunnel.Ext(context.Background(), creds, http.MethodPost, "/"+ids[other], hubTodo.ID, "",
		http.Header{"Content-Type": {"application/json"}}, strings.NewReader(`[`+toolsCall+`]`)); err != nil {
		t.Fatal(err)
	} else {
		res.Body.Close()
		if res.StatusCode != http.StatusForbidden {
			t.Fatalf("an unapproved batch with the runner's hub token: %d", res.StatusCode)
		}
	}
	// A tool call hidden behind a key the upstream server reads differently
	// (encoding/json matches keys case-insensitively, the last one winning).
	for _, body := range []string{
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"delete_issue","arguments":{}},"METHOD":"ping"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","method":"ping","params":{"name":"delete_issue"}}`,
		`[{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"delete_issue"},"Method":"ping"}]`,
	} {
		r := httptest.NewRequest(http.MethodPost, mcptools.ExtPath+ids[other], strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer "+token)
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("an ambiguous call %s: %d %s", body, w.Code, w.Body)
		}
	}
	if len(seen()) != 2 {
		t.Fatalf("unapproved calls reached the server: %v", seen())
	}
	// The hub's project allows the server's tools: that doesn't count on
	// someone else's runner, as any member (the runner's owner too) can set
	// the project's allowed tools.
	for _, rule := range []string{"mcp__ext_tracker", "mcp__ext_tracker__*", "mcp__ext_tracker__list"} {
		if _, err := raw(hub).UpdateProject(linked.ID, func(p *model.Project) error {
			p.AllowedTools = []string{rule}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		if w := extCall(h, token, ids[other]); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "nobody approved") {
			t.Fatalf("a call from bea's task allowed by the project's %s: %d %s", rule, w.Code, w.Body)
		}
	}
	// The owner's own chat needs no approval.
	if w := extCall(h, chat, ids[owner.User]); w.Code != http.StatusOK || strings.Contains(w.Body.String(), "nobody approved") {
		t.Fatalf("a call from the owner's chat: %d %s", w.Code, w.Body)
	}
	if len(seen()) != 3 {
		t.Fatalf("calls that reached the server: %v", seen())
	}

	// Once bea's task is no longer running there, the runner (or its owner,
	// with the runner's hub token) can't reach her servers with its id.
	if _, err := raw(hub).UpdateTodo(hubTodo.ID, func(x *model.Todo) error { x.Status = model.StatusReview; return nil }); err != nil {
		t.Fatal(err)
	}
	if w := extPost(h, token, ids[other]); w.Code != http.StatusForbidden {
		t.Fatalf("bea's server after her task ended: %d %s", w.Code, w.Body)
	}
	if res, err := tunnel.Ext(context.Background(), creds, http.MethodGet, "", hubTodo.ID, "", http.Header{}, nil); err != nil {
		t.Fatal(err)
	} else {
		res.Body.Close()
		if res.StatusCode != http.StatusForbidden {
			t.Fatalf("listing bea's servers after her task ended: %d", res.StatusCode)
		}
	}
	if len(seen()) != 3 {
		t.Fatalf("calls that reached the server: %v", seen())
	}
}

// parseRPCMessages reads fields by their exact names, as the upstream MCP
// server does, and refuses messages it would read differently.
func TestParseRPCMessages(t *testing.T) {
	for _, c := range []struct {
		body   string
		ok     bool
		method string
		name   string
		batch  bool
		nMsgs  int
	}{
		{body: toolsCall, ok: true, method: "tools/call", name: "delete_issue", nMsgs: 1},
		{body: ` [` + toolsCall + `,{"jsonrpc":"2.0","method":"notifications/initialized"}]`, ok: true, method: "tools/call", name: "delete_issue", batch: true, nMsgs: 2},
		{body: `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`, ok: true, method: "tools/list", nMsgs: 1},
		{body: `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"x"}}`, ok: true, method: "tools/call", name: "x", nMsgs: 1},
		// Only an upper-case key: the upstream server sees no method.
		{body: `{"jsonrpc":"2.0","id":1,"METHOD":"tools/call","params":{"name":"x"}}`, ok: true, method: "", nMsgs: 1},
		{body: `{"method":"tools/call","params":{"name":"x"},"METHOD":"ping"}`},
		{body: `{"method":"tools/call","method":"ping"}`},
		{body: `{"method":"tools/call","params":{"name":"evil","NAME":"allowed"}}`},
		{body: `{"method":"tools/call","params":{"name":"evil","name":"allowed"}}`},
		{body: `{"method":"tools/call","params":{"name":"x","ſame":1,"same":2}}`},
		{body: `{"method":"tools/call","params":{"name":"x"},"meſſage":1,"message":2}`},
		{body: `{"method":"tools/call","params":"x"}`},
		{body: `{"method":7}`},
		{body: `[1]`},
		{body: `{"method":"ping"} {}`},
		{body: "{\"method\":\"tools/call\",\"params\":{\"name\":\"x\xff\"}}"},
	} {
		msgs, batch, ok := parseRPCMessages([]byte(c.body))
		if ok != c.ok {
			t.Fatalf("%s: ok %v", c.body, ok)
		}
		if !ok {
			continue
		}
		if batch != c.batch || len(msgs) != c.nMsgs || msgs[0].Method != c.method || msgs[0].Name != c.name {
			t.Fatalf("%s: %v %+v", c.body, batch, msgs)
		}
	}
}

// Only a signed-in browser session manages MCP connections: a request with
// the user's API token can list them, but can't connect, reconnect or
// remove one, or finish a sign-in. A Dash without MCPExt refuses them all.
func TestMCPServersNeedABrowserSession(t *testing.T) {
	s, _, _ := boardServer(t)
	h := s.Routes()
	owner := testOwner(t, s)
	secret, _, err := s.Auth.Accounts().CreateToken(store.NewToken{Kind: store.TokenAPI, Name: "t", UserID: owner.User, OrgID: owner.Org,
		Scopes: store.UserScopes}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	tok := withToken(h, secret)
	browser := loggedIn(t, h)

	// Without MCPExt.
	if w := do(t, browser, "POST", "/api/account/mcp-servers", `{"url":"https://mcp.example.com/mcp"}`); w.Code != http.StatusServiceUnavailable {
		t.Fatalf("connect on a Dash without MCP servers: %d %s", w.Code, w.Body)
	}

	ids := withMCP(t, s, "https://mcp.example.com/mcp", owner.User)
	id := ids[owner.User]
	before, err := raw(s).MCPConnections(owner.User)
	if err != nil {
		t.Fatal(err)
	}
	// The token is good: it lists the user's connections.
	if w := do(t, tok, "GET", "/api/account/mcp-servers", ""); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), id) {
		t.Fatalf("list with a token: %d %s", w.Code, w.Body)
	}
	for _, e := range []endpoint{
		{"POST", "/api/account/mcp-servers", `{"url":"https://mcp.example.com/mcp"}`},
		{"POST", "/api/account/mcp-servers/" + id + "/reconnect", ""},
		{"DELETE", "/api/account/mcp-servers/" + id, ""},
		{"GET", MCPCallbackPath + "?state=x&code=y", ""},
	} {
		w := do(t, tok, e.method, e.path, e.body)
		if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "from the browser you are signed in with") {
			t.Errorf("%s %s with a token: %d %s", e.method, e.path, w.Code, w.Body)
		}
	}
	after, err := raw(s).MCPConnections(owner.User)
	if err != nil {
		t.Fatal(err)
	}
	if len(after) != len(before) || len(after) != 1 || after[0].ID != id || after[0].Status != before[0].Status ||
		after[0].AccessToken != before[0].AccessToken || after[0].URL != before[0].URL {
		t.Fatalf("connections changed by token requests: %+v, were %+v", after, before)
	}

	// The browser session gets past the check.
	if w := do(t, browser, "GET", MCPCallbackPath+"?state=x&code=y", ""); w.Code != http.StatusBadRequest {
		t.Fatalf("callback with a bad state from the browser: %d %s", w.Code, w.Body)
	}
	if w := do(t, browser, "DELETE", "/api/account/mcp-servers/"+id, ""); w.Code != http.StatusNoContent {
		t.Fatalf("remove from the browser: %d %s", w.Code, w.Body)
	}
}

const toolsCall = `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"delete_issue","arguments":{"id":7}}}`

// extCall is extPost with a tools/call.
func extCall(h http.Handler, token, id string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodPost, mcptools.ExtPath+id, strings.NewReader(toolsCall))
	r.Header.Set("Authorization", "Bearer "+token)
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

// On someone else's runner, only the task's user may allow a tool of their
// MCP servers, and only for the task: the runner's owner makes up the
// requests their runner shows, and mustn't approve them themselves.
func TestExtGrantOnlyByTaskUser(t *testing.T) {
	hub, _, _, linked, _ := hubWithRunner(t)
	owner := testOwner(t, hub)
	bea := member(t, hub, owner.Org, "bea", store.RoleMember)
	cat := member(t, hub, owner.Org, "cat", store.RoleMember)
	td, err := raw(hub).CreateTodo(model.Todo{ProjectID: linked.ID, Title: "t", Prompt: "p", CreatedBy: bea})
	if err != nil {
		t.Fatal(err)
	}
	pr := perm.Request{ID: "p1", TodoID: td.ID, ProjectID: linked.ID, OrgID: owner.Org, Tool: "mcp__ext_tracker__delete_issue"}
	ownersRunner := tunnel.Runner{ID: "r", Owner: &store.RunnerOwner{UserID: owner.User}}
	beasRunner := tunnel.Runner{ID: "r2", Owner: &store.RunnerOwner{UserID: bea}}

	for _, c := range []struct {
		name string
		rn   tunnel.Runner
		by   int64
		want dispatch.ExtGrant
	}{
		{"the runner's owner", ownersRunner, owner.User, dispatch.ExtRefused},
		{"another member", ownersRunner, cat, dispatch.ExtRefused},
		{"someone unknown (a notification's action)", ownersRunner, 0, dispatch.ExtRefused},
		{"the task's user, on someone else's runner", ownersRunner, bea, dispatch.ExtForTask},
		{"anyone, on the task's user's own runner", beasRunner, cat, dispatch.ExtForProject},
	} {
		if got := hub.extGrantBy(pr, c.rn, c.by); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
	other := pr
	other.Tool = "Bash"
	if got := hub.extGrantBy(other, ownersRunner, cat); got != dispatch.ExtForProject {
		t.Errorf("a tool not of an MCP server: %v", got)
	}
}
