package api

import (
	"net/http"
	"strings"

	"github.com/klahr/dash/internal/claudecli"
	"github.com/klahr/dash/internal/model"
	"github.com/klahr/dash/internal/tunnel"
)

// The runner a task is set to run on (model.Todo.RunOn) must do the work of
// the task's owners (model.Todo.WorkFor). One check says whether it does,
// runnerRefuses: the runner picker's list (runOnChoices), picking a runner
// (runOn), and the store when a task's owners change (runOnRefuses, set as
// the store's RunOnCheck), all use it.

// runnerRefuses says why runner r doesn't do work for users ("" when it
// does): tunnel.Runner.WorksFor.
func runnerRefuses(r tunnel.Runner, users []int64) string {
	if ok, why := r.WorksFor(users); !ok {
		return why
	}
	return ""
}

// runOnRefuses is the store's RunOnCheck: why the runner task t is set to
// run on doesn't take it now that it is its owners', for the note on the
// task ("c-box is c's runner and only takes c's tasks; this task is now
// u's"). "" when it takes it, or isn't a runner this hub knows.
func (s *Server) runOnRefuses(t model.Todo) string {
	h := s.fleet()
	if t.RunOn == "" || h == nil {
		return ""
	}
	r, ok := h.Get(t.RunOn)
	if !ok {
		return ""
	}
	why := runnerRefuses(r, t.WorkFor())
	if why == "" {
		return ""
	}
	return why + "; this task is now " + s.whose(t.WorkFor())
}

// whose names the owners of work for users, for notes anyone may read:
// "anna's", "joachim's and anna's", "no one's".
func (s *Server) whose(users []int64) string {
	var names []string
	for _, u := range users {
		switch u {
		case 0:
			names = append(names, "no one's (Dash made it)")
		case model.DeletedUser:
			names = append(names, "a deleted account's")
		default:
			name := s.username(u)
			if name == "" {
				name = "a former member"
			}
			names = append(names, name+"'s")
		}
	}
	if len(names) == 0 {
		return "no one's"
	}
	return strings.Join(names, " and ")
}

// runOnChoice is one runner in the runner picker of a task.
type runOnChoice struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// Why is why it can't be picked ("": it can), and Short the same in a
	// few words, for the list ("anna's: it doesn't take your task").
	Why   string `json:"why,omitempty"`
	Short string `json:"short,omitempty"`
}

// runOnChoices is what the runner picker offers the caller for a task.
type runOnChoices struct {
	// Locked is why the caller can't change the task's runner at all ("":
	// they can), e.g. the board is read-only.
	Locked  string        `json:"locked,omitempty"`
	Runners []runOnChoice `json:"runners"`
}

// runOnUsers are the owners task t's work is for once the caller picks its
// runner, as runOn checks it: t's owners, or the caller for a task nobody
// owns yet that they may own, or for a new task (t nil).
func (sv *service) runOnUsers(t *model.Todo) []int64 {
	if t == nil {
		return []int64{sv.c.author()}
	}
	if ownerless(*t) && sv.mayOwn() {
		return []int64{sv.c.User}
	}
	return t.WorkFor()
}

// choices lists p's runners for the picker of task t (nil: a new task),
// each with why it can't be picked, the way runOn would refuse it.
func (sv *service) choices(p model.Project, t *model.Todo) runOnChoices {
	out := runOnChoices{Runners: []runOnChoice{}}
	if err := sv.writable(); err != nil {
		out.Locked = "The board is read-only, so the runner can't be changed."
	} else if t != nil && t.Status != model.StatusDraft && t.Status != model.StatusQueued && t.Status != model.StatusFailed {
		out.Locked = "The runner can only be changed while the task is a draft, queued or failed."
	}
	users := sv.runOnUsers(t)
	for _, r := range sv.s.projectRunners(p) {
		c := runOnChoice{ID: r.ID, Name: r.Name}
		if c.Why = runnerRefuses(r, users); c.Why != "" {
			c.Why += "; " + sv.whoseTask(users)
			c.Short = sv.shortRefusal(r, users)
		}
		out.Runners = append(out.Runners, c)
	}
	return out
}

// shortRefusal is why runner r doesn't take work for users, in a few words
// for the picker's list.
func (sv *service) shortRefusal(r tunnel.Runner, users []int64) string {
	if r.ClaudeOnly() {
		return "a planner's runner: it runs no tasks"
	}
	if r.Shared {
		// Take other members' tasks is on, but has no effect: say why.
		a := r.Auth()
		switch {
		case a != nil && a.Method == claudecli.AuthSubscription:
			return "shared, but signs in with " + a.Plan() + ", not an API key"
		default:
			return "shared, but " + a.NotShared()
		}
	}
	whose := "yours"
	if o := r.OwnerID(); o != sv.c.User || o == 0 {
		whose = sv.s.username(o)
		if whose == "" {
			whose = "another member"
		}
		whose += "'s"
	}
	task := "this"
	switch {
	case len(users) == 1 && users[0] == sv.c.User && users[0] > 0:
		task = "your"
	case len(users) == 1 && users[0] > 0:
		if n := sv.s.username(users[0]); n != "" {
			task = n + "'s"
		}
	case len(users) == 1 && users[0] == 0:
		task = "Dash's"
	}
	return whose + ": it doesn't take " + task + " task"
}

// runOnPicker answers GET /api/projects/{pid}/run-on[?todo=id]: the
// runners the caller may pick for the task (a new one without todo), and
// why the others can't be picked.
func (s *Server) runOnPicker(w http.ResponseWriter, r *http.Request) {
	sv, p, ok := s.project(w, r)
	if !ok {
		return
	}
	var t *model.Todo
	if id := r.URL.Query().Get("todo"); id != "" {
		td, err := sv.data.GetTodo(id)
		if err != nil {
			writeErr(w, err)
			return
		}
		if td.ProjectID != p.ID {
			writeError(w, http.StatusBadRequest, "the task is in another project")
			return
		}
		t = &td
	}
	writeJSON(w, http.StatusOK, sv.choices(p, t))
}
