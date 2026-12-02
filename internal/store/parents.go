package store

import (
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/klahr/dash/internal/model"
)

// ---- Parent tasks: groups of tasks on the Board (see model/parent.go) ----
//
// The store keeps the rules: a parent never changes status by a request
// (it never runs), a child's parent is an open parent of its project, and
// one level only. A parent closes on its own (settleParentsLocked) once
// every child is merged or deleted.

// ErrBadParent is returned for a parent that can't be: a task that isn't a
// parent, one in another project, a parent of a parent, or a change of
// status asked of a parent.
var ErrBadParent = errors.New("invalid parent")

// checkParentLocked checks t's Kind and ParentID against the stored tasks.
func (s *Store) checkParentLocked(t model.Todo) error {
	switch t.Kind {
	case "", model.KindParent:
	default:
		return fmt.Errorf("%w: unknown kind %q", ErrBadParent, t.Kind)
	}
	if t.ParentID == "" {
		return nil
	}
	if t.IsParent() {
		return fmt.Errorf("%w: a parent can't have a parent", ErrBadParent)
	}
	if t.ParentID == t.ID {
		return fmt.Errorf("%w: a task can't be its own parent", ErrBadParent)
	}
	p, ok := s.data.Todos[t.ParentID]
	if !ok {
		return fmt.Errorf("%w: no task %q", ErrBadParent, t.ParentID)
	}
	if !p.IsParent() {
		return fmt.Errorf("%w: %q isn't a parent task", ErrBadParent, p.Name(60))
	}
	if p.ProjectID != t.ProjectID {
		return fmt.Errorf("%w: the parent is in another project", ErrBadParent)
	}
	if p.Status != model.StatusDraft {
		return fmt.Errorf("%w: %q is closed", ErrBadParent, p.Name(60))
	}
	return nil
}

// childrenLocked are the tasks under parent id, oldest first.
func (s *Store) childrenLocked(id string) []*model.Todo {
	var out []*model.Todo
	for _, t := range s.data.Todos {
		if t.ParentID == id {
			out = append(out, t)
		}
	}
	slices.SortFunc(out, func(a, b *model.Todo) int {
		if c := a.CreatedAt.Compare(b.CreatedAt); c != 0 {
			return c
		}
		return strings.Compare(a.ID, b.ID)
	})
	return out
}

// Children are the tasks under parent id, oldest first.
func (s *Store) Children(id string) []model.Todo {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []model.Todo
	for _, t := range s.childrenLocked(id) {
		out = append(out, clone(*t))
	}
	return out
}

// settleParentsLocked closes the open parents ids whose children are all
// merged or deleted: one with a merged child is merged (with no changes of
// its own), one with no children left is deleted. It saves and announces
// what it changed; a failure to save is left to the next change (the
// parent stays open until then).
func (s *Store) settleParentsLocked(ids ...string) {
	for _, id := range model.UniqueIDs(ids) {
		p, ok := s.data.Todos[id]
		if id == "" || !ok || !p.IsParent() || p.Status != model.StatusDraft {
			continue
		}
		var kids []model.Todo
		for _, c := range s.childrenLocked(id) {
			kids = append(kids, *c)
		}
		if len(kids) == 0 {
			delete(s.data.Todos, id)
			if s.writeLocked(func(tx *sql.Tx) error { return deleteRow(tx, "todos", id) }) == nil {
				s.emit(model.EvTodoDeleted, p.ProjectID, id, nil)
			}
			continue
		}
		if !model.ParentRollup(kids).Done() {
			continue
		}
		cp := clone(*p)
		now := time.Now()
		cp.Status, cp.NoChanges, cp.FinishedAt, cp.UpdatedAt = model.StatusMerged, true, &now, now
		s.data.Todos[id] = &cp
		if s.writeLocked(func(tx *sql.Tx) error { return putTodo(tx, &cp) }) == nil {
			s.emit(model.EvTodoUpdated, cp.ProjectID, cp.ID, cp)
		}
	}
}

// GroupTodos puts tasks ids of project pid under one parent: parentID, an
// open parent of pid, or (parentID "") a new parent titled title (or after
// the first task, see model.ParentTitle). Only drafts can be grouped; a
// draft already under another parent moves. A parent left with one child
// dissolves (see dissolveLocked). It returns the parent.
func (s *Store) GroupTodos(pid, parentID, title string, ids []string) (model.Todo, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.data.Projects[pid]; !ok {
		return model.Todo{}, ErrNotFound
	}
	ids = model.UniqueIDs(ids)
	if len(ids) == 0 || (parentID == "" && len(ids) < 2) {
		return model.Todo{}, fmt.Errorf("%w: choose the tasks to group", ErrBadParent)
	}
	var tasks []model.Todo
	for _, id := range ids {
		t, ok := s.data.Todos[id]
		if !ok || t.ProjectID != pid {
			return model.Todo{}, fmt.Errorf("task %q: %w", id, ErrNotFound)
		}
		if t.IsParent() {
			return model.Todo{}, fmt.Errorf("%w: %q is a parent already; a parent can't be a child", ErrBadParent, t.Name(60))
		}
		if t.Status != model.StatusDraft {
			return model.Todo{}, fmt.Errorf("%w: %q is %s; only drafts can be grouped", ErrBadParent, t.Name(60), t.Status)
		}
		tasks = append(tasks, *t)
	}
	now := time.Now()
	var parent model.Todo
	if parentID != "" {
		p, ok := s.data.Todos[parentID]
		if !ok || p.ProjectID != pid {
			return model.Todo{}, fmt.Errorf("parent %q: %w", parentID, ErrNotFound)
		}
		if err := s.checkParentLocked(model.Todo{ProjectID: pid, ParentID: parentID}); err != nil {
			return model.Todo{}, err
		}
		parent = *p
	} else {
		title = strings.TrimSpace(title)
		if title == "" {
			title = model.ParentTitle(tasks...)
		}
		parent = model.Todo{ID: NewID(), ProjectID: pid, Kind: model.KindParent, Title: title, Status: model.StatusDraft,
			CreatedBy: tasks[0].CreatedBy, CreatedAt: now, UpdatedAt: now}
	}
	var changed []*model.Todo
	left := []string{}
	for _, t := range tasks {
		if t.ParentID == parent.ID {
			continue
		}
		if t.ParentID != "" {
			left = append(left, t.ParentID)
		}
		cp := clone(t)
		cp.ParentID, cp.UpdatedAt = parent.ID, now
		changed = append(changed, &cp)
	}
	if parentID == "" {
		s.data.Todos[parent.ID] = &parent
		changed = append([]*model.Todo{&parent}, changed...)
	}
	for _, c := range changed {
		s.data.Todos[c.ID] = c
	}
	if err := s.writeLocked(func(tx *sql.Tx) error {
		for _, c := range changed {
			if err := putTodo(tx, c); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		return parent, err
	}
	for _, c := range changed {
		s.emit(model.EvTodoUpdated, c.ProjectID, c.ID, *c)
	}
	s.dissolveLocked(left...)
	return clone(*s.data.Todos[parent.ID]), nil
}

// SetParent puts task id under parent parentID ("": takes it out of its
// parent). Only a draft moves between parents; any task can be taken out.
// A parent left with one child dissolves.
func (s *Store) SetParent(id, parentID string) (model.Todo, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	t, ok := s.data.Todos[id]
	if !ok {
		return model.Todo{}, ErrNotFound
	}
	if t.ParentID == parentID {
		return *t, nil
	}
	if parentID != "" && t.Status != model.StatusDraft {
		return *t, fmt.Errorf("%w: only drafts can be grouped", ErrBadParent)
	}
	cp := clone(*t)
	old := cp.ParentID
	cp.ParentID, cp.UpdatedAt = parentID, time.Now()
	if err := s.checkParentLocked(cp); err != nil {
		return *t, err
	}
	s.data.Todos[id] = &cp
	if err := s.writeLocked(func(tx *sql.Tx) error { return putTodo(tx, &cp) }); err != nil {
		return cp, err
	}
	s.emit(model.EvTodoUpdated, cp.ProjectID, cp.ID, cp)
	s.dissolveLocked(old)
	return clone(*s.data.Todos[id]), nil
}

// dissolveLocked ungroups the open parents ids left with one child (and
// deletes those left with none): the child stands alone again. Others
// are settled (settleParentsLocked).
func (s *Store) dissolveLocked(ids ...string) {
	for _, id := range model.UniqueIDs(ids) {
		p, ok := s.data.Todos[id]
		if id == "" || !ok || !p.IsParent() || p.Status != model.StatusDraft {
			continue
		}
		if kids := s.childrenLocked(id); len(kids) == 1 {
			s.ungroupLocked(id)
			continue
		}
		s.settleParentsLocked(id)
	}
}

// Ungroup takes every child out of parent id and deletes it.
func (s *Store) Ungroup(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, ok := s.data.Todos[id]
	if !ok {
		return ErrNotFound
	}
	if !p.IsParent() {
		return fmt.Errorf("%w: %q isn't a parent task", ErrBadParent, p.Name(60))
	}
	return s.ungroupLocked(id)
}

// ungroupLocked is Ungroup, checked.
func (s *Store) ungroupLocked(id string) error {
	p := s.data.Todos[id]
	now := time.Now()
	var changed []*model.Todo
	for _, c := range s.childrenLocked(id) {
		cp := clone(*c)
		cp.ParentID, cp.UpdatedAt = "", now
		changed = append(changed, &cp)
	}
	for _, c := range changed {
		s.data.Todos[c.ID] = c
	}
	delete(s.data.Todos, id)
	if err := s.writeLocked(func(tx *sql.Tx) error {
		for _, c := range changed {
			if err := putTodo(tx, c); err != nil {
				return err
			}
		}
		return deleteRow(tx, "todos", id)
	}); err != nil {
		return err
	}
	for _, c := range changed {
		s.emit(model.EvTodoUpdated, c.ProjectID, c.ID, *c)
	}
	s.emit(model.EvTodoDeleted, p.ProjectID, id, nil)
	return nil
}
