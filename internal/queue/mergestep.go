package queue

import (
	"errors"
	"reflect"

	"github.com/klahr/dash/internal/model"
)

// Where each merging todo is in its project's merge queue
// (model.Todo.MergeStep), for its card: a task waiting its turn shows its
// place in line and the task ahead of it, and the one being merged shows
// the step it is at. The steps go out with the todo's own todo.updated
// events, to its own org; the shared merge.queue event names no task.
//
// Each lane keeps its merge jobs' todos in queue order (lane.line): a job
// joins at the end when queued, is marked running once its worker takes it
// (alone or in a batch), and leaves when it is done. Each change numbers
// the todos still waiting again.

// errStepSkip leaves a todo's step as it is (it isn't merging any more).
var errStepSkip = errors.New("not merging")

// lineJob is one merge job's todo in a lane's line.
type lineJob struct {
	id      string
	running bool
}

// lined reports whether job takes a place in its lane's line: a merge, not
// a revert or other work.
func lined(job model.MergeJob) bool { return job.TodoID != "" && !job.Revert }

// enter adds job at the end of l's line.
func (m *MergeQueue) enter(l *lane, job model.MergeJob) {
	if !lined(job) {
		return
	}
	l.lineMu.Lock()
	l.line = append(l.line, lineJob{id: job.TodoID})
	l.lineMu.Unlock()
}

// leave takes job out of l's line (its first place there).
func (m *MergeQueue) leave(l *lane, job model.MergeJob) {
	if !lined(job) {
		return
	}
	l.lineMu.Lock()
	for i, x := range l.line {
		if x.id == job.TodoID {
			l.line = append(l.line[:i:i], l.line[i+1:]...)
			break
		}
	}
	l.lineMu.Unlock()
}

// begin marks jobs taken by l's worker, moving them to the front of the line
// in their order (a batch takes jobs from further back), sets their step to
// step, and numbers the others again.
func (m *MergeQueue) begin(l *lane, step model.MergeStep, jobs ...model.MergeJob) {
	l.lineMu.Lock()
	var front, rest []lineJob
	taken := map[string]bool{}
	for _, j := range jobs {
		if lined(j) {
			taken[j.TodoID] = true
		}
	}
	for _, x := range l.line {
		if taken[x.id] && !x.running {
			x.running = true
			delete(taken, x.id)
			front = append(front, x)
		} else if x.running {
			front = append(front, x)
		} else {
			rest = append(rest, x)
		}
	}
	l.line = append(front, rest...)
	l.lineMu.Unlock()
	for _, j := range jobs {
		if lined(j) {
			m.setStep(j.TodoID, step)
		}
	}
	m.renumber(l)
}

// renumber sets the step of every todo waiting in l's line: its place, and
// the todo right before it. Todos no longer merging (cancelled while
// queued) are passed over.
func (m *MergeQueue) renumber(l *lane) {
	l.numberMu.Lock() // one at a time, so an older numbering never lands last
	defer l.numberMu.Unlock()
	l.lineMu.Lock()
	line := append([]lineJob(nil), l.line...)
	l.lineMu.Unlock()
	seen := map[string]bool{}
	var ahead *model.TaskRef
	pos := 0
	for _, x := range line {
		if seen[x.id] {
			continue
		}
		seen[x.id] = true
		t, err := m.Store.GetTodo(x.id)
		if err != nil || t.Status != model.StatusMerging {
			continue
		}
		pos++
		if !x.running {
			m.setStep(x.id, model.MergeStep{Step: model.MergeStepWaiting, Position: pos, Ahead: ahead})
		}
		ahead = &model.TaskRef{ID: t.ID, HubID: t.HubTodoID, Name: taskName(t)}
	}
}

// setStep records todo id's step in the merge queue, if it is still merging
// and the step changed.
func (m *MergeQueue) setStep(id string, step model.MergeStep) {
	if t, err := m.Store.GetTodo(id); err != nil || t.Status != model.StatusMerging ||
		(t.MergeStep != nil && reflect.DeepEqual(*t.MergeStep, step)) {
		return
	}
	_, _ = m.Store.UpdateTodo(id, func(x *model.Todo) error {
		if x.Status != model.StatusMerging {
			return errStepSkip
		}
		s := step
		x.MergeStep = &s
		return nil
	})
}

// step is setStep for a step without a place or a batch.
func (m *MergeQueue) step(id, step string) { m.setStep(id, model.MergeStep{Step: step}) }

// settle sets the step of todo id, whose merge job just left its lane, to
// what it waits for now when it is still merging: its pull request,
// uncommitted changes in the project's folder, or a machine that can run
// its tests again. A todo queued again
// meanwhile keeps its place.
func (m *MergeQueue) settle(l *lane, id string) {
	l.lineMu.Lock()
	for _, x := range l.line {
		if x.id == id {
			l.lineMu.Unlock()
			return
		}
	}
	l.lineMu.Unlock()
	t, err := m.Store.GetTodo(id)
	if err != nil || t.Status != model.StatusMerging {
		return
	}
	switch {
	case t.WaitsOnGitHub():
		m.step(id, model.MergeStepPR)
	case t.MergeStep != nil && (t.MergeStep.Step == model.MergeStepDirty || t.MergeStep.Step == model.MergeStepRetry):
	default:
		_, _ = m.Store.UpdateTodo(id, func(x *model.Todo) error {
			if x.MergeStep == nil {
				return errStepSkip
			}
			x.MergeStep = nil
			return nil
		})
	}
}
