package dispatch

import (
	"context"
	"testing"

	"github.com/klahr/dash/internal/model"
)

// A runner's report that a task runs its checks frees the task's place in
// its project on the hub (Tasks per runner too), while the runner's load
// still counts it. Its report of a retry waiting for a place queues the
// task on the hub, which sends it back to the same runner, to continue.
func TestChecksAndRetriesOnTheHub(t *testing.T) {
	t.Parallel()

	fx := newFixture(t)
	fx.fleet.set(runnerOf("laptop", fx.orgA, true)) // runs 2 at once
	p := fx.project(t, fx.orgA, "laptop")
	p, err := fx.st.UpdateProject(p.ID, func(x *model.Project) error { x.MaxPerRunner = 1; return nil })
	if err != nil {
		t.Fatal(err)
	}
	a := fx.todo(t, p, func(x *model.Todo) { x.Status, x.Runner, x.RemoteID = model.StatusInProgress, "laptop", "r1" })

	if _, _, err := fx.d.Dispatch(context.Background(), p, fx.todo(t, p, nil)); err == nil {
		t.Fatal("sent a second task while the first runs its Claude session on the runner (Tasks per runner 1)")
	}

	report(t, fx.d, "laptop", TaskState{HubTodoID: a.ID, ID: "r1", Status: model.StatusInProgress, Checking: true})
	if got := fx.get(t, a.ID); got.Status != model.StatusInProgress || !got.Checking {
		t.Fatalf("after the runner reported checks: %+v", got)
	}
	b := fx.todo(t, p, nil)
	if _, _, err := fx.d.Dispatch(context.Background(), p, b); err != nil {
		t.Fatalf("a task running its checks held its place: %v", err)
	}
	if n := fx.d.Busy("laptop"); n != 1 {
		t.Errorf("runner load %d, want 1 (the task in its checks)", n)
	}
	tasks := fx.fleet.tasks
	if len(tasks) == 0 || !tasks[len(tasks)-1].Retries {
		t.Fatalf("the hub didn't say it queues retries: %+v", tasks)
	}

	// The checks failed: the runner waits for the hub to send it again.
	report(t, fx.d, "laptop", TaskState{HubTodoID: a.ID, ID: "r1", Status: model.StatusQueued, Retry: true, Session: true})
	got := fx.get(t, a.ID)
	if got.Status != model.StatusQueued || !got.Retry || !got.Rejoin || got.Checking || got.Runner != "laptop" {
		t.Fatalf("after the runner reported a retry: %+v", got)
	}
	// It takes a place again: not while B holds the runner's one.
	if _, _, err := fx.d.Dispatch(context.Background(), p, got); err == nil {
		t.Fatal("sent the retry back past Tasks per runner")
	}
	if _, err := fx.st.SetStatus(b.ID, model.StatusReview, ""); err != nil {
		t.Fatal(err)
	}
	if _, _, err := fx.d.Dispatch(context.Background(), p, got); err != nil {
		t.Fatalf("sending the retry back: %v", err)
	}
	last := fx.fleet.tasks[len(fx.fleet.tasks)-1]
	if last.HubTodoID != a.ID || last.Fresh || !last.Rejoin {
		t.Fatalf("the retry wasn't sent back to continue on its runner: %+v", last)
	}

	// Queued on the runner without Retry (waiting for room there) is still
	// running there, as before.
	c := fx.todo(t, p, func(x *model.Todo) { x.Status, x.Runner, x.RemoteID = model.StatusInProgress, "laptop", "r3" })
	report(t, fx.d, "laptop", TaskState{HubTodoID: c.ID, ID: "r3", Status: model.StatusQueued})
	if got := fx.get(t, c.ID); got.Status != model.StatusInProgress {
		t.Errorf("queued on the runner: %s, want in progress", got.Status)
	}
}
