package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"time"

	"github.com/klahr/dash/internal/auth"
	"github.com/klahr/dash/internal/httpjson"
	"github.com/klahr/dash/internal/mcptools"
	"github.com/klahr/dash/internal/model"
	"github.com/klahr/dash/internal/preview"
	"github.com/klahr/dash/internal/store"
	"github.com/klahr/dash/internal/tunnel"
)

// BoardMCP serves the chat's Dash tools (POST /mcp/dash), authenticated by
// the per-run tokens in s.Board. Every run acts as a user in an org: a
// chat's user in their active org, a task's creator in the task's org. Its
// tools only reach that org, and stop working once the user leaves it. A
// run in a project (a task, a project chat) only reaches that project
// (projectBoard); only the general chat reaches the org's other projects.
//
// On a runner, the runs of its hub's work (the hub's tasks, the chats the
// hub asks for) get the hub's board instead: their calls go to the hub
// (runnerBoard there), so what they create is on the board the hub's users
// see, under the hub's ids. If the hub can't be reached the call fails;
// it never falls back to this runner's own board.
func (s *Server) BoardMCP() http.Handler {
	h := s.boardHandler()
	h.Hub = s.toHubBoard
	return h
}

func (s *Server) boardHandler() *mcptools.Handler {
	return &mcptools.Handler{Tokens: s.Board, Board: func(sc mcptools.Scope) (mcptools.Board, error) {
		c := Caller{Org: sc.Org, User: sc.User, Agent: true}
		if sc.Todo != "" {
			org, ok := s.Store.TodoOrg(sc.Todo)
			if !ok || org != sc.Org {
				return nil, errors.New("the task is gone")
			}
			t, err := s.Store.ForOrg(org).GetTodo(sc.Todo)
			if err != nil || (sc.Project != "" && t.ProjectID != sc.Project) {
				return nil, errors.New("the task is gone")
			}
			sc.Project = t.ProjectID // a task's run works in its own project only
		}
		m, err := s.membership(model.Owner{User: c.User, Org: c.Org})
		if err != nil {
			return nil, errors.New("this run's user no longer belongs to its organization")
		}
		if m.Role.Planner() {
			// A planner's chat (on their own runner): Planning only, in no
			// project, task or goal.
			if sc.Project != "" || sc.Todo != "" || sc.Goal != "" {
				return nil, errors.New("a planner's chat is the general chat, with Planning's tools only")
			}
			c.Planner = true
			return plannerBoard{board{s.as(c)}}, nil
		}
		if sc.Goal != "" {
			g, err := s.Store.ForOrg(sc.Org).GetGoal(sc.Goal)
			if err != nil || (sc.Project != "" && g.ProjectID != sc.Project) {
				return nil, errors.New("the goal is gone")
			}
			return goalBoard{b: board{s.as(c)}, goal: g.ID}, nil
		}
		if sc.Project != "" {
			// A run in a project (a task, a project chat) sees that project
			// only, never the org's other projects.
			pb := projectBoard{b: board{s.as(c)}, project: sc.Project}
			if _, err := pb.own(); err != nil {
				return nil, err
			}
			return pb, nil
		}
		return board{s.as(c)}, nil
	}}
}

// maxBoardRequest bounds one board tool call passed on to the hub.
const maxBoardRequest = 4 << 20

// toHubBoard passes on to the hub the board calls of a run of the hub's
// work on this runner, and reports whether sc is such a run.
func (s *Server) toHubBoard(w http.ResponseWriter, r *http.Request, sc mcptools.Scope) bool {
	hubTodo, hubProject, ok := s.hubWork(sc)
	if !ok {
		return false
	}
	if s.HubBoard == nil {
		http.Error(w, "this run's board is its hub's, and this Dash isn't connected to a hub", http.StatusBadGateway)
		return true
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBoardRequest))
	if err != nil {
		http.Error(w, "request too large", http.StatusRequestEntityTooLarge)
		return true
	}
	if hubTodo != "" && mcptools.CallsTool(body, mcptools.RunTestsTool) {
		// The task's worktree is here: its tests run here, not on the hub.
		r.Body = io.NopCloser(bytes.NewReader(body))
		s.boardHandler().Serve(w, r, sc)
		return true
	}
	if sc.Hub && sc.HubGoal == "" && mcptools.CallsTool(body, mcptools.UpdateProjectTool) {
		// The chat's user approves it here, where the chat runs; the hub
		// then applies what they approved.
		r.Body = io.NopCloser(bytes.NewReader(body))
		hs := hubProjectSettings{s: s, ctx: r.Context(), project: hubProject}
		(&mcptools.Server{Name: mcptools.ServerName, Tools: mcptools.ChatProjectTools(hs, mcptools.Options{Project: hubProject, Ask: sc.Ask})}).ServeHTTP(w, r)
		return true
	}
	ctx := r.Context()
	if sc.Hub && sc.HubGoal != "" {
		ctx = tunnel.WithBoardGoal(ctx, sc.HubGoal) // the hub serves that goal's tools
	}
	res, err := s.HubBoard(ctx, hubTodo, hubProject, body)
	if err != nil {
		http.Error(w, "the hub's board can't be reached: "+err.Error(), http.StatusBadGateway)
		return true
	}
	defer res.Body.Close()
	for _, k := range []string{"Content-Type", "Mcp-Session-Id"} {
		if v := res.Header.Get(k); v != "" {
			w.Header().Set(k, v)
		}
	}
	w.WriteHeader(res.StatusCode)
	_, _ = io.Copy(w, res.Body)
	return true
}

// hubWork reports whether sc is a run of the hub's work on this runner
// (a hub task, or a chat the hub asked for), and the hub's ids of its task
// or, for a chat, its project.
func (s *Server) hubWork(sc mcptools.Scope) (hubTodo, hubProject string, ok bool) {
	switch {
	case sc.Hub:
		return "", sc.HubProject, true
	case sc.Todo != "":
		org, ok := s.Store.TodoOrg(sc.Todo)
		if !ok {
			return "", "", false
		}
		t, err := s.Store.ForOrg(org).GetTodo(sc.Todo)
		if err != nil || t.HubTodoID == "" {
			return "", "", false // this runner's own task
		}
		return t.HubTodoID, "", true
	}
	return "", "", false
}

// runnerBoard handles POST /runner/mcp/dash on a hub: the board tool calls
// of a run of the hub's work on one of its runners, authenticated with the
// runner's token. The hub decides who the run acts as, from its own
// records: a task's run as the task's owner, and only for a task the hub
// sent that runner; a chat as the runner's owner, in the runner's org, and
// in a project only if it is linked to that runner.
func (s *Server) runnerBoard(rh *tunnel.Hub) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		// A goal's run gets only that goal's board tools, so its goal counts here.
		_, sc, ok := s.runnerRunScope(w, r, rh, true)
		if !ok {
			return
		}
		if r.Header.Get(tunnel.BoardApprovedHeader) == mcptools.UpdateProjectTool && sc.Todo == "" && sc.Goal == "" {
			// The chat's user approved this update_project on the runner
			// (hubProjectSettings there), which saw the settings before and after.
			sc.Ask = approvedOnRunner
		}
		s.boardHandler().Serve(w, r, sc)
	}
}

// approvedOnRunner approves the update_project call a runner's chat user
// approved there.
func approvedOnRunner(_ context.Context, tool string, _ json.RawMessage) (bool, string) {
	return tool == mcptools.ToolName(mcptools.ServerName, mcptools.UpdateProjectTool), "only update_project is approved on the runner"
}

// hubProjectSettings is the hub's project settings, for update_project in a chat
// this runner runs for its hub: the chat's user approves the change here,
// and the hub, told so, applies it (with its own checks).
type hubProjectSettings struct {
	s       *Server
	ctx     context.Context
	project string // the hub's id of the chat's project
}

// call calls tool on the hub's board with args, and decodes its answer into out.
func (h hubProjectSettings) call(ctx context.Context, tool string, args map[string]any, out any) error {
	params, err := json.Marshal(map[string]any{"name": tool, "arguments": args})
	if err != nil {
		return err
	}
	body, err := json.Marshal(mcptools.Request{JSONRPC: "2.0", ID: json.RawMessage("1"), Method: "tools/call", Params: params})
	if err != nil {
		return err
	}
	res, err := h.s.HubBoard(ctx, "", h.project, body)
	if err != nil {
		return fmt.Errorf("the hub's board can't be reached: %w", err)
	}
	defer res.Body.Close()
	var rpc struct {
		Result struct {
			IsError bool `json:"isError"`
			Content []struct {
				Text string `json:"text"`
			} `json:"content"`
		} `json:"result"`
		Error *mcptools.Error `json:"error"`
	}
	b, _ := io.ReadAll(io.LimitReader(res.Body, maxBoardRequest))
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("the hub's board: %s", strings.TrimSpace(string(b)))
	}
	if err := json.Unmarshal(b, &rpc); err != nil {
		return fmt.Errorf("the hub's board: %w", err)
	}
	if rpc.Error != nil {
		return errors.New(rpc.Error.Message)
	}
	text := ""
	for _, c := range rpc.Result.Content {
		text += c.Text
	}
	if rpc.Result.IsError {
		return errors.New(text)
	}
	return json.Unmarshal([]byte(text), out)
}

func (h hubProjectSettings) Project(ref string) (model.Project, error) {
	var p model.Project
	err := h.call(h.ctx, "get_project", map[string]any{"project": ref}, &p)
	return p, err
}

// CheckProjectUpdate leaves the checks to the hub, when it applies the change.
func (hubProjectSettings) CheckProjectUpdate(string, map[string]any) error { return nil }

func (h hubProjectSettings) UpdateProject(id string, changes map[string]any) (model.Project, error) {
	args := map[string]any{"project": id}
	for k, v := range changes {
		args[k] = v
	}
	var p model.Project
	err := h.call(tunnel.WithBoardApproved(h.ctx, mcptools.UpdateProjectTool), mcptools.UpdateProjectTool, args, &p)
	return p, err
}

// runnerRunScope authenticates a call from a runner's run with the runner's
// token and works out, from the hub's records (runnerScope), the scope of the
// run it names in its headers. It writes the error (401 or 403) and returns
// false when the call may go no further. withGoal takes the run's goal from
// tunnel.BoardGoalHeader: only board calls want it, as a goal narrows the
// board tools a coordinator's chat gets; the MCP servers a run may use are its
// user's, whatever the goal, so those calls pass false.
func (s *Server) runnerRunScope(w http.ResponseWriter, r *http.Request, rh *tunnel.Hub, withGoal bool) (tunnel.Runner, mcptools.Scope, bool) {
	x, ok := rh.Authenticate(r)
	if !ok {
		writeError(w, http.StatusUnauthorized, "unknown or revoked runner token")
		return x, mcptools.Scope{}, false
	}
	if x.Owner == nil || x.OrgID() == 0 {
		writeError(w, http.StatusForbidden, "this runner works for nobody")
		return x, mcptools.Scope{}, false
	}
	goal := ""
	if withGoal {
		goal = r.Header.Get(tunnel.BoardGoalHeader)
	}
	sc, err := s.runnerScope(x, r.Header.Get(tunnel.BoardTodoHeader), r.Header.Get(tunnel.BoardProjectHeader), goal)
	if err != nil {
		writeError(w, http.StatusForbidden, err.Error())
		return x, mcptools.Scope{}, false
	}
	return x, sc, true
}

// runnerScope is what a board call from runner x for the hub's task
// hubTodo, or else for a chat in hubProject, may reach; with hubGoal, a
// chat of that goal's coordinator, which gets the goal's tools.
func (s *Server) runnerScope(x tunnel.Runner, hubTodo, hubProject, hubGoal string) (mcptools.Scope, error) {
	org := x.OrgID()
	if hubTodo != "" {
		t, err := s.Store.ForOrg(org).GetTodo(hubTodo)
		if o, ok := s.Store.TodoOrg(hubTodo); !ok || o != org || err != nil || t.Runner != x.ID {
			return mcptools.Scope{}, errors.New("no such task on this runner")
		}
		owner, err := s.TaskOwner(t)
		if err != nil {
			return mcptools.Scope{}, err
		}
		return mcptools.Scope{Org: owner.Org, User: owner.User, Project: t.ProjectID, Todo: t.ID}, nil
	}
	if hubProject != "" {
		p, err := s.Store.ForOrg(org).GetProject(hubProject)
		if o, ok := s.Store.ProjectOrg(hubProject); !ok || o != org || err != nil || !x.Serves(p) {
			return mcptools.Scope{}, errors.New("no such project on this runner")
		}
	}
	sc := mcptools.Scope{Org: org, User: x.Owner.UserID, Project: hubProject}
	if hubGoal != "" {
		g, err := s.Store.ForOrg(org).GetGoal(hubGoal)
		if err != nil || hubProject == "" || g.ProjectID != hubProject {
			return mcptools.Scope{}, errors.New("no such goal in that project")
		}
		sc.Goal = g.ID
	}
	return sc, nil
}

// Member reports whether owner's user still belongs to owner's org.
func (s *Server) Member(owner model.Owner) bool {
	_, err := s.membership(owner)
	return err == nil
}

// membership is owner's user's membership of owner's org.
func (s *Server) membership(owner model.Owner) (store.Membership, error) {
	if !owner.Valid() || s.Auth == nil {
		return store.Membership{}, store.ErrNotMember
	}
	return s.Auth.Accounts().Membership(owner.User, owner.Org)
}

// plannerBoard is a planner's board for their chat's Dash tools: the
// org's plan only (mcptools.PlannerBoard), as they see it on Planning.
type plannerBoard struct{ board }

func (plannerBoard) PlanningOnly() {}

// TaskOwner is who a task's runs act as: the user who created it, in the
// task's org. A task Dash made by itself acts as the member it was given to
// (its RunBy; see store.Store.DashWorkFor). Other tasks with no creator
// (from before users, or on a runner by its hub) act as this Dash's env
// account. Either way the user must still belong to the task's org.
func (s *Server) TaskOwner(t model.Todo) (model.Owner, error) {
	org, ok := s.Store.TodoOrg(t.ID)
	if !ok || org == 0 {
		return model.Owner{}, fmt.Errorf("task %s has no org", t.ID)
	}
	o := model.Owner{User: t.CreatedBy, Org: org}
	if o.User == 0 && t.RunBy > 0 {
		o.User = t.RunBy
	}
	if o.User == 0 {
		u, err := s.Auth.Accounts().EnvUser()
		if err != nil {
			return model.Owner{}, fmt.Errorf("task has no creator and there is no env account: %w", err)
		}
		o.User = u.ID
	}
	if !s.Member(o) {
		return model.Owner{}, fmt.Errorf("user %d isn't a member of the task's org %d", o.User, o.Org)
	}
	return o, nil
}

// requestOwner is who a request acts as: the signed-in user (or token) in
// their org, or for another Dash's request (a hub over this runner's tunnel),
// this Dash's env account in the default org, where its records are.
func (s *Server) requestOwner(r *http.Request) model.Owner {
	if id, ok := auth.From(r.Context()); ok {
		return id.Owner()
	}
	if auth.FromMachine(r.Context()) && s.Auth != nil {
		acc := s.Auth.Accounts()
		u, err := acc.EnvUser()
		if err != nil {
			return model.Owner{}
		}
		org, err := acc.DefaultOrg()
		if err != nil {
			return model.Owner{}
		}
		return model.Owner{User: u.ID, Org: org.ID}
	}
	return model.Owner{}
}

// remoteMCP serves the tools of cmd/dash-mcp (POST /mcp, behind OAuth.Bearer)
// as the token's user, in the org the token is pinned to, within its scopes: this computer through the service, and, for
// platform admins, the other computers in the dashboard.
func (s *Server) remoteMCP() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := s.caller(r)
		if err != nil {
			writeError(w, http.StatusForbidden, err.Error())
			return
		}
		sv := s.as(c)
		tools := mcptools.FleetTools(mcptools.Fleet{Computers: func() ([]mcptools.Machine, error) {
			return sv.computers(r.Context()), nil
		}})
		// A read-only token's tools may look but not change anything.
		if id, ok := auth.From(r.Context()); ok && !id.Can(store.ScopeWrite) {
			tools = mcptools.ReadOnly(tools, mcptools.FleetReadTools, errReadOnly)
		}
		srv := &mcptools.Server{
			Name:         "dash",
			Instructions: mcptools.FleetInstructions,
			Tools:        tools,
		}
		srv.ServeHTTP(w, r)
	})
}

// computers are the computers the caller's tools reach: this one, and the
// others in the dashboard for platform admins (they belong to the whole
// Dash, not to one org).
func (sv *service) computers(ctx context.Context) []mcptools.Machine {
	s := sv.s
	self := "local"
	if s.Peers != nil {
		self = s.Peers.Self
	}
	out := []mcptools.Machine{{Name: self, OK: true, Board: localComputer{board{sv}, ctx}}}
	if !sv.c.PlatformAdmin || s.Peers == nil {
		return out
	}
	for _, m := range s.Peers.Machines(ctx) {
		if m.Local {
			continue
		}
		mm := mcptools.Machine{Name: m.Name, OK: m.OK, Error: m.Error}
		if m.OK {
			mm.Board = mcptools.RESTComputer{API: peerAPI{s, m.Name}, Prefix: ""}
		}
		out = append(out, mm)
	}
	return out
}

// peerAPI calls a runner's REST API through the dashboard's forwarding
// (s.Peers), over the runner's tunnel. Only platform admins' tools use it.
type peerAPI struct {
	s    *Server
	name string
}

// errReadOnly is what a read-only token gets for a tool that changes things.
var errReadOnly = errors.New("this connection is read-only: its token doesn't have the write scope")

func (a peerAPI) Call(method, path string, body, out any) error {
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rd = bytes.NewReader(b)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	r, err := http.NewRequestWithContext(ctx, method, "http://dash/peer/"+a.name+path, rd)
	if err != nil {
		return err
	}
	r.SetPathValue("name", a.name)
	if body != nil {
		r.Header.Set("Content-Type", "application/json")
	}
	w := httptest.NewRecorder()
	a.s.Peers.ServeHTTP(w, r)
	err = httpjson.Decode(w.Code, w.Body.Bytes(), out)
	if re := (*httpjson.ReplyError)(nil); errors.As(err, &re) && re.Message == "" {
		return fmt.Errorf("%s %s: %d %s", method, path, w.Code, strings.TrimSpace(w.Body.String()))
	}
	return err
}

// board is this computer's task board, as one caller may use it, for the
// chat's MCP tools.
type board struct{ sv *service }

func (b board) Projects() ([]model.Project, []string, error) {
	return nonNil(b.sv.data.ListProjects()), nil, nil
}

func (b board) Project(ref string) (model.Project, error) {
	for _, p := range b.sv.data.ListProjects() {
		if p.ID == ref || strings.EqualFold(p.Name, ref) {
			return p, nil
		}
	}
	return model.Project{}, fmt.Errorf("no project %q (see list_projects)", ref)
}

func (b board) Todos(projectID string) ([]model.Todo, error) {
	if _, err := b.sv.data.GetProject(projectID); err != nil {
		return nil, fmt.Errorf("no project %q (see list_projects)", projectID)
	}
	return nonNil(b.sv.data.ListTodos(projectID)), nil
}

func (b board) Todo(id string) (model.Todo, error) {
	t, err := b.sv.data.GetTodo(id)
	if err != nil {
		return t, fmt.Errorf("no task %q", id)
	}
	return t, nil
}

// WorkFiles lists the files task t changes, for active_work.
func (b board) WorkFiles(t model.Todo) ([]string, error) {
	return b.sv.workFiles(context.Background(), t)
}

// RunTests runs the tests of task id, running here, for its Claude
// session (run_tests).
func (b board) RunTests(id string) (model.Checks, error) {
	if b.sv.s.Todos == nil {
		return model.Checks{}, errors.New("this Dash runs no tasks")
	}
	if _, err := b.Todo(id); err != nil {
		return model.Checks{}, err
	}
	return b.sv.s.Todos.SessionTests(id)
}

func (b board) CreateTodo(projectID string, t mcptools.NewTodo) (model.Todo, error) {
	if err := b.sv.writable(); err != nil {
		return model.Todo{}, err
	}
	return b.sv.addTodo(newTodoFrom(projectID, t), t.Enqueue)
}

// newTodoFrom is the task that create_todo's nt asks for in project
// projectID. Both the board's and a goal coordinator's create_todo use it.
func newTodoFrom(projectID string, nt mcptools.NewTodo) model.Todo {
	return model.Todo{
		ProjectID: projectID, Title: nt.Title, Prompt: nt.Prompt, Priority: nt.Priority,
		DependsOn: nt.DependsOn, BuildsOn: nt.BuildsOn, Model: nt.Model, RunOn: nt.RunOn, Tags: nt.Tags, ParentID: nt.ParentID,
		Prefers: nt.Prefers, PreferWait: nt.PreferWait,
	}
}

func (b board) QueueTodo(id string) (model.Todo, error) {
	if err := b.sv.writable(); err != nil {
		return model.Todo{}, err
	}
	return b.sv.enqueue(id)
}

func (b board) StopTodo(id string) (model.Todo, error) {
	if err := b.sv.writable(); err != nil {
		return model.Todo{}, err
	}
	return b.sv.stop(id)
}

func (b board) RequeueTodo(id string, fresh bool, note string) (model.Todo, error) {
	if err := b.sv.writable(); err != nil {
		return model.Todo{}, err
	}
	if fresh {
		if _, err := b.sv.startOver(context.Background(), id); err != nil {
			return model.Todo{}, err
		}
	}
	if note != "" {
		return b.sv.rework(id, note, nil)
	}
	return b.sv.enqueue(id)
}

// StartNow lets a queued task start despite the weekly pace.
func (b board) StartNow(id string) (model.Todo, error) {
	if err := b.sv.writable(); err != nil {
		return model.Todo{}, err
	}
	return b.sv.startNow(id)
}

// PaceWait is why queued task t waits for the weekly pace, or "".
func (b board) PaceWait(t model.Todo) string { return b.sv.paceWait(t) }

func (b board) UpdateTodo(id string, u mcptools.TodoUpdate) (model.Todo, error) {
	if err := b.sv.writable(); err != nil {
		return model.Todo{}, err
	}
	return b.sv.editTodo(id, u, nil)
}

func (b board) DeleteTodo(id string) error {
	if err := b.sv.writable(); err != nil {
		return err
	}
	return b.sv.removeTodo(context.Background(), id)
}

func (b board) ReportIssue(projectID string, is model.Issue) (mcptools.Reported, error) {
	if err := b.sv.writable(); err != nil {
		return mcptools.Reported{}, err
	}
	is.ProjectID = projectID
	return b.sv.reportIssue(is)
}

// projectChanges reads changes, update_project's settings, as the body of
// PATCH /api/projects/{pid}.
func projectChanges(changes map[string]any) (projectUpdate, error) {
	var req projectUpdate
	b, err := json.Marshal(changes)
	if err != nil {
		return req, err
	}
	if err := json.Unmarshal(b, &req); err != nil {
		return req, fmt.Errorf("%w: %v", errBadRequest, err)
	}
	return req, nil
}

// updateProjectWith changes project id's settings as PATCH
// /api/projects/{pid} does, with its checks, for update_project.
func (sv *service) updateProjectWith(ctx context.Context, id string, changes map[string]any) (model.Project, error) {
	if err := sv.maySetProject(); err != nil {
		return model.Project{}, err
	}
	req, err := projectChanges(changes)
	if err != nil {
		return model.Project{}, err
	}
	return sv.updateProject(ctx, id, req)
}

// maySetProject is nil when the caller may change project settings at
// all: not a planner (the API refuses them every settings route, see
// plannerGate), and not while the org's board is read-only.
func (sv *service) maySetProject() error {
	if sv.c.Planner {
		return fmt.Errorf("%w: %s", errForbidden, errPlanner)
	}
	return sv.writable()
}

// CheckProjectUpdate is nil when the caller may make changes to project id,
// by the checks PATCH /api/projects/{pid} makes before it changes anything:
// asked before the user approves update_project, which checks again.
func (b board) CheckProjectUpdate(id string, changes map[string]any) error {
	sv := b.sv
	if err := sv.maySetProject(); err != nil {
		return err
	}
	req, err := projectChanges(changes)
	if err != nil {
		return err
	}
	ctx := context.Background()
	if err := sv.normalizeProjectUpdate(ctx, &req); err != nil {
		return err
	}
	cur, err := sv.data.GetProject(id)
	if err != nil {
		return err
	}
	if err := sv.checkCommandChange(cur, req, sv.s.projectRunners(cur)); err != nil {
		return err
	}
	if req.Environments != nil {
		return sv.s.checkEnvSettings(sv.c, cur.Environments, *req.Environments)
	}
	return nil
}

// UpdateProject changes project id's settings, for update_project once the
// user approved.
func (b board) UpdateProject(id string, changes map[string]any) (model.Project, error) {
	return b.sv.updateProjectWith(context.Background(), id, changes)
}

// CombineTodos combines drafts into the first, for combine_todos.
func (b board) CombineTodos(ids []string) (model.Todo, error) {
	if err := b.sv.writable(); err != nil {
		return model.Todo{}, err
	}
	if len(ids) == 0 {
		return model.Todo{}, fmt.Errorf("%w: choose at least two drafts", store.ErrBadMerge)
	}
	first, err := b.Todo(ids[0])
	if err != nil {
		return model.Todo{}, err
	}
	return b.sv.combineTodos(first.ProjectID, ids)
}

// ParentTodos puts drafts under a parent, new or existing, for
// group_under_parent.
func (b board) ParentTodos(ids []string, parentID, title string) (model.Todo, error) {
	if err := b.sv.writable(); err != nil {
		return model.Todo{}, err
	}
	if len(ids) == 0 {
		return model.Todo{}, fmt.Errorf("%w: choose the tasks to group", store.ErrBadParent)
	}
	first, err := b.Todo(ids[0])
	if err != nil {
		return model.Todo{}, err
	}
	return b.sv.data.GroupTodos(first.ProjectID, strings.TrimSpace(parentID), title, ids)
}

// GroupTodos proposes how to group drafts of one project for Group &
// combine, for group_todos: nothing changes.
func (b board) GroupTodos(ids []string) (model.GroupProposal, error) {
	if len(ids) == 0 {
		return model.GroupProposal{}, fmt.Errorf("%w: choose at least two drafts", store.ErrBadMerge)
	}
	first, err := b.Todo(ids[0])
	if err != nil {
		return model.GroupProposal{}, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	return b.sv.proposeGroups(ctx, first.ProjectID, ids)
}

// ReadTry is the end of the project's Try terminal, read from the runner
// it runs on (try.go), for the chat's read_try_terminal.
func (b board) ReadTry(projectID string, lines int) (mcptools.TryOutput, error) {
	p, err := b.sv.data.GetProject(projectID)
	if err != nil {
		return mcptools.TryOutput{}, fmt.Errorf("no project %q (see list_projects)", projectID)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	out, err := b.sv.s.readTry(ctx, b.sv.c, p, lines)
	if errors.Is(err, preview.ErrNoTry) {
		return mcptools.TryOutput{}, errors.New("no Try terminal is running for " + p.Name + ": the user opens one with Try in the project view")
	}
	if err != nil {
		return mcptools.TryOutput{}, err
	}
	ss := out.Session
	return mcptools.TryOutput{Runner: ss.Runner, Commit: ss.Commit, Subject: ss.Subject, Ref: ss.Ref, Branch: ss.Branch,
		State: string(ss.State), ExitCode: ss.ExitCode, Text: out.Text}, nil
}

// localComputer is this computer for the fleet tools of /mcp: the board,
// plus reviewing and project settings.
type localComputer struct {
	board
	ctx context.Context
}

func (c localComputer) Projects() ([]model.Project, error) {
	ps, _, err := c.board.Projects()
	return ps, err
}

func (c localComputer) UpdateProject(id string, changes map[string]any) (model.Project, error) {
	return c.sv.updateProjectWith(c.ctx, id, changes)
}

func (c localComputer) Act(id, verb, feedback string) error {
	if err := c.sv.writable(); err != nil {
		return err
	}
	var err error
	switch verb {
	case "enqueue":
		_, err = c.sv.enqueue(id)
	case "start-now":
		_, err = c.sv.startNow(id)
	case "cancel":
		_, _, err = c.sv.cancel(id)
	case "approve":
		_, err = c.sv.approve(id)
	case "rework":
		_, err = c.sv.rework(id, feedback, nil)
	default:
		err = fmt.Errorf("unknown action %q", verb)
	}
	return err
}

func (c localComputer) Text(id, kind string) (string, error) {
	switch kind {
	case "diff":
		return c.sv.diff(c.ctx, id)
	case "log":
		return c.sv.log(id)
	}
	return "", fmt.Errorf("unknown text %q", kind)
}
