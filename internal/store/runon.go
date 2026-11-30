package store

import (
	"slices"
	"strings"
	"time"

	"github.com/klahr/dash/internal/model"
)

// RunOnCheck says why the runner task t is set to run on (t.RunOn) doesn't
// do the work of t's owners (model.Todo.WorkFor), for a note on the task:
// "laptop is bob's runner and only takes bob's tasks; this task is now
// alice's". It returns "" when the runner takes it, or Dash can't tell (no
// such runner, or this Dash has no runners).
type RunOnCheck func(t model.Todo) string

// SetRunOnCheck sets the check of a task's runner against its owners: the
// one the runner picker uses (the api package sets it on a hub). Whenever a
// task's owners change (UpdateTodo), and when a task is made with a runner
// already set (a duplicate, a goal's task), the store runs it in the same
// change: a runner that no longer takes the task goes back to Any, with a
// note on the task (RunOnNote). The change itself (a queue, a retry) is
// never refused: whoever makes it may not know about the runner.
//
// The check runs under the store's lock, so it must not call back into
// the store's records (accounts and runners are fine).
func (s *Store) SetRunOnCheck(fn RunOnCheck) {
	s.mu.Lock()
	s.runOnCheck = fn
	s.mu.Unlock()
}

// recheckRunOnLocked applies the rules above to t, the task changed from
// before (nil: being made). The caller holds the lock.
func (s *Store) recheckRunOnLocked(before *model.Todo, t *model.Todo) {
	if before != nil {
		if t.RunOn != before.RunOn {
			t.RunOnNote = "" // its runner was picked again
		}
		if before.RunByPicked && (t.RunBy != before.RunBy || t.CreatedBy != before.CreatedBy || t.Status != model.StatusDraft) {
			t.RunByPicked = false // it is theirs for more than the pick now
		}
	}
	if t.RunOn == "" || s.runOnCheck == nil {
		return
	}
	if before != nil && slices.Equal(before.WorkFor(), t.WorkFor()) {
		return
	}
	if why := s.runOnCheck(*t); why != "" {
		t.RunOn, t.RunOnNote = "", runOnNote(why)
	}
}

// runOnNote is the note on a task whose runner went back to Any, for why.
func runOnNote(why string) string { return "Runner set back to Any: " + why + "." }

// runnersOf lists the runners uid registered in orgID: id → name (as it
// was registered).
func (a *Accounts) runnersOf(uid, orgID int64) (map[string]string, error) {
	return queryMap(a.db, func(sc scanner) (id, name string, err error) {
		err = sc.Scan(&id, &name)
		return id, strings.TrimPrefix(name, "Runner "), err
	}, "SELECT runner_id, name FROM tokens WHERE kind = 'runner' AND user_id = ? AND org_id = ? AND runner_id != ''", uid, orgID)
}

// freeRunOnLocked sets the tasks of orgID's projects that are set to run on
// one of runners (id → name) back to Any, with a note saying why, adding them (changed
// but not stored) to changed, which may already hold some of them. The
// caller holds the lock.
func (s *Store) freeRunOnLocked(orgID int64, runners map[string]string, why func(runner string) string, changed []*model.Todo) []*model.Todo {
	now := time.Now()
	for _, t := range s.data.Todos {
		name, ok := runners[t.RunOn]
		if t.RunOn == "" || !ok || s.projectOrgLocked(t.ProjectID) != orgID {
			continue
		}
		i := slices.IndexFunc(changed, func(c *model.Todo) bool { return c.ID == t.ID })
		if i < 0 {
			cp := clone(*t)
			cp.UpdatedAt = now
			changed = append(changed, &cp)
			i = len(changed) - 1
		}
		c := changed[i]
		if name == "" {
			name = c.RunOn
		}
		c.RunOnNote, c.RunOn = runOnNote(why(name)), ""
	}
	return changed
}
