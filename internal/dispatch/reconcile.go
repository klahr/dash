package dispatch

import (
	"time"

	"github.com/klahr/dash/internal/model"
	"github.com/klahr/dash/internal/tunnel"
)

// MissingFor is how long a task the hub has running or merging on a runner
// may be left out of that runner's complete reports (Report.Complete)
// before the hub fails it as gone from the runner. It is longer than a
// couple of the runner's heartbeats, so a report built before the runner
// took a task just sent (or approved) doesn't fail it.
const MissingFor = 2 * time.Minute

func (d *Dispatcher) clock() time.Time {
	if d.now != nil {
		return d.now()
	}
	return time.Now()
}

// reconcile fails the tasks the hub has running or merging on runner r that
// r's complete report rep doesn't list: r no longer has them (it restarted
// without them, or they were deleted or forgotten there), so they would
// hold r's places and its update forever. A task is failed only once it has
// been missing from r's reports for MissingFor and its record hasn't
// changed for as long (sent or approved just now: the report may predate
// it). An older runner's report, which may leave tasks out, changes nothing.
func (d *Dispatcher) reconcile(r tunnel.Runner, rep Report) {
	if !rep.Complete {
		return
	}
	listed := make(map[string]bool, len(rep.Tasks))
	for _, ts := range rep.Tasks {
		listed[ts.HubTodoID] = true
	}
	now := d.clock()
	var mine []model.Todo
	for _, t := range d.Store.ListTodos("", model.StatusInProgress, model.StatusMerging) {
		if t.Runner == r.ID && !listed[t.ID] {
			mine = append(mine, t)
		}
	}
	var gone []model.Todo
	d.mu.Lock()
	seen := d.missing[r.ID]
	next := map[string]time.Time{}
	for _, t := range mine {
		since, ok := seen[t.ID]
		if !ok {
			since = now
		}
		next[t.ID] = since
		if now.Sub(since) >= MissingFor && now.Sub(t.UpdatedAt) >= MissingFor {
			gone = append(gone, t)
		}
	}
	if len(next) == 0 {
		delete(d.missing, r.ID)
	} else {
		if d.missing == nil {
			d.missing = map[string]map[string]time.Time{}
		}
		d.missing[r.ID] = next
	}
	d.mu.Unlock()
	msg := InterruptedPrefix + r.Name + " no longer has this task (it restarted without it, or the task was deleted there)"
	for _, t := range gone {
		d.interruptTask(t, r.ID, msg, " while merging; approve it again", true)
	}
}

// forgetMissing drops what reconcile noted of runner id's reports: once it
// connects again (or is gone), its next reports start the count over.
func (d *Dispatcher) forgetMissing(id string) {
	d.mu.Lock()
	delete(d.missing, id)
	d.mu.Unlock()
}
