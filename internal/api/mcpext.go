package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"html/template"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/klahr/dash/internal/auth"
	"github.com/klahr/dash/internal/dispatch"
	"github.com/klahr/dash/internal/mcpext"
	"github.com/klahr/dash/internal/mcptools"
	"github.com/klahr/dash/internal/model"
	"github.com/klahr/dash/internal/store"
	"github.com/klahr/dash/internal/tunnel"
)

// Remote MCP servers a user connects in Account → MCP servers (mcpext):
//
//	GET    /api/account/mcp-servers                 their connections
//	POST   /api/account/mcp-servers {url, name, client_id, client_secret}
//	                                                → {server, authorize_url}
//	POST   /api/account/mcp-servers/{id}/reconnect  → {authorize_url}
//	DELETE /api/account/mcp-servers/{id}
//	GET    /api/account/mcp-servers/callback        the OAuth redirect back
//
// Their runs reach them at mcptools.ExtPath on the loopback MCP listener
// (ExtMCP), and a runner's runs of the hub's work through the hub's
// tunnel.ExtPath (runnerExt).

// MCPCallbackPath is where an MCP server's sign-in comes back to, on the
// host the browser uses.
const MCPCallbackPath = "/api/account/mcp-servers/callback"

// mcpSection is the Account sheet's MCP servers section.
const mcpSection = "/?sheet=account&section=mcp"

func (s *Server) mcpRoutes(mux routeMux) {
	mux.HandleFunc("GET /api/account/mcp-servers", s.listMCP)
	mux.HandleFunc("POST /api/account/mcp-servers", s.connectMCP)
	mux.HandleFunc("POST /api/account/mcp-servers/{id}/reconnect", s.reconnectMCP)
	mux.HandleFunc("DELETE /api/account/mcp-servers/{id}", s.removeMCP)
	mux.HandleFunc("GET "+MCPCallbackPath, s.mcpCallback)
}

var errMCPOff = errors.New("this Dash doesn't connect MCP servers")

// mcpSession is the browser session of r's user, for MCP connections:
// tokens can't manage them. It answers r and returns false otherwise.
func (s *Server) mcpSession(w http.ResponseWriter, r *http.Request) (Caller, string, bool) {
	c, ok := s.callerOr(w, r)
	if !ok {
		return c, "", false
	}
	if s.MCPExt == nil {
		writeError(w, http.StatusServiceUnavailable, errMCPOff.Error())
		return c, "", false
	}
	sess := auth.SessionBinding(r.Context())
	if c.User == 0 || sess == "" {
		writeError(w, http.StatusForbidden, "manage MCP servers from the browser you are signed in with")
		return c, "", false
	}
	return c, sess, true
}

func (s *Server) mcpRedirectURI(r *http.Request) string {
	if s.Auth != nil {
		return s.Auth.RequestOrigin(r) + MCPCallbackPath
	}
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	return scheme + "://" + r.Host + MCPCallbackPath
}

func (s *Server) listMCP(w http.ResponseWriter, r *http.Request) {
	c, ok := s.callerOr(w, r)
	if !ok {
		return
	}
	if s.MCPExt == nil {
		writeJSON(w, http.StatusOK, map[string]any{"available": false, "servers": []store.MCPConnection{}})
		return
	}
	list, err := s.MCPExt.List(c.User)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"available": s.MCPExt.Available(), "servers": list, "redirect_uri": s.mcpRedirectURI(r)})
}

func (s *Server) connectMCP(w http.ResponseWriter, r *http.Request) {
	c, sess, ok := s.mcpSession(w, r)
	if !ok {
		return
	}
	var req struct {
		URL          string `json:"url"`
		Name         string `json:"name"`
		ClientID     string `json:"client_id"`
		ClientSecret string `json:"client_secret"`
	}
	if err := decode(r, &req); err != nil {
		writeErr(w, err)
		return
	}
	conn, to, err := s.MCPExt.Connect(r.Context(), r, mcpext.ConnectRequest{User: c.User, Org: c.Org, Session: sess, URL: req.URL,
		Name: req.Name, ClientID: req.ClientID, Secret: req.ClientSecret, RedirectURI: s.mcpRedirectURI(r)})
	var needs *mcpext.ErrNeedsClient
	switch {
	case errors.As(err, &needs):
		writeJSON(w, http.StatusConflict, map[string]string{"error": err.Error(), "code": "needs_client", "redirect_uri": needs.RedirectURI})
		return
	case err != nil:
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"server": conn, "authorize_url": to})
}

func (s *Server) reconnectMCP(w http.ResponseWriter, r *http.Request) {
	c, sess, ok := s.mcpSession(w, r)
	if !ok {
		return
	}
	to, err := s.MCPExt.Reconnect(r.Context(), c.User, sess, r.PathValue("id"), s.mcpRedirectURI(r))
	var needs *mcpext.ErrNeedsClient
	switch {
	case errors.Is(err, mcpext.ErrNotFound):
		writeError(w, http.StatusNotFound, err.Error())
		return
	case errors.As(err, &needs):
		writeJSON(w, http.StatusConflict, map[string]string{"error": "the server's client registration changed: remove it and connect it again with a client ID",
			"code": "needs_client", "redirect_uri": needs.RedirectURI})
		return
	case err != nil:
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"authorize_url": to})
}

func (s *Server) removeMCP(w http.ResponseWriter, r *http.Request) {
	c, _, ok := s.mcpSession(w, r)
	if !ok {
		return
	}
	err := s.MCPExt.Remove(r.Context(), r, c.User, r.PathValue("id"))
	if errors.Is(err, mcpext.ErrNotFound) {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	if err != nil {
		writeErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

var mcpDonePage = template.Must(template.New("mcp").Parse(`<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width">
<title>MCP server</title><link rel="stylesheet" href="/style.css"></head>
<body><main class="login-card"><h1>Couldn't connect the MCP server</h1><p>{{.}}</p>
<p><a class="btn" href="/?sheet=account&amp;section=mcp">Back to Dash</a></p></main></body></html>`))

// mcpCallback is where the server's sign-in sends the browser back: the
// state must be one this browser session started.
func (s *Server) mcpCallback(w http.ResponseWriter, r *http.Request) {
	c, sess, ok := s.mcpSession(w, r)
	if !ok {
		return
	}
	_, err := s.MCPExt.Finish(r.Context(), r, c.User, sess, r.URL.Query())
	if errors.Is(err, mcpext.ErrBadState) || errors.Is(err, mcpext.ErrNotFound) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusBadRequest)
		_ = mcpDonePage.Execute(w, err.Error())
		return
	}
	// A failed sign-in says why on its connection, in the section.
	http.Redirect(w, r, mcpSection, http.StatusSeeOther)
}

// ExtServers are the remote MCP servers a run with scope sc may use (for
// mcptools.Tokens.Ext): its user's. A run of the hub's work on this runner
// asks the hub, which decides who the run is from its own records.
func (s *Server) ExtServers(ctx context.Context, sc mcptools.Scope) []mcptools.ExtServer {
	if hubTodo, hubProject, ok := s.hubWork(sc); ok {
		if s.HubExt == nil {
			return nil
		}
		res, err := s.HubExt(ctx, http.MethodGet, "", hubTodo, hubProject, http.Header{"Accept": {"application/json"}}, nil)
		if err != nil {
			slog.Info("mcp: the hub's MCP servers for a run", "err", err)
			return nil
		}
		defer res.Body.Close()
		if res.StatusCode != http.StatusOK {
			return nil // an older hub, or none for this run
		}
		var out []mcptools.ExtServer
		if err := json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&out); err != nil {
			return nil
		}
		return out
	}
	user, ok := s.extUser(sc)
	if !ok {
		return nil
	}
	list, err := s.MCPExt.Servers(user)
	if err != nil {
		slog.Warn("mcp: list a run's MCP servers", "err", err)
		return nil
	}
	out := make([]mcptools.ExtServer, len(list))
	for i, x := range list {
		out[i] = mcptools.ExtServer{ID: x.ID, Name: x.Name}
	}
	return out
}

// extUser is the user whose MCP servers a run of this Dash's own work with
// scope sc uses: the run's, while they are a member of its org (not a
// planner: their chat is Planning's only).
func (s *Server) extUser(sc mcptools.Scope) (int64, bool) {
	if s.MCPExt == nil {
		return 0, false
	}
	m, err := s.membership(model.Owner{User: sc.User, Org: sc.Org})
	if err != nil || m.Role.Planner() {
		return 0, false
	}
	return sc.User, true
}

// ExtMCP serves mcptools.ExtPath{id} on the loopback MCP listener: a run's
// calls to one of its user's remote MCP servers, authenticated with the
// run's board token. A run of the hub's work goes on to the hub.
func (s *Server) ExtMCP() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := strings.TrimPrefix(r.URL.Path, mcptools.ExtPath)
		if id == "" || strings.Contains(id, "/") {
			http.NotFound(w, r)
			return
		}
		token, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		sc, ok := s.Board.Lookup(token)
		if token == "" || !ok {
			http.Error(w, "unknown or expired token", http.StatusUnauthorized)
			return
		}
		if hubTodo, hubProject, ok := s.hubWork(sc); ok {
			s.extToHub(w, r, id, hubTodo, hubProject)
			return
		}
		user, ok := s.extUser(sc)
		if !ok {
			http.Error(w, "this run's user has no MCP servers here", http.StatusForbidden)
			return
		}
		s.MCPExt.Serve(w, r, user, id)
	})
}

// extToHub passes a run's MCP request for the hub's work on to the hub.
func (s *Server) extToHub(w http.ResponseWriter, r *http.Request, id, hubTodo, hubProject string) {
	if s.HubExt == nil {
		http.Error(w, "this run's MCP servers are its hub's, and this Dash isn't connected to a hub", http.StatusBadGateway)
		return
	}
	var body io.Reader
	if r.Method == http.MethodPost {
		b, err := io.ReadAll(http.MaxBytesReader(w, r.Body, mcpext.MaxRequest))
		if err != nil {
			http.Error(w, "request too large", http.StatusRequestEntityTooLarge)
			return
		}
		body = bytes.NewReader(b)
	}
	hdr := http.Header{}
	mcpext.CopyHeaders(hdr, r.Header, mcpext.RequestHeaders)
	res, err := s.HubExt(r.Context(), r.Method, "/"+id, hubTodo, hubProject, hdr, body)
	if err != nil {
		http.Error(w, "the hub can't be reached: "+err.Error(), http.StatusBadGateway)
		return
	}
	defer res.Body.Close()
	mcpext.Stream(w, res)
}

// runnerExtUser is the hub's user whose MCP servers a call from a runner's
// run may use: from the hub's records of the run (runnerScope: a task's
// owner, only for a task sent to that runner; a chat's, the runner's
// owner), never from what the runner says of it. Its scope says whose run
// it is.
func (s *Server) runnerExtUser(w http.ResponseWriter, r *http.Request, rh *tunnel.Hub) (int64, extRun, bool) {
	// No goal: a run's MCP servers are its user's, whatever its goal.
	x, sc, ok := s.runnerRunScope(w, r, rh, false)
	if !ok {
		return 0, extRun{}, false
	}
	// A task's owner's servers only while the task runs on this runner:
	// Todo.Runner stays set once it ends, and the runner's owner mustn't keep
	// the use of someone else's accounts after their run.
	if sc.Todo != "" {
		t, err := s.Store.ForOrg(x.OrgID()).GetTodo(sc.Todo)
		if err != nil || t.Status != model.StatusInProgress || t.Runner != x.ID {
			writeError(w, http.StatusForbidden, "this task isn't running on this runner")
			return 0, extRun{}, false
		}
	}
	user, ok := s.extUser(sc)
	if !ok {
		writeError(w, http.StatusForbidden, "this run's user has no MCP servers here")
		return 0, extRun{}, false
	}
	// Someone else's task on this runner: its owner holds the runner's
	// token and decides what the runner allows by itself, so a tool call
	// needs an approval the hub saw (dispatch.ExtCallAllowed).
	run := extRun{todo: sc.Todo, approve: sc.Todo != "" && sc.User != x.Owner.UserID}
	return user, run, true
}

// extRun is the run a runner's call to a remote MCP server is for: a task
// (todo) or a chat, and whether its tool calls need the hub's record of an
// approval.
type extRun struct {
	todo    string
	approve bool
}

// errExtNotApproved is the answer to a tool call nobody approved in Dash.
const errExtNotApproved = "nobody approved this tool call in Dash: this task runs on someone else's runner, " +
	"so each call to its user's MCP servers needs the task's owner to approve it in Dash " +
	"(the project's Always-allowed tools don't count there)"

// extCallsApproved reports whether every tools/call in body, a JSON-RPC
// message or batch to the run's user's connection id, is one the hub's
// users approved for the run (using the approvals up). Other messages
// (initialize, tools/list, notifications) need none. When not, it answers
// w: a single call with a JSON-RPC error, so the run sees why.
func (s *Server) extCallsApproved(w http.ResponseWriter, user int64, id string, run extRun, body []byte) bool {
	msgs, batch, ok := parseRPCMessages(body)
	if !ok {
		writeError(w, http.StatusBadRequest, "not a JSON-RPC request, or an ambiguous one")
		return false
	}
	server := ""
	for _, m := range msgs {
		if m.Method != "tools/call" {
			continue
		}
		if server == "" {
			list, err := s.MCPExt.Servers(user)
			if err != nil {
				writeErr(w, err)
				return false
			}
			for _, x := range list {
				if x.ID == id {
					server = x.Name
				}
			}
		}
		if server != "" && s.Dispatch != nil &&
			s.Dispatch.ExtCallAllowed(run.todo, dispatch.ExtToolName(server, m.Name), m.Args) {
			continue
		}
		if batch || len(m.ID) == 0 {
			writeError(w, http.StatusForbidden, errExtNotApproved)
			return false
		}
		writeJSON(w, http.StatusOK, map[string]any{"jsonrpc": "2.0", "id": m.ID,
			"error": map[string]any{"code": -32001, "message": errExtNotApproved}})
		return false
	}
	return true
}

// rpcMessage is what extCallsApproved checks in one JSON-RPC message.
type rpcMessage struct {
	ID     json.RawMessage
	Method string
	Name   string          // params.name
	Args   json.RawMessage // params.arguments
}

// parseRPCMessages reads body, a JSON-RPC message or batch, as the upstream
// MCP server will, because the hub forwards body as it is: it reads the
// fields by their exact names, where encoding/json's struct decoding matches
// them case-insensitively (so {"method":"tools/call","METHOD":"ping"} would
// look like a ping here and be a tool call there). A message, or the params
// of a tools/call, with a key twice, or two keys that differ only in case, is
// ambiguous and refused, as is a body that isn't valid UTF-8.
func parseRPCMessages(body []byte) (msgs []rpcMessage, batch bool, ok bool) {
	if !utf8.Valid(body) || !json.Valid(body) {
		return nil, false, false
	}
	var raws []json.RawMessage
	trimmed := bytes.TrimSpace(body)
	batch = len(trimmed) > 0 && trimmed[0] == '['
	if batch {
		if json.Unmarshal(trimmed, &raws) != nil {
			return nil, false, false
		}
	} else {
		raws = []json.RawMessage{trimmed}
	}
	for _, raw := range raws {
		fields, ok := exactFields(raw)
		if !ok {
			return nil, false, false
		}
		m := rpcMessage{ID: fields["id"]}
		if v, has := fields["method"]; has && json.Unmarshal(v, &m.Method) != nil {
			return nil, false, false
		}
		if m.Method == "tools/call" {
			params, ok := exactFields(fields["params"])
			if !ok {
				return nil, false, false
			}
			if v, has := params["name"]; has && json.Unmarshal(v, &m.Name) != nil {
				return nil, false, false
			}
			m.Args = params["arguments"]
		}
		msgs = append(msgs, m)
	}
	return msgs, batch, true
}

// exactFields returns the fields of raw, a JSON object, by their exact keys.
// It refuses anything else, and an object with a key twice or two keys that
// differ only in case.
func exactFields(raw json.RawMessage) (map[string]json.RawMessage, bool) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return nil, false
	}
	fields := map[string]json.RawMessage{}
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			return nil, false
		}
		key, isKey := tok.(string)
		if !isKey {
			return nil, false
		}
		for k := range fields {
			if strings.EqualFold(k, key) {
				return nil, false
			}
		}
		var v json.RawMessage
		if dec.Decode(&v) != nil {
			return nil, false
		}
		fields[key] = v
	}
	if tok, err := dec.Token(); err != nil || tok != json.Delim('}') {
		return nil, false
	}
	return fields, true
}

// runnerExtList answers GET tunnel.ExtPath: the MCP servers of a runner's run.
func (s *Server) runnerExtList(rh *tunnel.Hub) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		user, _, ok := s.runnerExtUser(w, r, rh)
		if !ok {
			return
		}
		list, err := s.MCPExt.Servers(user)
		if err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, list)
	}
}

// runnerExt serves tunnel.ExtPath/{id}: a runner's run's call to one of
// its user's MCP servers.
func (s *Server) runnerExt(rh *tunnel.Hub) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		user, run, ok := s.runnerExtUser(w, r, rh)
		if !ok {
			return
		}
		id := r.PathValue("id")
		if run.approve && r.Method == http.MethodPost {
			body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, mcpext.MaxRequest))
			if err != nil {
				http.Error(w, "request too large", http.StatusRequestEntityTooLarge)
				return
			}
			if !s.extCallsApproved(w, user, id, run, body) {
				return
			}
			r.Body = io.NopCloser(bytes.NewReader(body))
		}
		s.MCPExt.Serve(w, r, user, id)
	}
}
