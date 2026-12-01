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
	// Drafts (scans and report_issue can file thousands) and failed tasks
	// pile up too: of each project, the board gets the newest this many of
	// each. Its own board has the rest.
	allLaneMax = 50
)

// allTodos is GET /api/todos's answer.
type allTodos struct {
	// Projects are the ids of the projects it covers: every project the
	// caller can see.
	Projects []string `json:"projects"`
	// Todos are their tasks, in queue order, but for the older merged ones
	// and those past allLaneMax.
	Todos []model.Todo `json:"todos"`
	// Perms are the questions and permission requests waiting in them.
	Perms []perm.Request `json:"perms"`
	// OlderMerged counts the merged tasks left out (allMergedAge, allMergedMax).
	OlderMerged int `json:"older_merged"`
	// MoreDrafts and MoreFailed count the drafts and failed tasks left out
	// (allLaneMax).
	MoreDrafts int `json:"more_drafts"`
	MoreFailed int `json:"more_failed"`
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
	var open, merged []model.Todo
	piles := map[[2]string][]model.Todo{} // a project's drafts, or its failed tasks
	for _, t := range sv.data.ListTodos("") {
		switch {
		case !shown[t.ProjectID]:
		case t.Status != model.StatusMerged:
			open = append(open, t)
			if t.Status == model.StatusDraft || t.Status == model.StatusFailed {
				k := [2]string{t.ProjectID, string(t.Status)}
				piles[k] = append(piles[k], t)
			}
		case now.Sub(mergedAt(t)) <= allMergedAge:
			merged = append(merged, t)
		default:
			out.OlderMerged++
		}
	}
	// Of a pile past allLaneMax, the newest are kept; the rest are counted.
	drop := map[string]bool{}
	for _, pile := range piles {
		if len(pile) <= allLaneMax {
			continue
		}
		slices.SortStableFunc(pile, func(a, b model.Todo) int { return pileAt(b).Compare(pileAt(a)) })
		for _, t := range pile[allLaneMax:] {
			drop[t.ID] = true
			if t.Status == model.StatusDraft {
				out.MoreDrafts++
			} else {
				out.MoreFailed++
			}
		}
	}
	for _, t := range open { // in queue order still
		if !drop[t.ID] {
			out.Todos = append(out.Todos, t)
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

// pileAt is how new draft or failed task t is, for allLaneMax: when a
// failed one failed, when a draft last changed.
func pileAt(t model.Todo) time.Time {
	if t.Status == model.StatusFailed {
		return mergedAt(t)
	}
	return t.UpdatedAt
}

// mergedAt is when merged (or failed) task t was closed: its FinishedAt,
// else when it last changed.
func mergedAt(t model.Todo) time.Time {
	if t.FinishedAt != nil {
		return *t.FinishedAt
	}
	return t.UpdatedAt
}
