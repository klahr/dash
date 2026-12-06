package dispatch

import (
	"bytes"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strings"

	"github.com/klahr/dash/internal/mcptools"
	"github.com/klahr/dash/internal/model"
	"github.com/klahr/dash/internal/perm"
)

// The hub's own record of what its users allowed a task on a runner to call
// on the task's user's remote MCP servers (mcptools.ExtPrefix): a runner's
// owner controls what the runner asks and what it allows by itself, so the
// hub doesn't take the runner's word that a call was approved (see
// ExtCallAllowed).

// ExtGrant is how far the person answering a permission request may allow
// a tool of the task's user's remote MCP servers.
type ExtGrant int

const (
	// ExtRefused: not at all. On someone else's runner, only the task's
	// user may allow the tools of their servers: the runner's owner makes
	// up the requests their runner shows.
	ExtRefused ExtGrant = iota
	// ExtForTask: for the task only, "always" too. The task's user on
	// someone else's runner: an "always" there doesn't go into the
	// project's allowed tools, which would let other tasks on that runner
	// use servers of that name without asking.
	ExtForTask
	// ExtForProject: "always" also allows the tool in the project, as a
	// runner's own "always" does. The task runs on its user's own runner.
	ExtForProject
)

// ErrExtNotYours is the answer to an allow of a tool of the task's user's
// MCP servers by someone who may not allow it (ExtRefused).
var ErrExtNotYours = errors.New("only the task's owner can allow the tools of their MCP servers on someone else's runner")

// maxExtOnce bounds the single-call grants the hub keeps for one task.
const maxExtOnce = 100

// extGrant is what the hub's users allowed one task: single calls, by tool
// and input, and tools for the rest of the task.
type extGrant struct {
	once   []extCall
	always map[string]bool
}

type extCall struct{ tool, input string }

// ExtTool reports whether tool, as Claude Code names it, is a tool of one
// of a run's remote MCP servers.
func ExtTool(tool string) bool {
	return strings.HasPrefix(tool, "mcp__"+mcptools.ExtPrefix)
}

// ExtToolName is how Claude Code names tool of the run's MCP server named
// server, the way the hub compares it with a permission request's tool.
func ExtToolName(server, tool string) string {
	return normalTool("mcp__" + server + "__" + tool)
}

// normalTool is tool with any character outside [A-Za-z0-9_-] as "_", as
// Claude Code names MCP tools.
func normalTool(tool string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '_', r == '-':
			return r
		}
		return '_'
	}, tool)
}

// canonicalInput is input with its object keys sorted and no spaces, so a
// call's arguments compare equal to the input its request showed.
func canonicalInput(input json.RawMessage) string {
	dec := json.NewDecoder(bytes.NewReader(input))
	dec.UseNumber()
	var v any
	if dec.Decode(&v) != nil {
		return ""
	}
	if v == nil {
		v = map[string]any{}
	}
	b, err := json.Marshal(v)
	if err != nil {
		return ""
	}
	return string(b)
}

// grantExt records the hub's user's answer allowing request q (always: its
// tool for the rest of the task, and with project, in the project from now
// on, as a runner's own "always" does).
func (d *Dispatcher) grantExt(q perm.Request, always, project bool) {
	tool := normalTool(q.Tool)
	d.permMu.Lock()
	ids := slices.Collect(maps.Keys(d.extGrants))
	d.permMu.Unlock()
	var over []string // tasks whose runs are over
	for _, id := range ids {
		if id == q.TodoID || d.Store == nil {
			continue
		}
		if t, err := d.Store.GetTodo(id); err != nil || t.Status != model.StatusInProgress {
			over = append(over, id)
		}
	}
	d.permMu.Lock()
	for _, id := range over {
		delete(d.extGrants, id)
	}
	if d.extGrants == nil {
		d.extGrants = map[string]*extGrant{}
	}
	g := d.extGrants[q.TodoID]
	if g == nil {
		g = &extGrant{always: map[string]bool{}}
		d.extGrants[q.TodoID] = g
	}
	if always {
		g.always[tool] = true
	} else {
		if len(g.once) >= maxExtOnce {
			g.once = g.once[1:]
		}
		g.once = append(g.once, extCall{tool: tool, input: canonicalInput(q.Input)})
	}
	d.permMu.Unlock()
	if always && project && d.Store != nil {
		_ = d.Store.AllowTool(q.ProjectID, q.Tool)
	}
}

// ExtCallAllowed reports whether the hub's users allowed hub task todoID,
// of project projectID, to call tool (ExtToolName) with input: the
// project allows the tool (or all of its server's tools), or someone
// allowed it for the rest of the task, or allowed this very call, which
// it uses up.
func (d *Dispatcher) ExtCallAllowed(todoID, projectID, tool string, input json.RawMessage) bool {
	tool = normalTool(tool)
	if d.Store != nil {
		if p, err := d.Store.GetProject(projectID); err == nil {
			server, _, _ := strings.Cut(strings.TrimPrefix(tool, "mcp__"), "__")
			for _, a := range p.AllowedTools {
				a = strings.TrimSpace(a)
				if normalTool(a) == tool || a == "mcp__"+server || a == "mcp__"+server+"__*" {
					return true
				}
			}
		}
	}
	d.permMu.Lock()
	defer d.permMu.Unlock()
	g := d.extGrants[todoID]
	if g == nil {
		return false
	}
	if g.always[tool] {
		return true
	}
	in := canonicalInput(input)
	for i, c := range g.once {
		if c.tool == tool && c.input == in {
			g.once = append(g.once[:i:i], g.once[i+1:]...)
			return true
		}
	}
	return false
}
