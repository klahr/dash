package dispatch

import (
	"context"
	"testing"

	"github.com/klahr/dash/internal/model"
)

// onLaptop is a task of a new project, sent to runner laptop (its copy r1)
// and in status st there, as the hub last heard at the runner's revision rev.
func onLaptop(t *testing.T, fx *fixture, st model.TodoStatus, rev int64) model.Todo {
	t.Helper()
	fx.fleet.set(runnerOf("laptop", fx.orgA, true))
	p := fx.project(t, fx.orgA, "laptop")
	td := fx.todo(t, p, nil)
	for _, s := range []model.TodoStatus{model.StatusInProgress, st} {
		var err error
		if td, err = fx.st.UpdateTodo(td.ID, func(x *model.Todo) error {
			x.Status, x.Runner, x.RemoteID, x.RunnerRev = s, "laptop", "r1", rev
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	return td
}

// approveOnHub does what the hub's approve does for a task on a runner:
// the runner takes it (answering with its revision ack), then the hub
// moves it to merging.
func approveOnHub(t *testing.T, fx *fixture, td model.Todo, ack int64) {
	t.Helper()
	fx.fleet.mu.Lock()
	fx.fleet.ackRev = ack
	fx.fleet.mu.Unlock()
	if err := fx.d.Approve(context.Background(), td); err != nil {
		t.Fatal(err)
	}
	if _, err := fx.st.SetStatus(td.ID, model.StatusMerging, ""); err != nil {
		t.Fatal(err)
	}
}

// A report the runner built before it took the approve (still in review)
// arrives after the hub moved the task to merging: it is old news, and the
// card stays in Merging. Newer reports still apply, a failed merge's way
// back to review too.
func TestStaleReportAfterApproveIsIgnored(t *testing.T) {
	t.Parallel()

	fx := newFixture(t)
	td := onLaptop(t, fx, model.StatusReview, 0)
	report(t, fx.d, "laptop", TaskState{HubTodoID: td.ID, ID: "r1", Status: model.StatusReview, Rev: 100})
	if got := fx.get(t, td.ID); got.RunnerRev != 100 {
		t.Fatalf("runner rev = %d, want 100", got.RunnerRev)
	}

	approveOnHub(t, fx, td, 120)
	report(t, fx.d, "laptop", TaskState{HubTodoID: td.ID, ID: "r1", Status: model.StatusReview, Rev: 110})
	if got := fx.get(t, td.ID); got.Status != model.StatusMerging {
		t.Fatalf("after a report built before the approve: %s, want merging", got.Status)
	}
	report(t, fx.d, "laptop", TaskState{HubTodoID: td.ID, ID: "r1", Status: model.StatusMerging, Rev: 120})
	if got := fx.get(t, td.ID); got.Status != model.StatusMerging {
		t.Fatalf("after the runner's merging: %s", got.Status)
	}

	// The merge failed on the runner: back to review, at a newer revision.
	report(t, fx.d, "laptop", TaskState{HubTodoID: td.ID, ID: "r1", Status: model.StatusReview, Error: "conflict", Rev: 130})
	if got := fx.get(t, td.ID); got.Status != model.StatusReview || got.Error != "conflict" || got.RunnerRev != 130 {
		t.Fatalf("after a failed merge: %s %q rev %d, want review", got.Status, got.Error, got.RunnerRev)
	}
	// And a report older than that one, late, changes nothing.
	report(t, fx.d, "laptop", TaskState{HubTodoID: td.ID, ID: "r1", Status: model.StatusMerging, Rev: 125})
	if got := fx.get(t, td.ID); got.Status != model.StatusReview {
		t.Fatalf("after a late report: %s, want review", got.Status)
	}
}

// Canceled while running: the runner answers with its revision once
// canceled. A report it built just before (Claude had finished: in review)
// doesn't move the canceled task to review; the runner's report of the
// cancel does apply.
func TestStaleReportAfterCancelIsIgnored(t *testing.T) {
	t.Parallel()

	fx := newFixture(t)
	td := onLaptop(t, fx, model.StatusInProgress, 100)
	fx.fleet.mu.Lock()
	fx.fleet.ackRev = 120
	fx.fleet.mu.Unlock()
	if err := fx.d.Cancel(context.Background(), td); err != nil {
		t.Fatal(err)
	}
	if got := fx.get(t, td.ID); got.RunnerRev != 120 {
		t.Fatalf("runner rev after the cancel = %d, want 120", got.RunnerRev)
	}
	report(t, fx.d, "laptop", TaskState{HubTodoID: td.ID, ID: "r1", Status: model.StatusReview, Summary: "done", Rev: 110})
	if got := fx.get(t, td.ID); got.Status != model.StatusInProgress || got.Summary == "done" {
		t.Fatalf("after a report built before the cancel: %s %q, want in_progress", got.Status, got.Summary)
	}
	report(t, fx.d, "laptop", TaskState{HubTodoID: td.ID, ID: "r1", Status: model.StatusFailed, Error: "canceled", Rev: 130})
	if got := fx.get(t, td.ID); got.Status != model.StatusFailed || got.Error != "canceled" {
		t.Fatalf("after the runner's report of the cancel: %s %q, want failed (canceled)", got.Status, got.Error)
	}
}

// An older runner sends no revision, in its reports nor its answers: its
// reports apply as they come, as before.
func TestReportWithoutRevisionAppliesAsBefore(t *testing.T) {
	t.Parallel()

	fx := newFixture(t)
	td := onLaptop(t, fx, model.StatusReview, 0)
	approveOnHub(t, fx, td, 0)
	report(t, fx.d, "laptop", TaskState{HubTodoID: td.ID, ID: "r1", Status: model.StatusReview})
	if got := fx.get(t, td.ID); got.Status != model.StatusReview || got.RunnerRev != 0 {
		t.Fatalf("an older runner's report: %s rev %d, want review (applied)", got.Status, got.RunnerRev)
	}

	// Even after a newer runner's report (the runner was updated, then
	// rolled back): a report without a revision isn't held to one.
	report(t, fx.d, "laptop", TaskState{HubTodoID: td.ID, ID: "r1", Status: model.StatusReview, Rev: 500})
	if _, err := fx.st.SetStatus(td.ID, model.StatusMerging, ""); err != nil {
		t.Fatal(err)
	}
	report(t, fx.d, "laptop", TaskState{HubTodoID: td.ID, ID: "r1", Status: model.StatusMerging})
	if got := fx.get(t, td.ID); got.Status != model.StatusMerging {
		t.Fatalf("a report without a revision: %s, want merging", got.Status)
	}
}

// Sent back to Claude from review: the runner takes it again (answering
// with its revision), and a review report it built before doesn't move the
// running task back to review. Its next report does apply.
func TestStaleReportAfterSendBackIsIgnored(t *testing.T) {
	t.Parallel()

	fx := newFixture(t)
	td := onLaptop(t, fx, model.StatusReview, 100)
	p, err := fx.st.GetProject(td.ProjectID)
	if err != nil {
		t.Fatal(err)
	}
	// Sent back: queued on the hub, to go to the runner that has its session.
	td, err = fx.st.UpdateTodo(td.ID, func(x *model.Todo) error {
		x.Status, x.Resumable = model.StatusQueued, true
		x.Feedback = append(x.Feedback, "also fix the tests")
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	fx.fleet.mu.Lock()
	fx.fleet.answer = func(_ string, _ Task, a *Accepted) error { a.ID, a.Resumed, a.Rev = "r1", true, 300; return nil }
	fx.fleet.mu.Unlock()
	rid, remote, err := fx.d.Dispatch(context.Background(), p, td)
	if err != nil || rid != "laptop" || remote != "r1" {
		t.Fatalf("dispatch = %q %q %v", rid, remote, err)
	}
	// What the queue does with the answer.
	if _, err := fx.st.UpdateTodo(td.ID, func(x *model.Todo) error {
		x.Status, x.Runner, x.RemoteID = model.StatusInProgress, rid, remote
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if got := fx.get(t, td.ID); got.RunnerRev != 300 {
		t.Fatalf("runner rev after the send = %d, want 300", got.RunnerRev)
	}

	report(t, fx.d, "laptop", TaskState{HubTodoID: td.ID, ID: "r1", Status: model.StatusReview, Rev: 150})
	if got := fx.get(t, td.ID); got.Status != model.StatusInProgress {
		t.Fatalf("after a report built before the send: %s, want in_progress", got.Status)
	}
	report(t, fx.d, "laptop", TaskState{HubTodoID: td.ID, ID: "r1", Status: model.StatusReview, Summary: "done again", Rev: 400})
	if got := fx.get(t, td.ID); got.Status != model.StatusReview || got.Summary != "done again" {
		t.Fatalf("after the runner finished again: %s %q, want review", got.Status, got.Summary)
	}
}

// Sent to another runner, the task counts that runner's revisions anew,
// even when they are lower (its clock is behind).
func TestRevisionsStartOverOnAnotherRunner(t *testing.T) {
	t.Parallel()

	fx := newFixture(t)
	td := onLaptop(t, fx, model.StatusFailed, 900)
	fx.fleet.set(runnerOf("desk", fx.orgA, true))
	fx.fleet.label(fx.mustProject(t, td).RunsOn[0], "desk")
	fx.fleet.set(runnerOf("laptop", fx.orgA, false))
	td, err := fx.st.UpdateTodo(td.ID, func(x *model.Todo) error { x.Status = model.StatusQueued; return nil })
	if err != nil {
		t.Fatal(err)
	}
	fx.fleet.mu.Lock()
	fx.fleet.answer = func(_ string, _ Task, a *Accepted) error { a.ID, a.Rev = "d1", 50; return nil }
	fx.fleet.mu.Unlock()
	rid, remote, err := fx.d.Dispatch(context.Background(), fx.mustProject(t, td), td)
	if err != nil || rid != "desk" {
		t.Fatalf("dispatch = %q %v, want desk", rid, err)
	}
	if _, err := fx.st.UpdateTodo(td.ID, func(x *model.Todo) error {
		x.Status, x.Runner, x.RemoteID = model.StatusInProgress, rid, remote
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	report(t, fx.d, "desk", TaskState{HubTodoID: td.ID, ID: "d1", Status: model.StatusReview, Rev: 60})
	if got := fx.get(t, td.ID); got.Status != model.StatusReview || got.RunnerRev != 60 {
		t.Fatalf("on the new runner: %s rev %d, want review at 60", got.Status, got.RunnerRev)
	}
}

func (fx *fixture) mustProject(t *testing.T, td model.Todo) model.Project {
	t.Helper()
	p, err := fx.st.GetProject(td.ProjectID)
	if err != nil {
		t.Fatal(err)
	}
	return p
}
