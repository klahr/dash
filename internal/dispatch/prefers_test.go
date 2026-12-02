package dispatch

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/klahr/dash/internal/model"
	"github.com/klahr/dash/internal/tunnel"
)

// preferFixture is a project on two runners of org A, each taking one task
// at a time: "a-plain", with no GPU, first by name, and "gpubox", which
// reported an NVIDIA GPU. notes collects the tasks' log lines.
func preferFixture(t *testing.T) (*fixture, model.Project, *[]string) {
	t.Helper()
	fx := newFixture(t)
	plain := runnerOf("a-plain", fx.orgA, true)
	plain.Parallel = 1
	plain.Hardware = &model.Hardware{Cores: 4}
	gpu := runnerOf("gpubox", fx.orgA, true)
	gpu.Parallel = 1
	gpu.Hardware = &model.Hardware{Cores: 32, GPUs: []model.GPU{{Name: "NVIDIA RTX A6000", Vendor: "nvidia"}}}
	fx.fleet.set(plain)
	fx.fleet.set(gpu)
	p := fx.project(t, fx.orgA, "a-plain", "gpubox")
	notes := &[]string{}
	fx.d.Note = func(_ model.Todo, line string) { *notes = append(*notes, line) }
	return fx, p, notes
}

func prefersGPU(x *model.Todo) { x.Prefers = []string{"gpu"} }

// queuedAgo moves td's QueuedAt back by d, as if it had waited that long.
func (fx *fixture) queuedAgo(t *testing.T, td model.Todo, d time.Duration) model.Todo {
	t.Helper()
	td, err := fx.st.UpdateTodo(td.ID, func(x *model.Todo) error {
		at := time.Now().Add(-d)
		x.QueuedAt = &at
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return td
}

// A task that prefers a GPU goes to the free runner with one, though
// another free runner comes first; a task without Prefers still goes to
// either.
func TestPrefersGoesToAFreePreferredRunner(t *testing.T) {
	t.Parallel()

	fx, p, notes := preferFixture(t)
	rid, _, err := fx.d.Dispatch(context.Background(), p, fx.todo(t, p, prefersGPU))
	if err != nil || rid != "gpubox" {
		t.Fatalf("dispatch = %q %v, want gpubox", rid, err)
	}
	if hasNote(*notes, "No free runner") {
		t.Errorf("notes %q: it didn't fall back", *notes)
	}
	// Labels compare without case, and a task may prefer several.
	r := runnerOf("gpubox", fx.orgA, true)
	r.Parallel = 2 // the first task counts toward its load
	r.Hardware = &model.Hardware{Cores: 32, GPUs: []model.GPU{{Name: "NVIDIA RTX A6000", Vendor: "nvidia"}}}
	fx.fleet.set(r)
	rid, _, err = fx.d.Dispatch(context.Background(), p, fx.todo(t, p, func(x *model.Todo) { x.Prefers = []string{"GPU:nvidia", "cpu:32+"} }))
	if err != nil || rid != "gpubox" {
		t.Fatalf("dispatch = %q %v, want gpubox for gpu:nvidia and cpu:32+", rid, err)
	}
}

// While the runner with a GPU is busy, a task that prefers one waits, and
// says what for; the runner it skips takes other tasks meanwhile.
func TestPrefersWaitsWhileThePreferredRunnerIsBusy(t *testing.T) {
	t.Parallel()

	fx, p, _ := preferFixture(t)
	fx.todo(t, p, func(x *model.Todo) { x.Status, x.Runner = model.StatusInProgress, "gpubox" })
	ml := fx.todo(t, p, prefersGPU)
	_, _, err := fx.d.Dispatch(context.Background(), p, ml)
	var w *WaitError
	if !errors.As(err, &w) || !strings.HasPrefix(w.Reason, PreferWaitNote+"gpu") || !strings.Contains(w.Reason, "after 15 min") {
		t.Fatalf("err = %v, want a wait for a runner with gpu, for 15 min", err)
	}
	if strings.Contains(w.Reason, "none of the project's runners") {
		t.Errorf("reason %q: gpubox has a GPU", w.Reason)
	}
	if len(fx.fleet.tasks) != 0 {
		t.Fatalf("tasks sent: %+v", fx.fleet.tasks)
	}
	// The task queued after it isn't held up: a-plain takes it.
	rid, _, err := fx.d.Dispatch(context.Background(), p, fx.todo(t, p, nil))
	if err != nil || rid != "a-plain" {
		t.Fatalf("the next task: %q %v, want a-plain", rid, err)
	}
	// The project's wait counts, and the task's own over it.
	if _, err := fx.st.UpdateProject(p.ID, func(x *model.Project) error { x.PreferWait = 60; return nil }); err != nil {
		t.Fatal(err)
	}
	p, _ = fx.st.GetProject(p.ID)
	ml = fx.queuedAgo(t, ml, 30*time.Minute)
	fx.fleet.remove("a-plain")
	fx.fleet.set(func() tunnel.Runner { r := runnerOf("a-plain", fx.orgA, true); r.Parallel = 2; return r }())
	if _, _, err := fx.d.Dispatch(context.Background(), p, ml); !errors.As(err, &w) || !strings.Contains(w.Reason, "after 1 h") {
		t.Fatalf("after 30 min of the project's 1 h: %v, want it to wait", err)
	}
	ml, _ = fx.st.UpdateTodo(ml.ID, func(x *model.Todo) error { x.PreferWait = 20; return nil })
	if rid, _, err := fx.d.Dispatch(context.Background(), p, ml); err != nil || rid != "a-plain" {
		t.Fatalf("after 30 min of the task's own 20: %q %v, want a-plain", rid, err)
	}
}

// Once it has waited longer than its prefer-wait, the task runs on any
// free runner that may take it, and its log says why.
func TestPrefersFallsBackAfterTheWait(t *testing.T) {
	t.Parallel()

	fx, p, notes := preferFixture(t)
	fx.todo(t, p, func(x *model.Todo) { x.Status, x.Runner = model.StatusInProgress, "gpubox" })
	ml := fx.queuedAgo(t, fx.todo(t, p, prefersGPU), 16*time.Minute)
	rid, _, err := fx.d.Dispatch(context.Background(), p, ml)
	if err != nil || rid != "a-plain" {
		t.Fatalf("dispatch = %q %v, want a-plain after the wait", rid, err)
	}
	if !hasNote(*notes, "No free runner with gpu for 15 min; running on a-plain.") {
		t.Errorf("notes %q, want the fallback line", *notes)
	}
	// The hard filters still hold: a task set to run on gpubox waits for it.
	pinned := fx.queuedAgo(t, fx.todo(t, p, func(x *model.Todo) { prefersGPU(x); x.RunOn = "gpubox" }), time.Hour)
	if _, _, err := fx.d.Dispatch(context.Background(), p, pinned); err == nil {
		t.Fatal("a task pinned to busy gpubox was sent elsewhere")
	}
}

// Start now drops the preference for this run: the task runs at once on
// the free runner, and no fallback line is written.
func TestPrefersStartNowRunsAtOnce(t *testing.T) {
	t.Parallel()

	fx, p, notes := preferFixture(t)
	fx.todo(t, p, func(x *model.Todo) { x.Status, x.Runner = model.StatusInProgress, "gpubox" })
	ml := fx.todo(t, p, prefersGPU)
	if why := fx.d.PaceWait(p, ml); why != "" {
		t.Errorf("PaceWait = %q: waiting for a preferred runner isn't the pace", why)
	}
	rid, _, err := fx.d.Dispatch(context.Background(), p, fx.startNow(t, ml))
	if err != nil || rid != "a-plain" {
		t.Fatalf("dispatch = %q %v, want a-plain at once", rid, err)
	}
	if hasNote(*notes, "No free runner") {
		t.Errorf("notes %q: Start now isn't a fallback", *notes)
	}
}

// A runner that doesn't report its hardware (an older one) has none of its
// labels: a task that prefers a GPU waits, and says no runner has one; a
// label given by hand still counts.
func TestPrefersAndARunnerWithoutHardware(t *testing.T) {
	t.Parallel()

	fx := newFixture(t)
	fx.fleet.set(runnerOf("old", fx.orgA, true)) // Hardware nil
	p := fx.project(t, fx.orgA, "old")
	if l := (tunnel.Runner{OS: "linux", Arch: "amd64"}).AllLabels(); model.HasLabel(l, "gpu") || strings.Contains(strings.Join(l, ","), "cpu:") {
		t.Fatalf("labels %v of a runner without hardware", l)
	}
	_, _, err := fx.d.Dispatch(context.Background(), p, fx.todo(t, p, prefersGPU))
	var w *WaitError
	if !errors.As(err, &w) || !strings.Contains(w.Reason, "none of the project's runners has gpu") {
		t.Fatalf("err = %v, want a wait saying no runner has gpu", err)
	}
	if rid, _, err := fx.d.Dispatch(context.Background(), p, fx.todo(t, p, nil)); err != nil || rid != "old" {
		t.Fatalf("a task without Prefers: %q %v, want old", rid, err)
	}
	fx.fleet.label("gpu", "old")
	if rid, _, err := fx.d.Dispatch(context.Background(), p, fx.todo(t, p, prefersGPU)); err != nil || rid != "old" {
		t.Fatalf("with the label given by hand: %q %v, want old", rid, err)
	}
}
