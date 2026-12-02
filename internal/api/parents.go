package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/klahr/dash/internal/model"
	"github.com/klahr/dash/internal/store"
)

// Parent tasks group tasks on the Board (model/parent.go). A parent never
// runs; the actions here act on its children.

// createParentReq is POST /api/projects/{pid}/parents's body.
type createParentReq struct {
	Title  string   `json:"title"`
	Prompt string   `json:"prompt"` // its description
	IDs    []string `json:"ids"`    // drafts to put under it at once
}

// createParent handles POST /api/projects/{pid}/parents: a new parent,
// with drafts ids under it when given.
func (s *Server) createParent(w http.ResponseWriter, r *http.Request) {
	sv, ok := s.service(w, r)
	if !ok {
		return
	}
	var req createParentReq
	if err := decode(r, &req); err != nil {
		writeErr(w, err)
		return
	}
	p, err := sv.createParent(r.PathValue("pid"), req.Title, req.Prompt, req.IDs)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, p)
}

// createParent adds a parent titled title to project pid, with drafts ids
// under it.
func (sv *service) createParent(pid, title, prompt string, ids []string) (model.Todo, error) {
	title = strings.TrimSpace(title)
	if title == "" {
		return model.Todo{}, fmt.Errorf("%w: a parent needs a title", errBadRequest)
	}
	if len(ids) > 0 {
		p, err := sv.data.GroupTodos(pid, "", title, ids)
		if err != nil || strings.TrimSpace(prompt) == "" {
			return p, err
		}
		return sv.data.UpdateTodo(p.ID, func(t *model.Todo) error { t.Prompt = prompt; return nil })
	}
	return sv.addTodo(model.Todo{ProjectID: pid, Kind: model.KindParent, Title: title, Prompt: prompt}, false)
}

// groupIntoReq is POST /api/projects/{pid}/todos/group-into's body.
type groupIntoReq struct {
	IDs      []string `json:"ids"`
	ParentID string   `json:"parent_id"` // an open parent; empty: a new one
	Title    string   `json:"title"`     // the new parent's; empty: after the first task
}

// groupInto handles POST /api/projects/{pid}/todos/group-into: drafts ids
// go under parent_id, or under a new parent (dragging a draft onto
// another groups them). It answers the parent.
func (s *Server) groupInto(w http.ResponseWriter, r *http.Request) {
	sv, ok := s.service(w, r)
	if !ok {
		return
	}
	var req groupIntoReq
	if err := decode(r, &req); err != nil {
		writeErr(w, err)
		return
	}
	p, err := sv.data.GroupTodos(r.PathValue("pid"), strings.TrimSpace(req.ParentID), req.Title, req.IDs)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, p)
}

// setParent handles PUT /api/todos/{tid}/parent {"parent_id": "…"}: the
// task goes under that parent, or ("") out of its own. A parent left with
// one child dissolves.
func (s *Server) setParent(w http.ResponseWriter, r *http.Request) {
	sv, ok := s.service(w, r)
	if !ok {
		return
	}
	var req struct {
		ParentID string `json:"parent_id"`
	}
	if err := decode(r, &req); err != nil {
		writeErr(w, err)
		return
	}
	t, err := sv.data.SetParent(r.PathValue("tid"), strings.TrimSpace(req.ParentID))
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, t)
}

// ParentView is a parent with its children and the status they give it.
type ParentView struct {
	Parent   model.Todo         `json:"parent"`
	Status   model.ParentStatus `json:"status"`
	Children []model.Todo       `json:"children"`
}

// parentOf is the parent view of task id, which must be a parent.
func (sv *service) parentOf(id string) (ParentView, error) {
	p, err := sv.data.GetTodo(id)
	if err != nil {
		return ParentView{}, err
	}
	if !p.IsParent() {
		return ParentView{}, fmt.Errorf("%w: %q isn't a parent task", store.ErrBadParent, p.Name(60))
	}
	kids, err := sv.data.Children(id)
	if err != nil {
		return ParentView{}, err
	}
	return ParentView{Parent: p, Status: model.ParentRollup(kids), Children: nonNil(kids)}, nil
}

// listChildren handles GET /api/todos/{tid}/children: the parent, its
// children and their rollup (ParentView).
func (s *Server) listChildren(w http.ResponseWriter, r *http.Request) {
	sv, ok := s.service(w, r)
	if !ok {
		return
	}
	v, err := sv.parentOf(r.PathValue("tid"))
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, v)
}

// QueuedAll is what Queue all did: the children it queued, and why the
// others it tried couldn't be.
type QueuedAll struct {
	Queued []model.Todo `json:"queued"`
	Errors []string     `json:"errors,omitempty"`
}

// queueAll handles POST /api/todos/{tid}/queue-all: every draft under the
// parent is queued.
func (s *Server) queueAll(w http.ResponseWriter, r *http.Request) {
	sv, ok := s.service(w, r)
	if !ok {
		return
	}
	out, err := sv.queueAll(r.PathValue("tid"))
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// queueAll queues parent id's drafts. The parent is held from then on
// (model.Todo.Held): its tasks stay together on its card.
func (sv *service) queueAll(id string) (QueuedAll, error) {
	v, err := sv.parentOf(id)
	if err != nil {
		return QueuedAll{}, err
	}
	if !v.Parent.Held && v.Parent.Status == model.StatusDraft {
		if _, err := sv.data.UpdateTodo(id, func(t *model.Todo) error { t.Held = true; return nil }); err != nil {
			return QueuedAll{}, err
		}
	}
	out := QueuedAll{Queued: []model.Todo{}}
	for _, c := range v.Children {
		if c.Status != model.StatusDraft {
			continue
		}
		t, err := sv.enqueue(c.ID)
		if err != nil {
			out.Errors = append(out.Errors, fmt.Sprintf("%s: %v", c.Name(60), err))
			continue
		}
		out.Queued = append(out.Queued, t)
	}
	return out, nil
}

// ungroupParent handles POST /api/todos/{tid}/ungroup: the parent's
// children stand alone, and it is deleted.
func (s *Server) ungroupParent(w http.ResponseWriter, r *http.Request) {
	sv, ok := s.service(w, r)
	if !ok {
		return
	}
	if err := sv.data.Ungroup(r.PathValue("tid")); err != nil {
		writeErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// removeParent deletes parent id. With children it deletes its children
// first (all that aren't merged: those stay, on their own); it refuses
// when one of them can't be deleted now (running, merging or being
// reviewed), before deleting any. Without, its children stand alone.
func (sv *service) removeParent(ctx context.Context, id string, children bool) error {
	v, err := sv.parentOf(id)
	if err != nil {
		return err
	}
	if !children {
		return sv.data.Ungroup(id)
	}
	var doomed []model.Todo
	for _, c := range v.Children {
		if c.Status == model.StatusMerged {
			continue
		}
		switch {
		case c.Status == model.StatusInProgress, c.Status == model.StatusMerging:
			return fmt.Errorf("%w: %q is %s; stop it first, or ungroup instead", errBadRequest, c.Name(60), c.Status)
		case c.Reviewing:
			return fmt.Errorf("%q: %w", c.Name(60), store.ErrReviewing)
		}
		doomed = append(doomed, c)
	}
	for _, c := range doomed {
		if err := sv.removeTodo(ctx, c.ID); err != nil {
			return fmt.Errorf("%s: %w", c.Name(60), err)
		}
	}
	// The last child gone, it may have closed or gone already.
	if err := sv.data.Ungroup(id); err != nil && !errors.Is(err, store.ErrNotFound) && !errors.Is(err, store.ErrBadParent) {
		return err
	}
	return nil
}
