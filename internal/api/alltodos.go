package api

import (
	"net/http"
	"slices"
	"time"

	"github.com/klahr/dash/internal/auth"
	"github.com/klahr/dash/internal/model"
	"github.com/klahr/dash/internal/perm"
)

// The all-projects board (web/static/app/allboard.js): the tasks of every
// project the caller can see, in one request, so the board can show them
// side by side instead of one project at a time. Like Needs you it reads
// the caller's org through their OrgStore, so another org's projects and
// tasks don't exist here. Live updates come over the event stream, as for
// a project's board.

// Merged tasks are the bulk of a board's history: the all-projects board
// gets the newest of them only. A project's own board has the rest.
const (
	allMergedAge = 7 * 24 * time.Hour // merged longer ago than this is left out
	allMergedMax = 100                // and of those that are left, the newest this many
)

// allTodos is GET /api/todos's answer.
type allTodos struct {
	// Projects are the ids of the projects it covers: every project the
	// caller can see.
	Projects []string `json:"projects"`
	// Todos are their tasks, in queue order, but for the older merged ones.
	Todos []model.Todo `json:"todos"`
	// Perms are the questions and permission requests waiting in them.
	Perms []perm.Request `json:"perms"`
	// OlderMerged counts the merged tasks left out (allMergedAge, allMergedMax).
	OlderMerged int `json:"older_merged"`
}

// listAllTodos is GET /api/todos.
func (s *Server) listAllTodos(w http.ResponseWriter, r *http.Request) {
	sv, ok := s.service(w, r)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, s.allTodos(sv, auth.FromHub(r.Context()), time.Now()))
}

// allTodos is the all-projects board of sv's caller as of now. fromHub: the
// hub asks (it has its own copy of the projects it linked to this runner,
// as GET /api/projects leaves out).
func (s *Server) allTodos(sv *service, fromHub bool, now time.Time) allTodos {
	out := allTodos{Projects: []string{}, Todos: []model.Todo{}, Perms: []perm.Request{}}
	shown := map[string]bool{}
	for _, p := range sv.data.ListProjects() {
		if fromHub && p.LinkedFromHub() {
			continue
		}
		shown[p.ID] = true
		out.Projects = append(out.Projects, p.ID)
	}
	// One pass over the store for every project, not one per project.
	var merged []model.Todo
	for _, t := range sv.data.ListTodos("") {
		switch {
		case !shown[t.ProjectID]:
		case t.Status != model.StatusMerged:
			out.Todos = append(out.Todos, t)
		case now.Sub(mergedAt(t)) <= allMergedAge:
			merged = append(merged, t)
		default:
			out.OlderMerged++
		}
	}
	slices.SortStableFunc(merged, func(a, b model.Todo) int { return mergedAt(b).Compare(mergedAt(a)) })
	if len(merged) > allMergedMax {
		out.OlderMerged += len(merged) - allMergedMax
		merged = merged[:allMergedMax]
	}
	out.Todos = append(out.Todos, merged...)
	for _, req := range s.pendingPerms(sv, "") {
		if shown[req.ProjectID] {
			out.Perms = append(out.Perms, req)
		}
	}
	return out
}

// mergedAt is when merged task t was merged (closed): its FinishedAt, else
// when it last changed.
func mergedAt(t model.Todo) time.Time {
	if t.FinishedAt != nil {
		return *t.FinishedAt
	}
	return t.UpdatedAt
}
