package dispatch

import (
	"strings"
	"testing"
	"time"

	"github.com/klahr/dash/internal/model"
)

// spreadFixture is a project on two runners of org A that each run 5 tasks
// at once: "windows", on an account with little usage, and "linux", on a
// busier one, the way a queue that starts 5 tasks together found them.
func spreadFixture(t *testing.T) (*fixture, model.Project) {
	t.Helper()
	fx := newFixture(t)
	now := time.Now()
	win := usedRunner("windows", fx.orgA, "alice@example.com", 0.05, 0.05, now)
	win.Parallel = 5
	lin := usedRunner("linux", fx.orgA, "bob@example.com", 0.40, 0.40, now)
	lin.Parallel = 5
	fx.fleet.set(win)
	fx.fleet.set(lin)
	return fx, fx.project(t, fx.orgA, "windows", "linux")
}

// claimAll claims a new task of p for each of fns, one after the other as
// the queue does when it starts several at once, and counts the runners
// they went to. A task no runner takes counts under "".
func (fx *fixture) claimAll(t *testing.T, p model.Project, fns ...func(*model.Todo)) map[string]int {
	t.Helper()
	got := map[string]int{}
	for _, fn := range fns {
		rid, _, err := fx.d.Claim(p, fx.todo(t, p, fn))
		if err != nil {
			rid = ""
		}
		got[rid]++
	}
	return got
}

func times(n int, fn func(*model.Todo)) []func(*model.Todo) {
	out := make([]func(*model.Todo), n)
	for i := range out {
		out[i] = fn
	}
	return out
}

// Five tasks started together spread across two free runners, rather than
// all going to the one on the account with the most usage left.
func TestDispatchSpreadsTasksAcrossRunners(t *testing.T) {
	t.Parallel()
	fx, p := spreadFixture(t)
	got := fx.claimAll(t, p, times(5, nil)...)
	if got["windows"] != 3 || got["linux"] != 2 {
		t.Errorf("tasks per runner = %v, want 3 on windows (less usage, picked first) and 2 on linux", got)
	}
}

// Runners of different sizes fill up alike, relative to their limits.
func TestDispatchSpreadsByShareOfLimit(t *testing.T) {
	t.Parallel()
	fx, p := spreadFixture(t)
	small := usedRunner("linux", fx.orgA, "bob@example.com", 0.40, 0.40, time.Now())
	small.Parallel = 2
	fx.fleet.set(small)
	got := fx.claimAll(t, p, times(7, nil)...)
	if got["windows"] != 5 || got["linux"] != 2 {
		t.Errorf("tasks per runner = %v, want windows full (5) and linux full (2)", got)
	}
	// After 3 tasks, windows has 2 of 5 and linux 1 of 2: the next goes to
	// windows, the runner with the most free capacity.
	fx2, p2 := spreadFixture(t)
	fx2.fleet.set(small)
	if got := fx2.claimAll(t, p2, times(3, nil)...); got["windows"] != 2 || got["linux"] != 1 {
		t.Errorf("first 3 tasks per runner = %v, want 2 on windows and 1 on linux", got)
	}
}

// A task set to run on one runner goes there, though the other is idle.
func TestDispatchSpreadKeepsRunOn(t *testing.T) {
	t.Parallel()
	fx, p := spreadFixture(t)
	got := fx.claimAll(t, p, times(4, func(x *model.Todo) { x.RunOn = "linux" })...)
	if got["linux"] != 4 {
		t.Errorf("tasks per runner = %v, want all 4 on linux, which they are set to run on", got)
	}
	// It waits for its runner when that one is full, the other one idle.
	got = fx.claimAll(t, p, times(2, func(x *model.Todo) { x.RunOn = "linux" })...)
	if got["linux"] != 1 || got[""] != 1 || got["windows"] != 0 {
		t.Errorf("tasks per runner = %v, want 1 more on linux and 1 waiting for it", got)
	}
}

// A task that prefers labels goes to the free runner with them, however
// busy that one is next to the other; tasks without them spread as usual.
func TestDispatchSpreadKeepsPrefers(t *testing.T) {
	t.Parallel()
	fx, p := spreadFixture(t)
	fx.fleet.label("fast", "linux")
	prefersFast := func(x *model.Todo) { x.Prefers = []string{"fast"} }
	if got := fx.claimAll(t, p, times(3, prefersFast)...); got["linux"] != 3 {
		t.Errorf("tasks per runner = %v, want all 3 on linux, the runner they prefer", got)
	}
	if got := fx.claimAll(t, p, times(2, nil)...); got["windows"] != 2 {
		t.Errorf("tasks per runner = %v, want both on windows, the less busy", got)
	}
}

// With Tasks per runner set, a runner takes no more of the project's tasks
// than that: the rest go to the other runner, or wait.
func TestDispatchMaxPerRunner(t *testing.T) {
	t.Parallel()
	fx, p := spreadFixture(t)
	p, err := fx.st.UpdateProject(p.ID, func(x *model.Project) error { x.MaxPerRunner = 2; return nil })
	if err != nil {
		t.Fatal(err)
	}
	got := fx.claimAll(t, p, times(5, nil)...)
	if got["windows"] != 2 || got["linux"] != 2 || got[""] != 1 {
		t.Errorf("tasks per runner = %v, want 2 on each and 1 waiting", got)
	}
	td := fx.todo(t, p, nil)
	_, _, err = fx.d.Claim(p, td)
	if why := waitReasonOf(t, err); !strings.Contains(why, "windows runs 2 of this project's tasks (the most for one runner)") {
		t.Errorf("wait reason: %q", why)
	}
	// A task set to run on a runner at the cap waits for it too.
	if got := fx.claimAll(t, p, func(x *model.Todo) { x.RunOn = "linux" }); got[""] != 1 {
		t.Errorf("pinned task: %v, want it to wait", got)
	}
	// Another project's tasks don't count toward this one's cap.
	q := fx.project(t, fx.orgA, "windows")
	fx.busy(t, q, "windows", 1)
	p2, _ := fx.st.UpdateProject(q.ID, func(x *model.Project) error { x.MaxPerRunner = 2; return nil })
	if got := fx.claimAll(t, p2, nil); got["windows"] != 1 {
		t.Errorf("other project: %v, want windows to take it (1 of its tasks there)", got)
	}
}

// Without Tasks per runner (the default) a runner takes the project's
// tasks up to its own limit, as before.
func TestDispatchNoMaxPerRunnerByDefault(t *testing.T) {
	t.Parallel()
	fx, p := spreadFixture(t)
	if p.MaxPerRunner != 0 {
		t.Fatalf("MaxPerRunner = %d, want 0 by default", p.MaxPerRunner)
	}
	got := fx.claimAll(t, p, times(5, func(x *model.Todo) { x.RunOn = "windows" })...)
	if got["windows"] != 5 {
		t.Errorf("tasks per runner = %v, want all 5 on windows", got)
	}
}
