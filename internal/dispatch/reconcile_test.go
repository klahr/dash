package dispatch

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/klahr/dash/internal/model"
)

// completeReport sends runner's report listing every hub task it has.
func completeReport(t *testing.T, d *Dispatcher, runner string, tasks ...TaskState) {
	t.Helper()
	b, _ := json.Marshal(Report{Tasks: tasks, Complete: true})
	if err := d.Report(runner, b); err != nil {
		t.Fatal(err)
	}
}

// A task the hub has running on a runner that the runner's complete reports
// leave out for MissingFor (it restarted without it, or it was deleted
// there) fails as interrupted, resumable, which frees the runner's place and
// lets its update start. A task sent just before a report, which the next
// report lists, is left alone, and so is everything an older runner's report
// (not complete) leaves out.
func TestReconcileFailsTasksTheRunnerNoLongerHas(t *testing.T) {
	t.Parallel()

	fx := newFixture(t)
	fx.fleet.set(runnerOf("laptop", fx.orgA, true))
	p := fx.project(t, fx.orgA, "laptop")
	running := func(remote string) model.Todo {
		return fx.todo(t, p, func(x *model.Todo) { x.Status, x.Runner, x.RemoteID = model.StatusInProgress, "laptop", remote })
	}
	stale := running("r1")    // gone from the runner
	sent := running("r2")     // sent, but the first report was built before the runner took it
	ahead := time.Duration(0) // how far the hub's clock is ahead
	fx.d.now = func() time.Time { return time.Now().Add(ahead) }

	// An older runner's report says nothing of what it doesn't list.
	ahead = time.Hour
	report(t, fx.d, "laptop")
	report(t, fx.d, "laptop")
	if got := fx.get(t, stale.ID); got.Status != model.StatusInProgress {
		t.Fatalf("an older runner's report failed a task: %s %q", got.Status, got.Error)
	}
	ahead = 0

	completeReport(t, fx.d, "laptop")
	if got := fx.get(t, stale.ID); got.Status != model.StatusInProgress {
		t.Fatalf("failed at the first report that missed it: %s %q", got.Status, got.Error)
	}
	if n := fx.d.Working("laptop"); n != 2 {
		t.Fatalf("Working %d, want 2", n)
	}

	ahead = MissingFor
	later := running("r3") // sent just now: the report may have been built before
	completeReport(t, fx.d, "laptop", TaskState{HubTodoID: sent.ID, ID: "r2", Status: model.StatusInProgress})
	got := fx.get(t, stale.ID)
	if got.Status != model.StatusFailed || !strings.HasPrefix(got.Error, InterruptedPrefix+"laptop") ||
		!strings.Contains(got.Error, "no longer has") || !got.Resumable || got.Runner != "laptop" {
		t.Fatalf("the task the runner no longer has: %s %q resumable=%v runner=%q", got.Status, got.Error, got.Resumable, got.Runner)
	}
	for _, td := range []model.Todo{sent, later} {
		if got := fx.get(t, td.ID); got.Status != model.StatusInProgress || got.Error != "" {
			t.Errorf("task %s, sent just before the report, was changed: %s %q", td.RemoteID, got.Status, got.Error)
		}
	}
	if n := fx.d.Busy("laptop"); n != 2 {
		t.Errorf("laptop's load %d, want 2 (the stale task's place is free)", n)
	}

	// The task sent just now stays until it has been missing for MissingFor
	// too; the one listed stays.
	ahead = MissingFor * 3 / 2
	completeReport(t, fx.d, "laptop", TaskState{HubTodoID: sent.ID, ID: "r2", Status: model.StatusInProgress})
	if got := fx.get(t, later.ID); got.Status != model.StatusInProgress {
		t.Fatalf("failed after missing for less than MissingFor: %s %q", got.Status, got.Error)
	}
	ahead = 2 * MissingFor
	completeReport(t, fx.d, "laptop", TaskState{HubTodoID: sent.ID, ID: "r2", Status: model.StatusInProgress})
	if got := fx.get(t, later.ID); got.Status != model.StatusFailed {
		t.Fatalf("still %s after missing for MissingFor", got.Status)
	}
	if got := fx.get(t, sent.ID); got.Status != model.StatusInProgress {
		t.Errorf("the task the runner lists: %s %q", got.Status, got.Error)
	}
}

// reconcile looks at a runner's tasks at most once per reconcileEvery: the
// runner's reports between (nudged by live output) change nothing, and the
// next one after does. Other runners' tasks are left alone.
func TestReconcileLooksAtMostOncePerInterval(t *testing.T) {
	t.Parallel()

	fx := newFixture(t)
	fx.fleet.set(runnerOf("laptop", fx.orgA, true))
	fx.fleet.set(runnerOf("desktop", fx.orgA, true))
	p := fx.project(t, fx.orgA, "laptop")
	stale := fx.todo(t, p, func(x *model.Todo) { x.Status, x.Runner, x.RemoteID = model.StatusInProgress, "laptop", "r1" })
	other := fx.todo(t, p, func(x *model.Todo) { x.Status, x.Runner, x.RemoteID = model.StatusInProgress, "desktop", "r2" })
	ahead := time.Duration(0)
	fx.d.now = func() time.Time { return time.Now().Add(ahead) }

	completeReport(t, fx.d, "laptop")
	ahead = MissingFor - time.Second
	completeReport(t, fx.d, "laptop")
	ahead = MissingFor + time.Second // missing long enough, but looked at just now
	completeReport(t, fx.d, "laptop")
	if got := fx.get(t, stale.ID); got.Status != model.StatusInProgress {
		t.Fatalf("a report within reconcileEvery of the last look failed a task: %s %q", got.Status, got.Error)
	}
	ahead = MissingFor - time.Second + reconcileEvery
	completeReport(t, fx.d, "laptop")
	if got := fx.get(t, stale.ID); got.Status != model.StatusFailed {
		t.Fatalf("still %s at the next look after reconcileEvery", got.Status)
	}
	if got := fx.get(t, other.ID); got.Status != model.StatusInProgress {
		t.Errorf("another runner's task: %s %q", got.Status, got.Error)
	}
}

// A merging task the runner no longer has fails as an interrupted merge, to
// approve again; reconnecting starts the count over.
func TestReconcileMergingTaskAndReconnect(t *testing.T) {
	t.Parallel()

	fx := newFixture(t)
	fx.fleet.set(runnerOf("laptop", fx.orgA, true))
	p := fx.project(t, fx.orgA, "laptop")
	td := merging(t, fx, p)
	ahead := time.Duration(0)
	fx.d.now = func() time.Time { return time.Now().Add(ahead) }

	completeReport(t, fx.d, "laptop")
	fx.d.State("laptop", true) // it reconnected: reports before don't count
	ahead = MissingFor
	completeReport(t, fx.d, "laptop")
	if got := fx.get(t, td.ID); got.Status != model.StatusMerging {
		t.Fatalf("failed counting a report from before a reconnect: %s %q", got.Status, got.Error)
	}
	ahead = 2 * MissingFor
	completeReport(t, fx.d, "laptop")
	got := fx.get(t, td.ID)
	if got.Status != model.StatusFailed || !strings.Contains(got.Error, "while merging; approve it again") || got.Resumable {
		t.Fatalf("merging task the runner no longer has: %s %q resumable=%v", got.Status, got.Error, got.Resumable)
	}
}

// A merging task whose pull request is open waits on GitHub, not on its
// runner: it doesn't hold up the runner's update, nor show as merging there.
func TestMergingOnAPullRequestDoesntCountAsWork(t *testing.T) {
	t.Parallel()

	fx := newFixture(t)
	fx.fleet.set(runnerOf("laptop", fx.orgA, true))
	p := fx.project(t, fx.orgA, "laptop")
	onPR := merging(t, fx, p)
	if _, err := fx.st.UpdateTodo(onPR.ID, func(x *model.Todo) error {
		x.PR = &model.PullRequest{Number: 7, State: "OPEN", Waits: model.PRWaitReview}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if n := fx.d.Working("laptop"); n != 0 {
		t.Fatalf("Working %d with only a task waiting on its pull request, want 0", n)
	}
	merging(t, fx, p) // in the runner's merge queue
	if w := fx.d.WorkOf("laptop"); w != (Work{Merging: 1}) || fx.d.Working("laptop") != 1 {
		t.Fatalf("work %+v, Working %d; want 1 merging", w, fx.d.Working("laptop"))
	}
}

// A runner's reports say they list all its unfinished hub tasks.
func TestReportsAreComplete(t *testing.T) {
	t.Parallel()

	fx := newFixture(t)
	r := &Reporter{Store: fx.st}
	if rep := r.Build(time.Now()); !rep.Complete {
		t.Fatal("a runner's report isn't marked complete")
	}
}
