package queue

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/klahr/dash/internal/agent"
	"github.com/klahr/dash/internal/model"
)

// A task running its checks after its Claude session holds no place of its
// project's (Project.MaxParallel): the next queued task is sent while it
// is still in progress.
func TestChecksFreeTheirProjectPlace(t *testing.T) {
	parallel(t)

	e, st, rem, _ := remoteEngine(t)
	p, _ := st.CreateProject(model.Project{Name: "shared", RemoteURL: "https://x/y", RunsOn: []string{"any"}, MaxParallel: 1})
	a, b := queued(t, st, p), queued(t, st, p)

	e.dispatch(context.Background())
	if len(rem.sent) != 1 {
		t.Fatalf("sent %v, want one task", rem.sent)
	}
	first, second := a.ID, b.ID
	if rem.sent[0] == b.ID {
		first, second = b.ID, a.ID
	}
	if got, _ := st.GetTodo(second); got.Status != model.StatusQueued || got.Waiting != ProjectFullNote(1) {
		t.Fatalf("second task with the first in its Claude session: %+v", got)
	}

	// Its runner reports the first's Claude session over and its checks running.
	if _, err := st.UpdateTodo(first, func(x *model.Todo) error { x.Checking = true; return nil }); err != nil {
		t.Fatal(err)
	}
	e.dispatch(context.Background())
	if got, _ := st.GetTodo(second); got.Status != model.StatusInProgress {
		t.Fatalf("second task with the first running its checks: %+v", got)
	}
	if got, _ := st.GetTodo(first); got.Status != model.StatusInProgress || !got.Checking {
		t.Fatalf("first task: %+v", got)
	}

	// Checking ends with in progress: a task back in the queue holds nothing.
	got, err := st.SetStatus(first, model.StatusReview, "")
	if err != nil || got.Checking {
		t.Fatalf("in review: %+v, %v", got, err)
	}
}

// On a runner, a hub's task queued for a retry after failed checks waits
// for its hub to send it again: the hub holds its project's limit across
// runners. Sent again (Retry cleared), it starts.
func TestRunnerRetryWaitsForItsHub(t *testing.T) {
	parallel(t)

	e, st, _, _ := remoteEngine(t)
	e.Remote = nil // a runner
	p, _ := st.CreateProject(model.Project{Name: "p"})
	td := queued(t, st, p)
	td, err := st.UpdateTodo(td.ID, func(x *model.Todo) error {
		x.HubTodoID, x.HubRetries, x.Retry = "hub-1", true, true
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if next := e.nextQueued(context.Background(), map[string]bool{}, true, false); next != nil {
		t.Fatalf("started %s before the hub sent it again", next.ID)
	}
	if _, err := st.UpdateTodo(td.ID, func(x *model.Todo) error { x.Retry = false; return nil }); err != nil {
		t.Fatal(err)
	}
	if next := e.nextQueued(context.Background(), map[string]bool{}, true, false); next == nil || next.ID != td.ID {
		t.Fatalf("sent again: next %v, want %s", next, td.ID)
	}
}

// A task's checks free its place in the project for a queued task; when
// they fail, its fix goes back through the queue and takes a place again
// only when one is free. At no time do more of the project's tasks than
// its limit run a Claude session.
func TestFailedChecksRetryTakesAPlaceAgain(t *testing.T) {
	parallel(t)

	// A's first run writes a failing a.txt and its fix a passing one; B's
	// run holds its Claude session until released, then writes a passing one.
	releaseB := make(chan struct{})
	bStarted := make(chan struct{})
	var bOnce sync.Once
	var mu sync.Mutex
	runs := map[string]int{} // worktree → Claude runs in it
	exe := &fakeExec{fn: func(_ int, req agent.ExecRequest) error {
		mu.Lock()
		runs[req.Dir]++
		n := runs[req.Dir]
		mu.Unlock()
		content := "pass\n"
		switch {
		case strings.Contains(req.Prompt, "do B"):
			bOnce.Do(func() { close(bStarted) })
			<-releaseB
		case n == 1:
			content = "fail\n"
		}
		return os.WriteFile(filepath.Join(req.Dir, "a.txt"), []byte(content), 0o644)
	}}
	gate := filepath.ToSlash(filepath.Join(t.TempDir(), "gate"))
	h := newHarness(t, exe, model.Project{Name: "p", MaxParallel: 1, MaxAutoFixes: 1,
		TestCommand: "while [ ! -f '" + gate + "' ]; do sleep 0.05; done; grep -qx pass a.txt"})

	// Watch the project's places: tasks in progress outside their checks.
	var most atomic.Int32
	stopWatch := make(chan struct{})
	watched := make(chan struct{})
	go func() {
		defer close(watched)
		for {
			n := int32(0)
			for _, x := range h.st.ListTodos(h.proj.ID, model.StatusInProgress) {
				if !x.Checking {
					n++
				}
			}
			if n > most.Load() {
				most.Store(n)
			}
			select {
			case <-stopWatch:
				return
			case <-time.After(2 * time.Millisecond):
			}
		}
	}()
	defer func() { close(stopWatch); <-watched }()

	a := h.add("A")
	waitFor(t, func() bool { x, _ := h.st.GetTodo(a.ID); return x.Checking })

	// A's checks run (held at the gate): B takes the place A freed.
	b := h.add("B")
	select {
	case <-bStarted:
	case <-time.After(waitTimeout):
		t.Fatal("B didn't start while A ran its checks")
	}
	if x, _ := h.st.GetTodo(a.ID); x.Status != model.StatusInProgress || !x.Checking {
		t.Fatalf("A while B runs: %+v", x)
	}

	// A's checks fail: its fix waits in the queue, as B holds the place.
	if err := os.WriteFile(filepath.FromSlash(gate), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool {
		x, _ := h.st.GetTodo(a.ID)
		return x.Status == model.StatusQueued && x.Retry && x.Waiting == ProjectFullNote(1)
	})
	time.Sleep(100 * time.Millisecond) // a dispatcher that skipped the limit would start A now
	if x, _ := h.st.GetTodo(a.ID); x.Status != model.StatusQueued || x.AutoFixes != 1 {
		t.Fatalf("A's fix with B in its Claude session: %+v", x)
	}

	// B finishes: A's fix takes the place, resumes its session, and passes.
	close(releaseB)
	h.waitFor(b.ID, model.StatusReview)
	got := h.waitFor(a.ID, model.StatusReview)
	if got.Checks == nil || !got.Checks.Passed || got.Retry || got.Checking || got.Runs != 2 {
		t.Fatalf("A after its fix: %+v", got)
	}
	var fix *agent.ExecRequest
	for _, c := range exe.Calls() {
		if c.Dir == got.Worktree.Path {
			fix = &c
		}
	}
	if fix == nil || fix.Resume == "" || !strings.Contains(fix.Prompt, "failed") {
		t.Fatalf("A's fix didn't resume its session with the checks' output: %+v", fix)
	}
	if n := most.Load(); n > 1 {
		t.Fatalf("%d of the project's tasks ran a Claude session at once; its limit is 1", n)
	}
}
