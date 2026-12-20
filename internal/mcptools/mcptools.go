// Package mcptools serves Dash's task board as MCP tools: over stdio for
// cmd/dash-mcp, and over streamable HTTP (JSON responses) for the chat's
// Claude Code runs, authenticated by a bearer token per run.
package mcptools

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/klahr/dash/internal/model"
	"github.com/klahr/dash/internal/runtoken"
)

// ServerName is the chat's name for the Dash tools server; distinct from a
// user-registered "dash" (cmd/dash-mcp) and the permission prompt server.
const ServerName = "dash_board"

// ---- JSON-RPC ----

type Request struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type Error struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

// Server answers MCP requests with a fixed tool list.
type Server struct {
	Name, Instructions string
	Tools              []Tool
	// Retry, if set, is asked after a tool fails; true runs the tool once more
	// (e.g. after logging in again).
	Retry func(error) bool
}

// ProtocolVersions are the MCP versions Server speaks, newest first.
var ProtocolVersions = []string{"2025-11-25", "2025-06-18", "2025-03-26", "2024-11-05"}

// negotiate answers a client's protocol version: the same one if supported,
// else the newest this server has (the client may then disconnect).
func negotiate(v string) string {
	if slices.Contains(ProtocolVersions, v) {
		return v
	}
	return ProtocolVersions[0]
}

func (s *Server) Handle(req Request) (any, *Error) {
	switch req.Method {
	case "initialize":
		var p struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		_ = json.Unmarshal(req.Params, &p)
		res := map[string]any{
			"protocolVersion": negotiate(p.ProtocolVersion),
			"capabilities":    map[string]any{"tools": map[string]any{}},
			"serverInfo":      map[string]string{"name": s.Name, "version": "1"},
		}
		if s.Instructions != "" {
			res["instructions"] = s.Instructions
		}
		return res, nil
	case "ping":
		return map[string]any{}, nil
	case "tools/list":
		list := make([]map[string]any, 0, len(s.Tools))
		for _, t := range s.Tools {
			list = append(list, map[string]any{"name": t.Name, "description": t.Desc, "inputSchema": t.schema()})
		}
		return map[string]any{"tools": list}, nil
	case "tools/call":
		var p struct {
			Name      string         `json:"name"`
			Arguments map[string]any `json:"arguments"`
		}
		if err := json.Unmarshal(req.Params, &p); err != nil {
			return nil, &Error{-32602, "invalid params"}
		}
		for _, t := range s.Tools {
			if t.Name == p.Name {
				return s.call(t, Args(p.Arguments)), nil
			}
		}
		return nil, &Error{-32602, "unknown tool " + p.Name}
	default:
		return nil, &Error{-32601, "method not found"}
	}
}

func (s *Server) call(t Tool, a Args) map[string]any {
	res, err := t.Run(a)
	if err != nil && s.Retry != nil && s.Retry(err) {
		res, err = t.Run(a)
	}
	if err != nil {
		return map[string]any{"isError": true, "content": []any{map[string]string{"type": "text", "text": err.Error()}}}
	}
	text, ok := res.(string)
	if !ok {
		b, _ := json.MarshalIndent(res, "", "  ")
		text = string(b)
	}
	return map[string]any{"content": []any{map[string]string{"type": "text", "text": text}}}
}

func response(id json.RawMessage, result any, rerr *Error) map[string]any {
	resp := map[string]any{"jsonrpc": "2.0", "id": id}
	if rerr != nil {
		resp["error"] = rerr
	} else {
		resp["result"] = result
	}
	return resp
}

// ServeStdio reads one JSON-RPC message per line from in and answers on out.
func (s *Server) ServeStdio(in io.Reader, out io.Writer) error {
	sc := bufio.NewScanner(in)
	sc.Buffer(make([]byte, 1<<20), 16<<20)
	enc := json.NewEncoder(out)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var req Request
		if err := json.Unmarshal([]byte(line), &req); err != nil {
			_ = enc.Encode(response(nil, nil, &Error{-32700, "parse error"}))
			continue
		}
		if len(req.ID) == 0 { // notification (e.g. notifications/initialized)
			continue
		}
		result, rerr := s.Handle(req)
		if err := enc.Encode(response(req.ID, result, rerr)); err != nil {
			return err
		}
	}
	return sc.Err()
}

// ServeHTTP answers one JSON-RPC message posted in r.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if v := r.Header.Get("MCP-Protocol-Version"); v != "" && !slices.Contains(ProtocolVersions, v) {
		http.Error(w, "unsupported MCP-Protocol-Version "+v, http.StatusBadRequest)
		return
	}
	var req Request
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<20)).Decode(&req); err != nil {
		_ = json.NewEncoder(w).Encode(response(nil, nil, &Error{-32700, "parse error"}))
		return
	}
	if len(req.ID) == 0 {
		w.WriteHeader(http.StatusAccepted)
		return
	}
	if req.Method == "tools/call" && acceptsStream(r) {
		s.serveStream(w, r, req)
		return
	}
	result, rerr := s.Handle(req)
	_ = json.NewEncoder(w).Encode(response(req.ID, result, rerr))
}

// streamAfter is how long a tool call answers as plain JSON; one that
// takes longer (run_tests) answers as an event stream instead, with a
// progress notification every streamEvery. A client gives up on a request
// that sends nothing for a while (Claude Code's HTTP client after 300s,
// whatever its MCP_TOOL_TIMEOUT), and progress also restarts a client's
// tool timeout where it allows that.
var streamAfter, streamEvery = 5 * time.Second, 30 * time.Second

// acceptsStream reports whether the client of r takes an event stream as
// the answer, as the streamable HTTP transport requires of it.
func acceptsStream(r *http.Request) bool {
	for _, v := range r.Header.Values("Accept") {
		if strings.Contains(v, "text/event-stream") {
			return true
		}
	}
	return false
}

// serveStream answers tool call req: as JSON when it ends within
// streamAfter, else as an event stream of progress notifications ending
// with its result.
func (s *Server) serveStream(w http.ResponseWriter, r *http.Request, req Request) {
	type answer struct {
		result any
		rerr   *Error
	}
	done := make(chan answer, 1)
	go func() {
		result, rerr := s.Handle(req)
		done <- answer{result, rerr}
	}()
	start := time.Now()
	wait := time.NewTimer(streamAfter)
	defer wait.Stop()
	select {
	case a := <-done:
		_ = json.NewEncoder(w).Encode(response(req.ID, a.result, a.rerr))
		return
	case <-r.Context().Done():
		return
	case <-wait.C:
	}
	var p struct {
		Meta struct {
			ProgressToken json.RawMessage `json:"progressToken"`
		} `json:"_meta"`
	}
	_ = json.Unmarshal(req.Params, &p)
	token := p.Meta.ProgressToken
	rc := http.NewResponseController(w)
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.WriteHeader(http.StatusOK)
	event := func(v any) error {
		b, err := json.Marshal(v)
		if err != nil {
			return err
		}
		if _, err := fmt.Fprintf(w, "event: message\ndata: %s\n\n", b); err != nil {
			return err
		}
		return rc.Flush()
	}
	beat := func() error {
		if len(token) == 0 || string(token) == "null" {
			// No token to report progress on: a comment keeps the stream alive.
			if _, err := io.WriteString(w, ": still running\n\n"); err != nil {
				return err
			}
			return rc.Flush()
		}
		took := time.Since(start).Round(time.Second)
		return event(map[string]any{"jsonrpc": "2.0", "method": "notifications/progress", "params": map[string]any{
			"progressToken": token, "progress": took.Seconds(), "message": "still running (" + took.String() + ")",
		}})
	}
	if beat() != nil {
		return
	}
	tick := time.NewTicker(streamEvery)
	defer tick.Stop()
	for {
		select {
		case a := <-done:
			_ = event(response(req.ID, a.result, a.rerr))
			return
		case <-r.Context().Done():
			return
		case <-tick.C:
			if beat() != nil {
				return
			}
		}
	}
}

// ---- tools ----

type Args map[string]any

func (a Args) Str(k string) string {
	s, _ := a[k].(string)
	return strings.TrimSpace(s)
}

// Need is Str for a required argument: it fails with "<k> is required" when
// the argument is missing or blank.
func (a Args) Need(k string) (string, error) {
	if v := a.Str(k); v != "" {
		return v, nil
	}
	return "", fmt.Errorf("%s is required", k)
}

func (a Args) Num(k string, def int) int {
	if f, ok := a[k].(float64); ok {
		return int(f)
	}
	return def
}

// List returns the strings of an array argument (a lone string counts as one).
func (a Args) List(k string) []string {
	var out []string
	switch v := a[k].(type) {
	case []any:
		for _, x := range v {
			if s, ok := x.(string); ok && strings.TrimSpace(s) != "" {
				out = append(out, strings.TrimSpace(s))
			}
		}
	case []string:
		out = v
	case string:
		if v = strings.TrimSpace(v); v != "" {
			out = []string{v}
		}
	}
	return out
}

// Has reports whether k was passed (and isn't null), to tell "not passed"
// from an empty value.
func (a Args) Has(k string) bool {
	v, ok := a[k]
	return ok && v != nil
}

// OptStr is Str, or nil when k wasn't passed.
func (a Args) OptStr(k string) *string {
	if !a.Has(k) {
		return nil
	}
	s := a.Str(k)
	return &s
}

// OptNum is Num, or nil when k wasn't passed.
func (a Args) OptNum(k string) *int {
	if !a.Has(k) {
		return nil
	}
	n := a.Num(k, 0)
	return &n
}

// OptList is List, or nil when k wasn't passed; an empty array gives an
// empty (non-nil) list.
func (a Args) OptList(k string) *[]string {
	if !a.Has(k) {
		return nil
	}
	l := a.List(k)
	if l == nil {
		l = []string{}
	}
	return &l
}

func (a Args) Flag(k string) bool {
	b, _ := a[k].(bool)
	return b
}

// FlagOr is Flag with a default for when k is missing.
func (a Args) FlagOr(k string, def bool) bool {
	if b, ok := a[k].(bool); ok {
		return b
	}
	return def
}

// ObjectArray is the Param type of an array of JSON objects.
const ObjectArray = "array<object>"

// PriorityParam is the Param type of a task priority: a number or a level
// (see ParsePriority).
const PriorityParam = "priority"

type Param struct {
	Name, Type, Desc string
	Required         bool
}

type Tool struct {
	Name, Desc string
	Params     []Param
	Run        func(a Args) (any, error)
}

func (t Tool) schema() map[string]any {
	props := map[string]any{}
	required := []string{}
	for _, p := range t.Params {
		prop := map[string]any{"type": p.Type, "description": p.Desc}
		switch p.Type {
		case "array":
			prop["items"] = map[string]string{"type": "string"}
		case ObjectArray:
			prop["type"], prop["items"] = "array", map[string]string{"type": "object"}
		case PriorityParam:
			prop["type"] = []string{"integer", "string"}
		}
		props[p.Name] = prop
		if p.Required {
			required = append(required, p.Name)
		}
	}
	return map[string]any{"type": "object", "properties": props, "required": required}
}

// buildsOnDesc describes a task's builds_on to Claude.
const buildsOnDesc = "Id of an earlier task in the same project to build on: the new task's first run continues that task's Claude session " +
	"(as a fork; the earlier session stays as it is), so Claude starts out knowing what it explored instead of exploring the code again. " +
	"Use it for a follow-up to a finished task. It waits queued until that task is merged or failed. If that session can't be found " +
	"(the task ran on another runner, or its session was deleted), the task starts fresh with its full prompt."

// parentIDDesc describes a task's parent_id to Claude.
const parentIDDesc = "Id of a parent task (kind parent) in the same project to group the task under on the board. " +
	"A parent only groups tasks and never runs; see group_under_parent to make one."

// priorityDesc describes a task's priority to Claude.
const priorityDesc = `A whole number, or a level as the board shows it: "high" (0) or "urgent" (-1). Prioritised tasks run first, lower before higher (0 is a real priority; urgent is below 0, high 0 and up); unprioritised tasks run after all of them, oldest first.`

// ---- board tools ----

// NewTodo is a task to create.
type NewTodo struct {
	Title, Prompt string
	Priority      *int     // nil: unprioritised (runs after every prioritised task)
	Enqueue       bool     // queue it to run instead of keeping a draft
	DependsOn     []string // ids of tasks that must be merged before it starts
	BuildsOn      string   // id of a task whose Claude session its first run continues
	Model         string   // claude --model: an alias or model id; empty: the default
	RunOn         string   // on a hub: the id of the project's runner it must run on; empty: any
	Prefers       []string // on a hub: runner labels it would rather run on (model.Todo.Prefers)
	PreferWait    int      // minutes it waits for a runner with Prefers; 0: its project's
	Tags          []string // short labels (see model.CleanTags)
	ParentID      string   // the parent task to group it under; empty: none
}

// TodoUpdate changes a task; nil fields stay as they are. ClearPriority
// unsets the priority (Priority must then be nil).
type TodoUpdate struct {
	Title, Prompt *string
	Priority      *int
	ClearPriority bool
	DependsOn     *[]string // replaces the list; empty clears it
	BuildsOn      *string   // "" builds on no task
	Model         *string   // "" goes back to the default model
	RunOn         *string   // a runner id; "" runs on any of the project's runners
	Prefers       *[]string // runner labels it would rather run on; empty clears them
	PreferWait    *int      // minutes it waits for a runner with Prefers; 0: its project's
	Tags          *[]string // replaces the tags; empty clears them
	ParentID      *string   // a parent task to group it under; "" takes it out of its parent
}

// NewRelease is a release to tag: a version ("1.4.0", or a tag in the
// project's tag format) or a bump (patch, minor or major) of the latest
// release, on a commit (default: the tip of origin's default branch).
type NewRelease struct {
	Version, Bump, SHA, Notes string
}

// Release is a release tag that was created and pushed.
type Release struct {
	Tag      string `json:"tag"`
	SHA      string `json:"sha"`
	Previous string `json:"previous,omitempty"` // the release before it
	Notes    string `json:"notes,omitempty"`
	URL      string `json:"url,omitempty"`   // its GitHub release page
	Build    string `json:"build,omitempty"` // "building" while Dash follows its workflow runs
}

// Board is what the board tools need from Dash.
type Board interface {
	// Projects lists projects, and computers that couldn't be reached.
	Projects() (ps []model.Project, unreachable []string, err error)
	// Project finds a project by id or name.
	Project(ref string) (model.Project, error)
	Todos(projectID string) ([]model.Todo, error)
	Todo(id string) (model.Todo, error)
	CreateTodo(projectID string, t NewTodo) (model.Todo, error)
	// QueueTodo queues a task to run.
	QueueTodo(id string) (model.Todo, error)
	// UpdateTodo changes a task's title, prompt, priority or dependencies.
	UpdateTodo(id string, u TodoUpdate) (model.Todo, error)
	// DeleteTodo deletes a task and its worktree.
	DeleteTodo(id string) error
	// ReportIssue adds an issue as a draft task, or bumps the task that has
	// its fingerprint.
	ReportIssue(projectID string, is model.Issue) (Reported, error)
	// CreateRelease tags a commit in the project's tag format and pushes the tag.
	CreateRelease(projectID string, r NewRelease) (Release, error)
}

// Restarter is a Board that stops tasks and queues them again, for
// stop_todo, restart_todo and queue_todo's fresh.
type Restarter interface {
	// StopTodo stops a queued or running task like the board's Cancel, and
	// returns it once it has stopped: a running one failed ("canceled"), a
	// queued one back in draft.
	StopTodo(id string) (model.Todo, error)
	// RequeueTodo queues a draft or failed task. It continues in its
	// worktree and Claude session, with note (if any) as a new note for
	// Claude; fresh drops them and the earlier notes first, so it starts
	// over from the prompt.
	RequeueTodo(id string, fresh bool, note string) (model.Todo, error)
}

// StartNower is a Board that can start a queued task while the queue waits
// for the weekly pace, for queue_todo's start_now, and tell whether a
// queued task waits for the pace, for get_todo and list_todos.
type StartNower interface {
	// StartNow lets a queued task start despite the weekly pace (it sets
	// model.Todo.StartNow). A usage limit, a paused queue, unmerged
	// dependencies and the free lanes still hold it back.
	StartNow(id string) (model.Todo, error)
	// PaceWait is why queued task t waits for the weekly pace (e.g.
	// "Waiting 1h 20m to stay on pace"), or "" when the pace isn't what
	// holds it back.
	PaceWait(t model.Todo) string
}

// tagsDesc describes create_todo's and update_todo's tags.
const tagsDesc = "Short labels for the task, e.g. [\"backend\", \"security\"]: at most 20, each at most 40 characters."

// Options adapt the board tools to where they run.
type Options struct {
	// Project is used when a call names none (the project chat's project).
	Project string
	// Draft makes create_todo keep drafts unless called with draft: false.
	Draft bool
	// Todo is the running task the tools serve, if any: report_issue
	// credits issues to it ("agent:<todo>").
	Todo string
	// Ask asks the chat's user to approve a SelfAskTools call; nil where
	// nobody can, and those tools refuse.
	Ask Approver
}

// Tool names the chat may call; ReadTools never change anything.
var (
	ReadTools  = []string{"list_projects", "list_todos", "get_todo", "get_project", "read_try_terminal", "list_goals", "get_goal", "list_cards", "get_card", "list_deploys", ShowImageTool, ShowFileTool}
	BoardTools = []string{"list_projects", "list_todos", "get_todo", "create_todo", "queue_todo", "stop_todo", "restart_todo", "update_todo", "create_release", "delete_todo",
		"combine_todos", "group_todos", ParentTool, "get_project", UpdateProjectTool,
		"report_issue", "read_try_terminal",
		"list_goals", "get_goal", "create_goal", "update_goal", "pause_goal", "resume_goal", "stop_goal", "delete_goal", "accept_goal_plan", "reject_goal_plan", "message_goal",
		"list_cards", "get_card", "create_card", "update_card", "comment_card", "start_card", "link_card",
		"list_deploys", "deploy", "rollback", "promote",
		ShowImageTool, ShowFileTool}
	// AskTools are board tools a chat never gets without asking: they publish
	// something (a release tag pushed to origin, or a deploy).
	AskTools = []string{"create_release",
		"deploy", "rollback", "promote"}
	// IssueToolNames are the IssueTools; a running task gets them and
	// active_work (TaskToolNames).
	IssueToolNames = []string{"report_issue"}
)

// Tools returns list_projects, list_todos, get_todo, create_todo,
// queue_todo, stop_todo and restart_todo (when b is a Restarter),
// update_todo, create_release and delete_todo; combine_todos when b combines
// drafts (Combiner); group_todos when b groups them (Grouper); group_under_parent
// when b groups tasks under parents (Parenter); get_project and update_project when b changes project
// settings (SettingsBoard); the IssueTools; read_try_terminal when
// b reads Try terminals (TryReader); the goal tools when b manages goals (GoalManager);
// the planning tools when b has the org's plan (CardBoard); the deploy
// tools when b deploys (Deployer); and show_image and show_file.
func Tools(b Board, o Options) []Tool {
	tools := boardTools(b, o)
	if c, ok := b.(Combiner); ok {
		tools = append(tools, CombineTool(c))
	}
	if g, ok := b.(Grouper); ok {
		tools = append(tools, GroupTool(g))
	}
	if pr, ok := b.(Parenter); ok {
		tools = append(tools, ParentTodosTool(pr))
	}
	if sb, ok := b.(SettingsBoard); ok {
		tools = append(tools, ChatProjectTools(sb, o)...)
	}
	tools = append(tools, IssueTools(b, o)...)
	if tr, ok := b.(TryReader); ok {
		tools = append(tools, TryTool(b, tr, o))
	}
	if gm, ok := b.(GoalManager); ok {
		tools = append(tools, GoalManagerTools(b, gm, o)...)
	}
	if cb, ok := b.(CardBoard); ok {
		tools = append(tools, PlanningTools(b, cb, o)...)
	}
	if d, ok := b.(Deployer); ok {
		tools = append(tools, DeployTools(b, d, o)...)
	}
	return append(tools, ShowImage(), ShowFile())
}

// TryOutput is the end of a project's Try terminal and what it runs.
type TryOutput struct {
	Runner   string `json:"runner"`
	Commit   string `json:"commit"`
	Subject  string `json:"subject"`
	Ref      string `json:"ref,omitempty"` // what was asked for; "" for the default branch's tip
	Branch   string `json:"branch"`
	State    string `json:"state"` // live, or crashed once its command ended
	ExitCode *int   `json:"exit_code,omitempty"`
	Text     string `json:"output"`
}

// TryReader is a Board that can read a project's Try terminal: the
// terminal the user tries the project's CLI in, on a runner, at a commit.
type TryReader interface {
	// ReadTry returns the last lines of the project's Try terminal as plain text.
	ReadTry(projectID string, lines int) (TryOutput, error)
}

// TryTool returns read_try_terminal.
func TryTool(b Board, tr TryReader, o Options) Tool {
	pProject, project := projectParam(o)
	return Tool{"read_try_terminal",
		"Read the last lines of the project's Try terminal as plain text: the terminal next to the chat where the user tries the project's CLI, " +
			"with which runner and commit it runs. Call it whenever the user refers to what just happened there (\"that crashed\", \"the last command\", \"this error\"), " +
			"and before filing what they found with report_issue or create_todo, to quote the command and its output and name the commit.",
		[]Param{pProject, {"lines", "integer", "How many of the last lines to return (default 80, at most 5000).", false}},
		func(a Args) (any, error) {
			p, err := project(b, a)
			if err != nil {
				return nil, err
			}
			return tr.ReadTry(p.ID, a.Num("lines", 80))
		}}
}

func projectParam(o Options) (Param, func(b Board, a Args) (model.Project, error)) {
	p := Param{"project", "string", "Project name or id (see list_projects).", true}
	if o.Project != "" {
		p = Param{"project", "string", "Project name or id; defaults to this one.", false}
	}
	return p, func(b Board, a Args) (model.Project, error) {
		ref := a.Str("project")
		if ref == "" {
			ref = o.Project
		}
		return b.Project(ref)
	}
}

// IssueTools returns report_issue: a bug, vulnerability or other problem
// becomes a draft task on the project's Board, tagged with its type,
// severity and source, unless a task has it already (that one is bumped).
func IssueTools(b Board, o Options) []Tool {
	pProject, project := projectParam(o)
	reportDesc := "Report a bug, vulnerability or other problem in the project. It becomes a draft task on the project's Board, " +
		"tagged with its type, severity and source, for the user to queue. " +
		"Use it for problems you notice that are outside what you were asked to do, instead of ignoring them or fixing them here. " +
		"Reporting a problem a task already has adds a report to that task (shown as ×N) instead of another draft."
	return []Tool{
		{"report_issue", reportDesc, []Param{pProject,
			{"title", "string", "One line saying what is wrong.", true},
			{"type", "string", "bug, vuln (security vulnerability) or issue (anything else). Default issue.", false},
			{"severity", "string", "critical, high, medium, low or info. Default medium.", false},
			{"file", "string", "Path of the file, relative to the repository root.", false},
			{"line", "integer", "Line number in file.", false},
			{"details", "string", "Markdown: what happens, why it is wrong, how to reproduce.", false},
			{"fix", "string", "Markdown: how it could be fixed, if you know.", false}},
			func(a Args) (any, error) {
				p, err := project(b, a)
				if err != nil {
					return nil, err
				}
				source := "agent:chat"
				if o.Todo != "" {
					source = "agent:" + o.Todo
				}
				r, err := b.ReportIssue(p.ID, model.Issue{
					Title: a.Str("title"), Type: model.IssueType(a.Str("type")), Severity: model.Severity(a.Str("severity")),
					File: a.Str("file"), Line: a.Num("line", 0), Details: a.Str("details"), Fix: a.Str("fix"),
					Source: source,
				})
				if err != nil {
					return nil, err
				}
				return r.Message(), nil
			}},
	}
}

// Reported is what report_issue did: the task that has the issue now, and
// the outcome.
type Reported struct {
	Todo   model.Todo         `json:"todo"`
	Result model.UpsertResult `json:"result"`
}

// Message says what reporting an issue did, for Claude.
func (r Reported) Message() string {
	t := r.Todo
	switch r.Result {
	case model.UpsertNew:
		return fmt.Sprintf("Added draft task %s, %q, to the Board.", t.ID, t.Title)
	case model.UpsertReopened:
		return fmt.Sprintf("A merged task had fixed this before; it came back, so added draft task %s, %q, to the Board.", t.ID, t.Title)
	case model.UpsertUpdated, model.UpsertKnown:
		return fmt.Sprintf("Task %s, %q (%s), already has this problem; added your report to it (reported %d times).", t.ID, t.Title, t.Status, t.Finding.Reports())
	}
	return string(r.Result)
}

// boardTools returns the tools that list, read, create, queue, change and
// delete a project's tasks, and create_release.
func boardTools(b Board, o Options) []Tool {
	restarter, _ := b.(Restarter)
	starter, _ := b.(StartNower)
	tools := []Tool{
		listProjectsTool(b),
		listTodosTool(b, o, starter),
		getTodoTool(b, starter),
		createTodoTool(b, o),
		queueTodoTool(b, restarter, starter),
	}
	if restarter != nil {
		tools = append(tools, restartTools(b, restarter)...)
	}
	return append(tools,
		updateTodoTool(b),
		createReleaseTool(b, o),
		deleteTodoTool(b),
	)
}

// runOnDesc is the run_on parameter of create_todo and update_todo.
const runOnDesc = "For a project on a hub's runners: the id of the runner the task must run on, one of the project's runners ids; it waits queued while that runner can't take it. Omit it to run on any of them."

// prefersDesc and preferWaitDesc are the prefers and prefer_wait
// parameters of create_todo and update_todo.
const (
	prefersDesc = "For a project on a hub's runners: runner labels the task would rather run on, such as gpu, gpu:nvidia, gpu:apple or cpu:16+. " +
		"It waits for a free runner with all of them, then runs on any of the project's runners once it has waited prefer_wait minutes. A preference, not a requirement."
	preferWaitDesc = "Minutes the task waits for a runner with its prefers labels before it runs on any; 0 or omitted: the project's setting (15 by default)."
)

// modelDesc is the model parameter of create_todo and update_todo.
const modelDesc = "Claude model to run the task on: opus for hard tasks, sonnet or haiku for small ones, or a full model id. " +
	"Omit it for the default."

// paceWait is why queued task t waits for the weekly pace, or "" (also
// when starter is nil).
func paceWait(starter StartNower, t model.Todo) string {
	if starter == nil || t.Status != model.StatusQueued {
		return ""
	}
	return starter.PaceWait(t)
}

// listProjectsTool returns list_projects.
func listProjectsTool(b Board) Tool {
	return Tool{"list_projects", "List the projects on every computer in this Dash.", nil,
		func(a Args) (any, error) {
			ps, unreachable, err := b.Projects()
			if err != nil {
				return nil, err
			}
			type row struct {
				ID            string `json:"id"`
				Name          string `json:"name"`
				Machine       string `json:"machine"`
				Path          string `json:"path"`
				DefaultBranch string `json:"default_branch"`
				MergeMode     string `json:"merge_mode,omitempty"`
			}
			out := struct {
				Projects    []row    `json:"projects"`
				Unreachable []string `json:"unreachable,omitempty"`
			}{Projects: []row{}, Unreachable: unreachable}
			for _, p := range ps {
				out.Projects = append(out.Projects, row{p.ID, p.Name, p.Machine, p.Path, p.DefaultBranch, p.MergeMode})
			}
			return out, nil
		}}
}

// listTodosTool returns list_todos.
func listTodosTool(b Board, o Options, starter StartNower) Tool {
	pProject, project := projectParam(o)
	return Tool{"list_todos", "List a project's tasks (id, title, status, tags), optionally filtered by status or tag. " +
		"A parent task (kind parent) groups tasks on the board and never runs; its children have its id in parent_id. " +
		"Drafts made from reported problems (scans, report_issue) have tags for their type (bug, security, issue), severity (critical, high, medium, low, info) " +
		"and source (scan:<name> or reported), and reports, how many times the problem was reported. " +
		"Tasks merged more than 14 days ago are left out unless status is merged or since is given.", []Param{pProject,
		{"status", "string", "Only this status: draft, queued, in_progress, review, merging, merged or failed.", false},
		{"tag", "string", "Only tasks with this tag (case does not matter), e.g. security, high or scan:security.", false},
		{"since", "string", "Only tasks changed on or after this date (2006-01-02 or an RFC 3339 time).", false},
		{"limit", "integer", "At most this many tasks.", false}},
		func(a Args) (any, error) {
			p, err := project(b, a)
			if err != nil {
				return nil, err
			}
			var since time.Time
			if s := a.Str("since"); s != "" {
				if since, err = parseSince(s); err != nil {
					return nil, err
				}
			}
			limit := a.Num("limit", 0)
			if limit < 0 {
				return nil, errors.New("limit must not be negative")
			}
			ts, err := b.Todos(p.ID)
			if err != nil {
				return nil, err
			}
			status := a.Str("status")
			tag := strings.TrimSpace(a.Str("tag"))
			// Old merged tasks are history: by default they stay out of
			// the list, so it doesn't grow with every task ever made.
			var oldMerged time.Time
			if status == "" && since.IsZero() {
				oldMerged = time.Now().Add(-listMergedFor)
			}
			// Indexed once: Blockers would index all of ts for each task.
			byID := model.TodosByID(ts)
			type row struct {
				ID        string           `json:"id"`
				Title     string           `json:"title"`
				Status    model.TodoStatus `json:"status"`
				Priority  *int             `json:"priority"` // null: unprioritised
				DependsOn []string         `json:"depends_on,omitempty"`
				BuildsOn  string           `json:"builds_on,omitempty"`
				WaitingOn []string         `json:"waiting_on,omitempty"` // dependencies not merged yet, or the task it builds on while unfinished
				Error     string           `json:"error,omitempty"`
				StartNow  bool             `json:"start_now,omitempty"`
				Waiting   string           `json:"waiting,omitempty"` // "pace": it waits for the weekly pace
				Tags      []string         `json:"tags,omitempty"`
				Severity  model.Severity   `json:"severity,omitempty"` // of a task made from reported problems: the worst
				Reports   int              `json:"reports,omitempty"`  // how many times its problems were reported, when more than once
				Kind      string           `json:"kind,omitempty"`     // "parent": a parent task, which groups others and never runs
				ParentID  string           `json:"parent_id,omitempty"`
			}
			out := []row{}
			// The pace holds back every task of a project alike, so it is
			// asked once.
			pace, paceKnown := "", false
			for _, t := range ts {
				if limit > 0 && len(out) >= limit {
					break
				}
				if status != "" && string(t.Status) != status {
					continue
				}
				if !since.IsZero() && t.UpdatedAt.Before(since) {
					continue
				}
				if !oldMerged.IsZero() && t.Status == model.StatusMerged && t.UpdatedAt.Before(oldMerged) {
					continue
				}
				if tag != "" && !slices.ContainsFunc(t.Tags, func(x string) bool { return strings.EqualFold(x, tag) }) {
					continue
				}
				var waiting []string
				for _, d := range t.BlockersIn(byID) {
					waiting = append(waiting, d.ID)
				}
				r := row{ID: t.ID, Title: t.Title, Status: t.Status, Priority: t.Priority, DependsOn: t.DependsOn, BuildsOn: t.BuildsOn,
					WaitingOn: waiting, Error: t.Error, StartNow: t.StartNow, Tags: t.Tags, Severity: t.Finding.Severity(),
					Kind: t.Kind, ParentID: t.ParentID}
				if n := t.Finding.Reports(); n > 1 {
					r.Reports = n
				}
				if t.Status == model.StatusQueued && !t.Paused && !t.StartNow && len(waiting) == 0 {
					if !paceKnown {
						pace, paceKnown = paceWait(starter, t), true
					}
					if pace != "" {
						r.Waiting = "pace"
					}
				}
				out = append(out, r)
			}
			return out, nil
		}}
}

// getTodoTool returns get_todo.
func getTodoTool(b Board, starter StartNower) Tool {
	return Tool{"get_todo", "Show a task: prompt, status, tags, dependencies (depends_on), feedback, test results, diff size, pull request, and each Claude run's kind, tokens, turns and cost (run_stats). " +
		"A task made from reported problems has finding: each problem's fingerprint, severity, file and line, and how many times and by whom it was reported. " +
		"A queued task that waits for the weekly pace has waiting \"pace\" and pace_reason; start_now is set once the user asked to start it now. " +
		"parent_id is the parent task it is grouped under; a parent task has kind parent.", []Param{PTodo},
		func(a Args) (any, error) {
			if _, err := a.Need("todo"); err != nil {
				return nil, err
			}
			t, err := b.Todo(a.Str("todo"))
			if err != nil {
				return nil, err
			}
			why := ""
			if !t.Paused && !t.StartNow {
				why = paceWait(starter, t)
			}
			if why == "" {
				return t, nil
			}
			return struct {
				model.Todo
				Waiting    string `json:"waiting"`     // "pace", in place of the task's own reason
				PaceReason string `json:"pace_reason"` // e.g. "Waiting 1h 20m to stay on pace"
			}{t, "pace", why}, nil
		}}
}

// createTodoTool returns create_todo.
func createTodoTool(b Board, o Options) Tool {
	pProject, project := projectParam(o)
	createDesc := "Create a task for Claude to work on. It is queued to run unless draft is true."
	draftDesc := "Keep it as a draft instead of queueing it."
	if o.Draft {
		createDesc = "Create a task for Claude to work on. It stays a draft on the board unless draft is false."
		draftDesc = "false queues it to run right away; only when the user asks for that (default true)."
	}
	return Tool{"create_todo", createDesc, []Param{pProject,
		{"prompt", "string", "The task for Claude (the title alone is enough for small tasks).", false},
		{"title", "string", "Short title (generated from the prompt if empty).", false},
		{"priority", PriorityParam, priorityDesc + " Omit it to leave the task unprioritised.", false},
		{"depends_on", "array", "Ids of tasks in the same project that must be merged before this one starts; it waits queued until then.", false},
		{"builds_on", "string", buildsOnDesc, false},
		{"model", "string", modelDesc, false},
		{"run_on", "string", runOnDesc, false},
		{"prefers", "array", prefersDesc, false},
		{"prefer_wait", "number", preferWaitDesc, false},
		{"tags", "array", tagsDesc, false},
		{"parent_id", "string", parentIDDesc, false},
		{"draft", "boolean", draftDesc, false}},
		func(a Args) (any, error) {
			p, err := project(b, a)
			if err != nil {
				return nil, err
			}
			if a.Str("title") == "" && a.Str("prompt") == "" {
				return nil, errors.New("title or prompt is required")
			}
			prio, err := a.OptPriority("priority")
			if err != nil {
				return nil, err
			}
			return b.CreateTodo(p.ID, NewTodo{
				Title: a.Str("title"), Prompt: a.Str("prompt"),
				Priority: prio, Enqueue: !a.FlagOr("draft", o.Draft),
				DependsOn: a.List("depends_on"), BuildsOn: a.Str("builds_on"), Model: a.Str("model"), RunOn: a.Str("run_on"),
				Prefers: a.List("prefers"), PreferWait: a.Num("prefer_wait", 0),
				Tags: a.List("tags"), ParentID: a.Str("parent_id"),
			})
		}}
}

// queueTodoTool returns queue_todo; restarter adds its fresh parameter and
// starter its start_now (either may be nil).
func queueTodoTool(b Board, restarter Restarter, starter StartNower) Tool {
	queueDesc := "Queue a draft or failed task to run; only when the user asks to start, run or retry it. " +
		"A failed task continues in its worktree and Claude session, like dragging its card from Review to Queued."
	queueParams := []Param{PTodo}
	if restarter != nil {
		queueDesc = "Queue a draft or failed task to run; only when the user asks to start, run or retry it."
		queueParams = append(queueParams, Param{"fresh", "boolean", freshDesc, false})
	}
	if starter != nil {
		queueDesc += " With start_now it also takes a task that is already queued."
		queueParams = append(queueParams, Param{"start_now", "boolean", startNowDesc, false})
	}
	return Tool{"queue_todo", queueDesc, queueParams,
		func(a Args) (any, error) {
			if _, err := a.Need("todo"); err != nil {
				return nil, err
			}
			t, err := b.Todo(a.Str("todo"))
			if err != nil {
				return nil, err
			}
			now := a.Flag("start_now") && starter != nil
			switch {
			case now && t.Status == model.StatusQueued:
				// Already queued: only Start now.
			case t.Status != model.StatusDraft && t.Status != model.StatusFailed:
				if now {
					return nil, fmt.Errorf("task %q is %s; only draft, failed and queued tasks can start now", t.ID, t.Status)
				}
				return nil, fmt.Errorf("task %q is %s; only draft and failed tasks can be queued", t.ID, t.Status)
			case a.Flag("fresh") && restarter != nil:
				t, err = restarter.RequeueTodo(t.ID, true, "")
			default:
				t, err = b.QueueTodo(t.ID)
			}
			if err != nil {
				return nil, err
			}
			if now {
				st, err := starter.StartNow(t.ID)
				if err != nil {
					// Just queued, it may have started already.
					if cur, gerr := b.Todo(t.ID); gerr == nil && cur.Status == model.StatusInProgress {
						return queued(cur), nil
					}
					return nil, err
				}
				t = st
			}
			return queued(t), nil
		}}
}

// updateTodoTool returns update_todo.
func updateTodoTool(b Board) Tool {
	return Tool{"update_todo", "Change a task's title, prompt, priority, dependencies, the task it builds on, its model, the runner it runs on, the runner labels it prefers or its tags; only the given fields change. " +
		"The prompt can only be changed while the task is a draft, queued or failed.", []Param{PTodo,
		{"title", "string", "New short title.", false},
		{"prompt", "string", "New task for Claude.", false},
		{"priority", PriorityParam, priorityDesc + ` "none" or null unsets it.`, false},
		{"clear_priority", "boolean", "Unset the priority: the task runs after every prioritised one, oldest first.", false},
		{"depends_on", "array", "Ids of tasks in the same project that must be merged before this one starts; replaces the list, an empty array clears it.", false},
		{"builds_on", "string", buildsOnDesc + " An empty string builds on none. It can only be changed while the task is a draft, queued or failed.", false},
		{"model", "string", modelDesc + " An empty string goes back to the default; a new model applies from the task's next run.", false},
		{"run_on", "string", runOnDesc + " An empty string runs it on any of them. It can only be changed while the task is a draft, queued or failed.", false},
		{"prefers", "array", prefersDesc + " Replaces the list; an empty array clears it.", false},
		{"prefer_wait", "number", preferWaitDesc, false},
		{"tags", "array", tagsDesc + " Replaces the task's tags; an empty array clears them.", false},
		{"parent_id", "string", parentIDDesc + " An empty string takes it out of its parent (a parent left with one task dissolves). Only drafts move into a parent.", false}},
		func(a Args) (any, error) {
			if _, err := a.Need("todo"); err != nil {
				return nil, err
			}
			u := TodoUpdate{Title: a.OptStr("title"), Prompt: a.OptStr("prompt"), DependsOn: a.OptList("depends_on"), BuildsOn: a.OptStr("builds_on"), Model: a.OptStr("model"), RunOn: a.OptStr("run_on"), Tags: a.OptList("tags"),
				ParentID: a.OptStr("parent_id"), Prefers: a.OptList("prefers"), PreferWait: a.OptNum("prefer_wait")}
			if _, ok := a["priority"]; ok {
				prio, err := a.OptPriority("priority")
				if err != nil {
					return nil, err
				}
				u.Priority, u.ClearPriority = prio, prio == nil // null or "none" unsets it
			}
			if a.Flag("clear_priority") {
				if u.Priority != nil {
					return nil, errors.New("pass priority or clear_priority, not both")
				}
				u.ClearPriority = true
			}
			if u.Title == nil && u.Prompt == nil && u.Priority == nil && !u.ClearPriority && u.DependsOn == nil && u.BuildsOn == nil && u.Model == nil && u.RunOn == nil && u.Tags == nil && u.ParentID == nil && u.Prefers == nil && u.PreferWait == nil {
				return nil, errors.New("nothing to change: pass title, prompt, priority, clear_priority, depends_on, builds_on, model, run_on, prefers, prefer_wait, tags or parent_id")
			}
			t, err := b.UpdateTodo(a.Str("todo"), u)
			if err != nil {
				return nil, err
			}
			deps := t.DependsOn
			if deps == nil {
				deps = []string{}
			}
			return struct {
				ID         string           `json:"id"`
				Title      string           `json:"title"`
				Status     model.TodoStatus `json:"status"`
				Priority   *int             `json:"priority"`
				DependsOn  []string         `json:"depends_on"`
				BuildsOn   string           `json:"builds_on,omitempty"`
				Model      string           `json:"model,omitempty"`
				RunOn      string           `json:"run_on,omitempty"`
				Prefers    []string         `json:"prefers,omitempty"`
				PreferWait int              `json:"prefer_wait,omitempty"`
				Tags       []string         `json:"tags,omitempty"`
				ParentID   string           `json:"parent_id,omitempty"`
			}{t.ID, t.Title, t.Status, t.Priority, deps, t.BuildsOn, t.Model, t.RunOn, t.Prefers, t.PreferWait, t.Tags, t.ParentID}, nil
		}}
}

// createReleaseTool returns create_release.
func createReleaseTool(b Board, o Options) Tool {
	pProject, project := projectParam(o)
	return Tool{"create_release", "Tag a release: an annotated tag in the project's tag format (e.g. vX.Y.Z), pushed to origin, " +
		"which starts the repository's release workflow (its release build). Tagging only tags: the environments with source releases that deploy on their own " +
		"then deploy it once its release build passes; deploy it anywhere else with deploy. Only when the user asks for a release. Give version or bump.", []Param{pProject,
		{"version", "string", "The version, e.g. \"1.4.0\", or a pre-release such as \"1.4.1-rc.1\" (or a full tag in the project's format).", false},
		{"bump", "string", "Instead of version: patch, minor or major, from the latest release tag (the first release is 0.1.0; from a pre-release such as 1.4.1-rc.1, patch is its final release 1.4.1).", false},
		{"sha", "string", "Commit to tag; it must be on origin (default: the tip of origin's default branch).", false},
		{"notes", "string", "Release notes for the tag message (default: the Dash tasks merged since the previous release).", false}},
		func(a Args) (any, error) {
			p, err := project(b, a)
			if err != nil {
				return nil, err
			}
			if a.Str("version") == "" && a.Str("bump") == "" {
				return nil, errors.New("give a version (e.g. 1.4.0) or a bump (patch, minor or major)")
			}
			return b.CreateRelease(p.ID, NewRelease{Version: a.Str("version"), Bump: a.Str("bump"), SHA: a.Str("sha"), Notes: a.Str("notes")})
		}}
}

// deleteTodoTool returns delete_todo.
func deleteTodoTool(b Board) Tool {
	return Tool{"delete_todo", "Delete a draft, queued or failed task; only when the user asks to remove it (e.g. a draft made by mistake).", []Param{PTodo},
		func(a Args) (any, error) {
			if _, err := a.Need("todo"); err != nil {
				return nil, err
			}
			t, err := b.Todo(a.Str("todo"))
			if err != nil {
				return nil, err
			}
			switch t.Status {
			case model.StatusDraft, model.StatusQueued, model.StatusFailed:
			default:
				return nil, fmt.Errorf("task %q is %s; only draft, queued or failed tasks can be deleted here", t.ID, t.Status)
			}
			if err := b.DeleteTodo(t.ID); err != nil {
				return nil, err
			}
			return fmt.Sprintf("Deleted task %s (%s).", t.ID, t.Title), nil
		}}
}

// freshDesc is the fresh parameter of queue_todo and restart_todo.
const freshDesc = "true starts over: a new worktree from the default branch and a new Claude session, from the prompt alone, without earlier notes for Claude. " +
	"false (the default) continues in the task's worktree and Claude session, " +
	"like dragging the card from Review to Queued."

// startNowDesc is queue_todo's start_now parameter.
const startNowDesc = "true starts the task now even though the queue waits for the weekly pace (get_todo shows waiting \"pace\"); " +
	"it also takes a task that is already queued. Only when the user asks to start this task now or despite the pace: " +
	"it doesn't turn pacing off for other tasks, and a usage limit, a paused queue, unmerged dependencies or no free lane still hold it back."

// queued is what queue_todo and restart_todo answer.
func queued(t model.Todo) any {
	return struct {
		ID       string           `json:"id"`
		Title    string           `json:"title"`
		Status   model.TodoStatus `json:"status"`
		StartNow bool             `json:"start_now,omitempty"`
	}{t.ID, t.Title, t.Status, t.StartNow}
}

// restartTools returns stop_todo and restart_todo.
func restartTools(b Board, r Restarter) []Tool {
	return []Tool{
		{"stop_todo", "Stop a queued or running task, like Cancel on the board: a running one ends failed (\"canceled\"), keeping its worktree " +
			"and Claude session; a queued one goes back to draft. Only when the user asks to stop or restart a task.", []Param{PTodo},
			func(a Args) (any, error) {
				if _, err := a.Need("todo"); err != nil {
					return nil, err
				}
				t, err := b.Todo(a.Str("todo"))
				if err != nil {
					return nil, err
				}
				if t.Status != model.StatusQueued && t.Status != model.StatusInProgress {
					return nil, fmt.Errorf("task %q is %s; only queued or running tasks can be stopped", t.ID, t.Status)
				}
				if t, err = r.StopTodo(t.ID); err != nil {
					return nil, err
				}
				return struct {
					ID     string           `json:"id"`
					Title  string           `json:"title"`
					Status model.TodoStatus `json:"status"`
					Error  string           `json:"error,omitempty"`
				}{t.ID, t.Title, t.Status, t.Error}, nil
			}},
		{"restart_todo", "Run a running, queued or failed task again in one call: stop it if needed, change its prompt or title if given, and queue it. " +
			"Only when the user asks to restart or rerun a task.", []Param{PTodo,
			{"prompt", "string", "New task for Claude.", false},
			{"title", "string", "New short title.", false},
			{"fresh", "boolean", freshDesc + " Without fresh, a new prompt reaches Claude as a note in its session.", false}},
			func(a Args) (any, error) {
				if _, err := a.Need("todo"); err != nil {
					return nil, err
				}
				t, err := b.Todo(a.Str("todo"))
				if err != nil {
					return nil, err
				}
				switch t.Status {
				case model.StatusInProgress, model.StatusQueued:
					if t, err = r.StopTodo(t.ID); err != nil {
						return nil, err
					}
				case model.StatusFailed:
				default:
					return nil, fmt.Errorf("task %q is %s; only running, queued or failed tasks can be restarted", t.ID, t.Status)
				}
				u := TodoUpdate{Title: a.OptStr("title"), Prompt: a.OptStr("prompt")}
				if u.Title != nil || u.Prompt != nil {
					if _, err := b.UpdateTodo(t.ID, u); err != nil {
						return nil, err
					}
				}
				fresh, note := a.Flag("fresh"), ""
				if u.Prompt != nil && !fresh && (t.SessionID != "" || t.Runner != "") {
					// A continued session never sees the prompt again.
					note = "The task's instructions have changed. Follow these from now on:\n\n" + *u.Prompt
				}
				if t, err = r.RequeueTodo(t.ID, fresh, note); err != nil {
					return nil, err
				}
				return queued(t), nil
			}},
	}
}

// FleetReadTools are the FleetTools that only look.
var FleetReadTools = []string{"list_projects", "list_todos", "get_todo", "get_diff", "get_log", "get_project", "list_goals", "get_goal", "list_cards", "get_card"}

// ReadOnly returns tools with those not in read made to fail with err: a
// read-only caller still sees every tool, and learns why one doesn't work.
func ReadOnly(tools []Tool, read []string, err error) []Tool {
	out := make([]Tool, len(tools))
	for i, t := range tools {
		if !slices.Contains(read, t.Name) {
			t.Run = func(Args) (any, error) { return nil, err }
		}
		out[i] = t
	}
	return out
}

// PTodo is the task id parameter.
var PTodo = Param{"todo", "string", "Task id.", true}

// ---- HTTP endpoint for chat runs ----

// Tokens holds the bearer tokens of running chat turns.
type Tokens struct {
	m runtoken.Map[Scope]
	// Ext, if set, lists the user's remote MCP servers (internal/mcpext) a
	// run with a scope may use besides Dash's own (see ExtServers).
	Ext func(ctx context.Context, sc Scope) []ExtServer
}

// Scope is what a token's tools serve and for whom.
type Scope struct {
	// Org and User are who the run acts as: the chat's user in their active
	// org, or the task's creator in the task's org. Both are required; the
	// tools only reach Org.
	Org, User int64
	Project   string // default project ("" for the general chat)
	Todo      string // set for a running task, which only gets the TaskTools
	// Hub marks a runner's run of its hub's work (a hub task, or a chat the
	// hub asked for): its tools are the hub's board, never this Dash's.
	// HubProject and HubTodo are then the hub's ids for the run's project
	// and task.
	Hub                 bool
	HubProject, HubTodo string
	// Goal is the goal whose coordinator the run is (in Project): its
	// tools are GoalTools, for that goal only. HubGoal is the hub's id of
	// it, for a Hub scope.
	Goal, HubGoal string
	// Ask asks the chat's user to approve a SelfAskTools call (nil: nobody
	// can, and those tools refuse). Only the chat's own tools get it.
	Ask Approver
}

type callerKey struct{}

type goalKey struct{}

// WithGoal makes chat turns run with ctx a coordinator of goalID: their
// Dash tools are that goal's (GoalTools). On a runner running its hub's
// chat, goalID is the hub's id of the goal.
func WithGoal(ctx context.Context, goalID string) context.Context {
	return context.WithValue(ctx, goalKey{}, goalID)
}

// GoalFrom is the goal WithGoal put in ctx ("" for none).
func GoalFrom(ctx context.Context) string {
	g, _ := ctx.Value(goalKey{}).(string)
	return g
}

type hubKey struct{}

// ForHub makes chat turns run with ctx, which run for this runner's hub,
// serve the hub's board: hubProject is the hub's id of the chat's project
// ("" for the general chat).
func ForHub(ctx context.Context, hubProject string) context.Context {
	return context.WithValue(ctx, hubKey{}, hubProject)
}

// HubFrom is the hub project ForHub put in ctx; ok is false for a turn
// that isn't the hub's.
func HubFrom(ctx context.Context) (hubProject string, ok bool) {
	hubProject, ok = ctx.Value(hubKey{}).(string)
	return
}

// Caller is who a run acts as: a user in an org.
type Caller = model.Owner

// WithCaller makes chat turns run with ctx serve the Dash tools as c.
func WithCaller(ctx context.Context, c Caller) context.Context {
	return context.WithValue(ctx, callerKey{}, c)
}

// CallerFrom is the caller WithCaller put in ctx.
func CallerFrom(ctx context.Context) (Caller, bool) {
	c, ok := ctx.Value(callerKey{}).(Caller)
	return c, ok && c.Valid()
}

// Register issues a token for one chat run of c; projectID is the default
// project for the tools ("" for none), and ask, if set, asks the chat's user
// to approve the SelfAskTools. Call release when the run ends.
func (t *Tokens) Register(c Caller, projectID string, ask Approver) (token string, release func()) {
	return t.register(Scope{Org: c.Org, User: c.User, Project: projectID, Ask: ask})
}

// RegisterGoal issues a token for one turn of goalID's coordinator, acting
// as c in projectID: its tools are GoalTools. Call release when the run ends.
func (t *Tokens) RegisterGoal(c Caller, projectID, goalID string) (token string, release func()) {
	return t.register(Scope{Org: c.Org, User: c.User, Project: projectID, Goal: goalID})
}

// RegisterHubGoal is RegisterHub for a turn of the hub's goal hubGoal's
// coordinator: the hub serves it that goal's tools.
func (t *Tokens) RegisterHubGoal(c Caller, hubProject, hubGoal string) (token string, release func()) {
	return t.register(Scope{Org: c.Org, User: c.User, Hub: true, HubProject: hubProject, HubGoal: hubGoal})
}

// RegisterTask issues a token for one run of a task, acting as c (the
// task's user and org): its tools are the TaskTools for the task's project.
// Call release when the run ends.
func (t *Tokens) RegisterTask(c Caller, projectID, todoID string) (token string, release func()) {
	return t.register(Scope{Org: c.Org, User: c.User, Project: projectID, Todo: todoID})
}

// RegisterHub issues a token for one chat run of c that this runner runs
// for its hub: its tools are the hub's board, defaulting to the hub's
// project hubProject; ask is as for Register. Call release when the run ends.
func (t *Tokens) RegisterHub(c Caller, hubProject string, ask Approver) (token string, release func()) {
	return t.register(Scope{Org: c.Org, User: c.User, Hub: true, HubProject: hubProject, Ask: ask})
}

func (t *Tokens) register(sc Scope) (token string, release func()) {
	return t.m.Register(sc)
}

// Handler serves POST /mcp/dash for the chat's Claude Code runs.
type Handler struct {
	Tokens *Tokens
	// Board is the board a token's scope may use: its org's, as its user.
	Board func(Scope) (Board, error)
	// Hub, if set, serves a scope's calls on another Dash (a runner's hub)
	// and reports whether it did; a scope it doesn't take is served here.
	// A Hub scope (Scope.Hub) is never served here.
	Hub func(w http.ResponseWriter, r *http.Request, sc Scope) bool
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var tokens *runtoken.Map[Scope]
	if h.Tokens != nil {
		tokens = &h.Tokens.m
	}
	sc, ok := runtoken.FromRequest(w, r, tokens)
	if !ok {
		return
	}
	if sc.Todo == "" {
		// show_image and show_file read a file on the computer the chat runs on: this
		// one, also for a run of a hub's chat, whose other calls go to the hub.
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 4<<20))
		if err != nil {
			http.Error(w, "request too large", http.StatusRequestEntityTooLarge)
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(body))
		if CallsTool(body, ShowImageTool) || CallsTool(body, ShowFileTool) {
			(&Server{Name: ServerName, Tools: []Tool{ShowImage(), ShowFile()}}).ServeHTTP(w, r)
			return
		}
	}
	if h.Hub != nil && h.Hub(w, r, sc) {
		return
	}
	if sc.Hub {
		// The hub's work changes the hub's board or nothing: a copy here
		// would be on a board nobody sees.
		http.Error(w, "this run's board is its hub's, which this Dash can't reach", http.StatusBadGateway)
		return
	}
	h.Serve(w, r, sc)
}

// Serve answers r with the tools of sc, which the caller vouches for.
func (h *Handler) Serve(w http.ResponseWriter, r *http.Request, sc Scope) {
	if !(Caller{Org: sc.Org, User: sc.User}).Valid() { // every run acts as a user in an org
		http.Error(w, "this run acts for no user in no organization", http.StatusForbidden)
		return
	}
	board, err := h.Board(sc)
	if err != nil {
		http.Error(w, err.Error(), http.StatusForbidden)
		return
	}
	srv := &Server{
		Name:         ServerName,
		Instructions: "The tasks on the Dash board. Each runs Claude Code in its own git worktree once queued.",
		Tools:        Tools(board, Options{Project: sc.Project, Draft: true, Ask: sc.Ask}),
	}
	pb, planner := board.(PlannerBoard)
	switch {
	case planner:
		srv.Instructions = PlannerInstructions
		srv.Tools = PlannerTools(pb)
	case sc.Todo != "":
		srv.Instructions = "Report problems you notice outside your task as draft tasks on the project's Board (report_issue), " +
			"and see what the project's other tasks are working on (active_work)."
		srv.Tools = TaskTools(board, Options{Project: sc.Project, Todo: sc.Todo})
	case sc.Goal != "":
		gb, ok := board.(GoalBoard)
		if !ok {
			http.Error(w, "this Dash has no goals", http.StatusForbidden)
			return
		}
		srv.Instructions = GoalInstructions
		// create_todo queues by default: the goal's board keeps drafts in "ask" mode.
		srv.Tools = GoalTools(gb, Options{Project: sc.Project})
	}
	srv.ServeHTTP(w, r)
}

// ServerConfig is the --mcp-config entry for the endpoint at baseURL.
func ServerConfig(baseURL, token string) map[string]any {
	return map[string]any{
		"type":    "http",
		"url":     strings.TrimRight(baseURL, "/") + "/mcp/dash",
		"headers": map[string]string{"Authorization": "Bearer " + token},
	}
}

// listMergedFor is how long list_todos keeps listing a merged task by
// default, counted from its last change (its merge).
const listMergedFor = 14 * 24 * time.Hour

// parseSince reads list_todos' since: a date (in local time) or an RFC 3339
// time.
func parseSince(s string) (time.Time, error) {
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t, nil
	}
	if t, err := time.ParseInLocation(time.DateOnly, s, time.Local); err == nil {
		return t, nil
	}
	return time.Time{}, fmt.Errorf("since %q is not a date (2006-01-02) or an RFC 3339 time", s)
}
