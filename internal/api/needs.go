package api

import (
	"net/http"
	"slices"
	"time"

	"github.com/klahr/dash/internal/model"
	"github.com/klahr/dash/internal/perm"
)

// Needs you: one list of what waits on the user across every project they
// can see, so they can work through it in one pass instead of checking each
// project's board. The web client keeps it current from the event stream
// (todo.updated, todo.deleted, permission.updated, deploy.updated) once it
// has loaded it.

// need is one item that waits on a person.
type need struct {
	// Kind: review (a task in Review), failed (a failed task), question
	// (Claude asks the user something), permission (Claude asks to use a
	// tool) or deploy (a deploy awaiting the user's approval).
	Kind      string    `json:"kind"`
	ProjectID string    `json:"project_id"`
	Since     time.Time `json:"since"` // when it started waiting
	// Todo is the task, for every kind but a request outside a task (a
	// project chat's).
	Todo *model.Todo `json:"todo,omitempty"`
	// Perm is the request of a question or permission.
	Perm *perm.Request `json:"perm,omitempty"`
	// Deploy is the deploy of a deploy need (without its log).
	Deploy *model.Deploy `json:"deploy,omitempty"`
	// Blocked says why approving it would be refused now (a freeze, a
	// requirement not met yet); it may still be rejected.
	Blocked []string `json:"blocked,omitempty"`
}

// listNeeds is GET /api/needs: the caller's needs, oldest first. With
// ?deploy=id, only that deploy's need, if it is one (the web client asks
// when a deploy.updated says a deploy started waiting for an approval: the
// event doesn't say who may give it).
func (s *Server) listNeeds(w http.ResponseWriter, r *http.Request) {
	sv, ok := s.service(w, r)
	if !ok {
		return
	}
	if id := r.URL.Query().Get("deploy"); id != "" {
		out := []need{}
		if d, err := sv.data.GetDeploy(id); err == nil {
			d.Log = ""
			if p, err := sv.data.GetProject(d.ProjectID); err == nil {
				if n, ok := s.deployNeed(sv, p, d, time.Now()); ok {
					out = append(out, n)
				}
			}
		}
		writeJSON(w, http.StatusOK, out)
		return
	}
	writeJSON(w, http.StatusOK, s.needs(sv))
}

// needs gathers what waits on sv's caller: tasks in Review as the Wall's
// Needs a human lists them (reviewWait: not a pull request that waits on
// GitHub, Claude or its checks), failed tasks, pending questions and
// permission requests, and deploys the caller may approve. Oldest first.
func (s *Server) needs(sv *service) []need {
	out := []need{}
	todos := sv.data.ListTodos("", model.StatusReview, model.StatusFailed)
	byID := make(map[string]model.Todo, len(todos))
	for _, t := range todos {
		byID[t.ID] = t
		n := need{ProjectID: t.ProjectID, Todo: &t}
		switch t.Status {
		case model.StatusReview:
			since, waits := reviewWait(t)
			if !waits {
				continue
			}
			n.Kind, n.Since = "review", since
		case model.StatusFailed:
			n.Kind, n.Since = "failed", failedSince(t)
		}
		out = append(out, n)
	}
	for _, req := range s.pendingPerms(sv, "") {
		n := need{Kind: "permission", ProjectID: req.ProjectID, Since: req.Created, Perm: &req}
		if req.Tool == perm.AskTool {
			n.Kind = "question"
		}
		if t, ok := byID[req.TodoID]; ok {
			n.Todo = &t
		} else if t, err := sv.data.GetTodo(req.TodoID); req.TodoID != "" && err == nil {
			n.Todo = &t
		}
		out = append(out, n)
	}
	now := time.Now()
	projects := map[string]model.Project{}
	ids := map[string]bool{}
	for _, p := range sv.data.ListProjects() {
		if len(p.Environments) > 0 {
			projects[p.ID], ids[p.ID] = p, true
		}
	}
	// One walk of the store for the deploys awaiting approval; a project's
	// other deploys load only if a requirement needs them, once.
	all := map[string]func() []model.Deploy{}
	for _, d := range sv.data.DeploysWithStatus(ids, model.DeployAwaiting) {
		p := projects[d.ProjectID]
		if all[p.ID] == nil {
			all[p.ID] = s.projectDeploys(p)
		}
		if n, ok := s.deployNeedIn(sv, p, d, now, all[p.ID]); ok {
			out = append(out, n)
		}
	}
	slices.SortStableFunc(out, func(a, b need) int { return a.Since.Compare(b.Since) })
	return out
}

// deployNeed is deploy d of p as a need of sv's caller, if it is one: it
// awaits an approval the caller may give, by the rules approve itself
// checks (mayDecide: the environment's approve role, and not their own
// deploy unless the org has a single admin). One a freeze or a requirement
// blocks for now is listed with why: it waits on them all the same, and
// may be rejected.
func (s *Server) deployNeed(sv *service, p model.Project, d model.Deploy, now time.Time) (need, bool) {
	return s.deployNeedIn(sv, p, d, now, s.projectDeploys(p))
}

// deployNeedIn is deployNeed with p's deploys from all (projectDeploys).
func (s *Server) deployNeedIn(sv *service, p model.Project, d model.Deploy, now time.Time, all func() []model.Deploy) (need, bool) {
	if d.Status != model.DeployAwaiting {
		return need{}, false
	}
	e, err := s.mayDecide(sv.c, p, d, true)
	if err != nil {
		return need{}, false
	}
	return need{Kind: "deploy", ProjectID: p.ID, Since: awaitingSince(d), Deploy: &d, Blocked: s.deployBlocksIn(p, e, d.Ref, now, all)}, true
}

// awaitingSince is since when deploy d has waited for an approval: when it
// last entered that status, else when it was created.
func awaitingSince(d model.Deploy) time.Time {
	for i := len(d.Phases) - 1; i >= 0; i-- {
		if d.Phases[i].Status == model.DeployAwaiting {
			return d.Phases[i].At
		}
	}
	return d.CreatedAt
}
