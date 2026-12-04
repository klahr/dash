package queue

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/klahr/dash/internal/agent"
	"github.com/klahr/dash/internal/gitops"
	"github.com/klahr/dash/internal/model"
	"github.com/klahr/dash/internal/store"
)

type nopPub struct{}

func (nopPub) Publish(model.Event) {}

// fakeExec stands in for Claude Code: each call runs fn in the worktree.
type fakeExec struct {
	mu     sync.Mutex
	calls  []agent.ExecRequest
	fn     func(n int, req agent.ExecRequest) error
	block  bool   // run until canceled, like a Claude that never finishes
	result string // Claude's final message
}

// fakeExec has Claude Code's optional abilities (agent.Resumer, …).
func (*fakeExec) CanResume() bool            { return true }
func (*fakeExec) CanMCP() bool               { return true }
func (*fakeExec) CanPromptPermissions() bool { return true }

func (f *fakeExec) Run(ctx context.Context, req agent.ExecRequest, emit func(model.RunEvent)) (agent.ExecResult, error) {
	f.mu.Lock()
	f.calls = append(f.calls, req)
	n := len(f.calls)
	f.mu.Unlock()
	res := agent.ExecResult{SessionID: "sess-" + filepath.Base(req.Dir), CostUSD: 0.01, Turns: 1, Stop: "success", Result: f.result,
		Model: "claude-test", Usage: model.ChatUsage{InputTokens: 10, OutputTokens: 20, CacheReadTokens: 900, CacheCreationTokens: 90}}
	if f.block {
		<-ctx.Done()
		return res, ctx.Err()
	}
	return res, f.fn(n, req)
}

// runKinds lists the kinds of a todo's run records, comma-separated.
func runKinds(td model.Todo) string {
	var ks []string
	for _, r := range td.RunStats {
		ks = append(ks, r.Kind)
	}
	return strings.Join(ks, ",")
}

// lostSessionExec is a Claude Code that no longer has the session it is
// asked to resume.
type lostSessionExec struct{ fakeExec }

func (l *lostSessionExec) Run(ctx context.Context, req agent.ExecRequest, emit func(model.RunEvent)) (agent.ExecResult, error) {
	if req.Resume != "" {
		l.mu.Lock()
		l.calls = append(l.calls, req)
		l.mu.Unlock()
		return agent.ExecResult{ResumeFailed: true}, errors.New("no conversation found")
	}
	return l.fakeExec.Run(ctx, req, emit)
}

func (f *fakeExec) Calls() []agent.ExecRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]agent.ExecRequest(nil), f.calls...)
}

type harness struct {
	t      *testing.T
	st     *store.Store
	git    *gitops.Git
	engine *TodoEngine
	merges *MergeQueue
	proj   model.Project
	log    *TodoLog
	// stop stops the loops as a shutdown does, and waits for them.
	stop func()
}

func newHarness(t *testing.T, exe agent.Executor, p model.Project) *harness {
	t.Helper()
	parallel(t) // each harness has its own store, repo and loops
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	dir := t.TempDir()
	st, err := store.Open(filepath.Join(dir, "dash.db"), nopPub{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() }) // before TempDir is removed: Windows can't remove an open file
	g := gitops.New(nopPub{})
	p.Path, p.DefaultBranch = filepath.Join(dir, "repo"), "main"
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	if err := g.InitRepo(ctx, "p", p.Path, "main"); err != nil {
		t.Fatal(err)
	}
	p, err = st.CreateProject(p)
	if err != nil {
		t.Fatal(err)
	}
	log := &TodoLog{Pub: nopPub{}, Root: filepath.Join(dir, "logs")}
	mq := NewMergeQueue(st, g, nopPub{}, log, 16)
	mq.dirtyPoll = 50 * time.Millisecond
	// No timed pull request polls: tests poll by hand (pollPRs), and a timed
	// one would race theirs once a slow test passes the minute mark.
	mq.PRPoll = 0
	mq.WorktreeRoot = filepath.Join(dir, "worktrees")
	e := NewTodoEngine(&TodoEngine{
		Store: st, Git: g, Exec: exe, Pub: nopPub{}, Log: log, Merges: mq,
		WorktreeRoot: filepath.Join(dir, "worktrees"), MaxParallel: 2,
	})
	mq.Kick = e.Kick
	// Stop the loops and wait for them, and for the tasks and merges they
	// started, before TempDir is removed: a job may still be running git in
	// the repo (e.g. removing a merged worktree, or a fix run's worktree).
	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); e.Run(ctx) }()
	go func() { defer wg.Done(); mq.Run(ctx) }()
	stop := sync.OnceFunc(func() {
		cancel()
		// Bounded: a loop stuck after its context ended fails this test,
		// by name, instead of hanging the package until go test's timeout.
		if !waitGroup(&wg, waitTimeout) || !e.Wait(waitTimeout) || !mq.Wait(waitTimeout) {
			t.Errorf("the task engine or merge queue didn't stop within %s; goroutines:\n%s", waitTimeout, allStacks())
		}
	})
	t.Cleanup(stop)
	return &harness{t: t, st: st, git: g, engine: e, merges: mq, proj: p, log: log, stop: stop}
}

func (h *harness) add(title string) model.Todo {
	h.t.Helper()
	td, err := h.st.CreateTodo(model.Todo{ProjectID: h.proj.ID, Title: title, Prompt: "do " + title})
	if err != nil {
		h.t.Fatal(err)
	}
	if td, err = h.st.SetStatus(td.ID, model.StatusQueued, ""); err != nil {
		h.t.Fatal(err)
	}
	h.engine.Kick()
	return td
}

func (h *harness) waitFor(id string, want model.TodoStatus) model.Todo {
	h.t.Helper()
	return h.waitForWithin(id, want, waitTimeout)
}

// waitForWithin is waitFor with its own bound, for a wait that covers
// several test runs.
func (h *harness) waitForWithin(id string, want model.TodoStatus, timeout time.Duration) model.Todo {
	h.t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		td, err := h.st.GetTodo(id)
		if err == nil && td.Status == want {
			return td
		}
		time.Sleep(50 * time.Millisecond)
	}
	td, _ := h.st.GetTodo(id)
	log, _ := h.engine.Log.Read(id)
	h.t.Fatalf("todo %s: want %s, got %s (error %q)\nlog:\n%s", id, want, td.Status, td.Error, log)
	return td
}

func (h *harness) approve(id string) {
	h.t.Helper()
	if _, err := h.st.SetStatus(id, model.StatusMerging, ""); err != nil {
		h.t.Fatal(err)
	}
	if err := h.merges.Enqueue(model.MergeJob{TodoID: id, ProjectID: h.proj.ID}); err != nil {
		h.t.Fatal(err)
	}
}

func write(t *testing.T, dir, name, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestAutoApproveSkipsReviewOnlyWhenTestsPass(t *testing.T) {
	parallel(t)

	exe := &fakeExec{fn: func(n int, req agent.ExecRequest) error {
		write(t, req.Dir, "a.txt", map[bool]string{true: "pass\n", false: "broken\n"}[n == 1])
		return nil
	}}
	h := newHarness(t, exe, model.Project{Name: "p", AutoApprove: true, TestCommand: "grep -qx pass a.txt"})
	ok := h.add("good")
	h.waitFor(ok.ID, model.StatusMerged)
	bad := h.add("bad")
	h.waitFor(bad.ID, model.StatusReview)
}

func TestResumeQueuesMergesLostInARestart(t *testing.T) {
	parallel(t)

	exe := &fakeExec{fn: func(n int, req agent.ExecRequest) error {
		write(t, req.Dir, "a.txt", "a\n")
		return nil
	}}
	h := newHarness(t, exe, model.Project{Name: "p"})
	td := h.waitFor(h.add("a").ID, model.StatusReview)
	// Approved, but the merge job died with the old process.
	if _, err := h.st.SetStatus(td.ID, model.StatusMerging, ""); err != nil {
		t.Fatal(err)
	}
	h.merges.Resume()
	h.waitFor(td.ID, model.StatusMerged)
}

func TestFailingTestsGoBackToClaudeWithResume(t *testing.T) {
	parallel(t)

	exe := &fakeExec{fn: func(n int, req agent.ExecRequest) error {
		if n == 1 {
			write(t, req.Dir, "a.txt", "broken\n")
		} else {
			write(t, req.Dir, "a.txt", "pass\n")
		}
		return nil
	}}
	h := newHarness(t, exe, model.Project{Name: "p", TestCommand: "grep -qx pass a.txt", MaxAutoFixes: 2})
	td := h.add("make a")
	td = h.waitFor(td.ID, model.StatusReview)

	if td.Checks == nil || !td.Checks.Passed {
		t.Fatalf("want passing checks, got %+v", td.Checks)
	}
	if td.AutoFixes != 1 || td.Runs != 2 {
		t.Fatalf("want 1 auto-fix over 2 runs, got %d / %d", td.AutoFixes, td.Runs)
	}
	if td.DiffFiles != 1 || td.DiffAdd != 1 || td.DiffDel != 0 {
		t.Fatalf("want diff stat 1 file +1 -0, got %d +%d -%d", td.DiffFiles, td.DiffAdd, td.DiffDel)
	}

	calls := exe.Calls()
	if calls[0].Resume != "" {
		t.Fatalf("first run should not resume")
	}
	if calls[1].Resume != td.SessionID || td.SessionID == "" {
		t.Fatalf("second run should resume %q, got %q", td.SessionID, calls[1].Resume)
	}
	if !strings.Contains(calls[1].Prompt, "grep -qx pass a.txt") || strings.Contains(calls[1].Prompt, "do make a") {
		t.Fatalf("resumed prompt should carry only the test failure, got:\n%s", calls[1].Prompt)
	}
	// Each run is recorded with its kind and tokens.
	if got := runKinds(td); got != "first,notes" {
		t.Fatalf("run kinds = %s, want first,notes", got)
	}
	for _, r := range td.RunStats {
		if r.Model != "claude-test" || r.InputTokens != 10 || r.OutputTokens != 20 || r.CacheReadTokens != 900 ||
			r.CacheCreationTokens != 90 || r.Turns != 1 || r.CostUSD != 0.01 || r.At.IsZero() {
			t.Fatalf("run record: %+v", r)
		}
	}

	// The timeline marks each run's boundaries and shows the notes sent to Claude.
	evs, _ := h.engine.Log.Events(td.ID)
	var runs []string
	for _, e := range evs {
		switch e.Kind {
		case "run_start", "run_end":
			runs = append(runs, e.Kind+":"+e.Text)
		case "prompt":
			runs = append(runs, "prompt")
			if !strings.Contains(e.Text, "grep -qx pass a.txt") {
				t.Errorf("prompt event should carry the test failure, got %q", e.Text)
			}
		}
	}
	if got := strings.Join(runs, ","); got != "run_start:Started,run_end:,run_start:Rework,prompt,run_end:" {
		t.Fatalf("run events: %s", got)
	}

	// Re-running the tests by hand records a "manual" result without Claude.
	write(t, td.Worktree.Path, "a.txt", "broken\n")
	if err := h.engine.RunTestsFor(td.ID, false); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(waitTimeout)
	for time.Now().Before(deadline) {
		if x, _ := h.st.GetTodo(td.ID); x.Checks != nil && x.Checks.Stage == "manual" {
			if x.Checks.Passed || x.Runs != 2 {
				t.Fatalf("manual run: want failing checks and no extra Claude run, got passed=%v runs=%d", x.Checks.Passed, x.Runs)
			}
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("manual test run never finished")
}

func TestTestsStillFailingAfterFixesReachesReview(t *testing.T) {
	parallel(t)

	exe := &fakeExec{fn: func(n int, req agent.ExecRequest) error {
		write(t, req.Dir, "a.txt", "broken "+string(rune('0'+n))+"\n")
		return nil
	}}
	h := newHarness(t, exe, model.Project{Name: "p", TestCommand: "grep -qx pass a.txt", MaxAutoFixes: 1})
	td := h.waitFor(h.add("make a").ID, model.StatusReview)
	if td.Checks == nil || td.Checks.Passed || td.AutoFixes != 1 {
		t.Fatalf("want failing checks after 1 fix, got checks=%+v fixes=%d", td.Checks, td.AutoFixes)
	}
}

func TestSetupAndCopyFiles(t *testing.T) {
	parallel(t)

	exe := &fakeExec{fn: func(n int, req agent.ExecRequest) error {
		for _, f := range []string{".env", "setup.txt"} {
			if _, err := os.Stat(filepath.Join(req.Dir, f)); err != nil {
				return err // fails the todo, which the test will report
			}
		}
		write(t, req.Dir, "done.txt", "x")
		return nil
	}}
	h := newHarness(t, exe, model.Project{Name: "p", SetupCommand: "echo hi > setup.txt", CopyFiles: []string{".env", "missing.txt"}})
	write(t, h.proj.Path, ".env", "SECRET=1\n")
	h.waitFor(h.add("needs env").ID, model.StatusReview)
}

func TestConflictIsResolvedByClaudeAndMerged(t *testing.T) {
	parallel(t)

	exe := &fakeExec{fn: func(n int, req agent.ExecRequest) error {
		path := filepath.Join(req.Dir, "shared.txt")
		b, _ := os.ReadFile(path)
		switch {
		case strings.Contains(string(b), "<<<<<<<"):
			// Resolve: keep both sides.
			var keep []string
			for _, l := range strings.Split(string(b), "\n") {
				marker := false
				for _, m := range []string{"<<<<<<<", "|||||||", "=======", ">>>>>>>"} {
					marker = marker || strings.HasPrefix(l, m)
				}
				if !marker && l != "" {
					keep = append(keep, l)
				}
			}
			return os.WriteFile(path, []byte(strings.Join(keep, "\n")+"\n"), 0o644)
		default:
			return os.WriteFile(path, []byte("line from "+filepath.Base(req.Dir)+"\n"), 0o644)
		}
	}}
	h := newHarness(t, exe, model.Project{Name: "p", MaxAutoFixes: 2})
	a, b := h.add("first"), h.add("second")
	h.waitFor(a.ID, model.StatusReview)
	h.waitFor(b.ID, model.StatusReview)

	h.approve(a.ID)
	h.waitFor(a.ID, model.StatusMerged)
	h.approve(b.ID) // conflicts with a on shared.txt → Claude resolves → auto-merges
	tb := h.waitFor(b.ID, model.StatusMerged)
	if tb.AutoFixes != 1 {
		t.Fatalf("want 1 auto-fix for the conflict, got %d", tb.AutoFixes)
	}

	content, err := os.ReadFile(filepath.Join(h.proj.Path, "shared.txt"))
	if err != nil {
		t.Fatal(err)
	}
	got := string(content)
	if strings.Contains(got, "<<<<<<<") || !strings.Contains(got, "todo-"+a.ID) || !strings.Contains(got, "todo-"+b.ID) {
		t.Fatalf("main should contain both changes and no markers, got:\n%s", got)
	}
	// Squash: initial commit + one commit per todo.
	out, err := exec.Command("git", "-C", h.proj.Path, "log", "--oneline", "main").Output()
	if err != nil {
		t.Fatal(err)
	}
	if n := len(strings.Split(strings.TrimSpace(string(out)), "\n")); n != 3 {
		t.Fatalf("want 3 commits on main (init + 2 squashes), got %d:\n%s", n, out)
	}
}

// Two approved todos that both conflict are fixed one after the other: the
// second waits for the first to land, so one fix each covers everything.
func TestConflictsAreFixedOneAtATime(t *testing.T) {
	slow(t)
	parallel(t)

	var mu sync.Mutex
	fixing, overlap := 0, false
	exe := &fakeExec{fn: func(n int, req agent.ExecRequest) error {
		path := filepath.Join(req.Dir, "shared.txt")
		b, _ := os.ReadFile(path)
		if !strings.Contains(string(b), "<<<<<<<") {
			return os.WriteFile(path, []byte("line from "+filepath.Base(req.Dir)+"\n"), 0o644)
		}
		mu.Lock()
		fixing++
		overlap = overlap || fixing > 1
		mu.Unlock()
		time.Sleep(300 * time.Millisecond) // long enough for a second fix to start alongside
		mu.Lock()
		fixing--
		mu.Unlock()
		var keep []string
		for _, l := range strings.Split(string(b), "\n") {
			if l != "" && !strings.HasPrefix(l, "<<<<<<<") && !strings.HasPrefix(l, "|||||||") &&
				!strings.HasPrefix(l, "=======") && !strings.HasPrefix(l, ">>>>>>>") {
				keep = append(keep, l)
			}
		}
		return os.WriteFile(path, []byte(strings.Join(keep, "\n")+"\n"), 0o644)
	}}
	h := newHarness(t, exe, model.Project{Name: "p", MaxAutoFixes: 1})
	a, b, c := h.add("first"), h.add("second"), h.add("third")
	for _, td := range []model.Todo{a, b, c} {
		h.waitFor(td.ID, model.StatusReview)
	}
	h.approve(a.ID)
	h.waitFor(a.ID, model.StatusMerged)
	h.approve(b.ID)
	h.approve(c.ID) // both conflict with a, and with each other
	h.waitFor(b.ID, model.StatusMerged)
	h.waitFor(c.ID, model.StatusMerged)
	mu.Lock()
	defer mu.Unlock()
	if overlap {
		t.Fatal("two conflict fixes ran at the same time")
	}
	got, _ := os.ReadFile(filepath.Join(h.proj.Path, "shared.txt"))
	for _, td := range []model.Todo{a, b, c} {
		if !strings.Contains(string(got), "todo-"+td.ID) {
			t.Fatalf("main should contain all three changes, got:\n%s", got)
		}
	}
}

func TestConflictWithoutFixesLeftFails(t *testing.T) {
	parallel(t)

	exe := &fakeExec{fn: func(n int, req agent.ExecRequest) error {
		return os.WriteFile(filepath.Join(req.Dir, "shared.txt"), []byte(filepath.Base(req.Dir)+"\n"), 0o644)
	}}
	h := newHarness(t, exe, model.Project{Name: "p", MaxAutoFixes: 0})
	a, b := h.add("first"), h.add("second")
	h.waitFor(a.ID, model.StatusReview)
	h.waitFor(b.ID, model.StatusReview)
	h.approve(a.ID)
	h.waitFor(a.ID, model.StatusMerged)
	h.approve(b.ID)
	tb := h.waitFor(b.ID, model.StatusFailed)
	if !tb.MergeMain || !strings.Contains(tb.Error, "conflicts") {
		t.Fatalf("want failed with MergeMain set for the rework, got merge_main=%v error=%q", tb.MergeMain, tb.Error)
	}
}

func TestNoChangesExplainedInChat(t *testing.T) {
	parallel(t)

	exe := &fakeExec{fn: func(int, agent.ExecRequest) error { return nil }, result: "It already works; nothing to change."}
	h := newHarness(t, exe, model.Project{Name: "p"})
	a := h.add("noop")
	h.waitFor(a.ID, model.StatusReview)
	chat := h.st.TodoChat(a.ID)
	if len(chat) != 1 || chat[0].Role != "assistant" ||
		!strings.Contains(chat[0].Content, "without changing any files") || !strings.Contains(chat[0].Content, "It already works") {
		t.Fatalf("want the answer quoted in the chat, got %+v", chat)
	}
	// Approving a task without changes closes it.
	h.approve(a.ID)
	if got := h.waitFor(a.ID, model.StatusMerged); got.MergedCommit != "" || !got.NoChanges {
		t.Fatalf("want no commit and no_changes for a task without changes, got %q, no_changes=%v", got.MergedCommit, got.NoChanges)
	}
}

// Resolving a conflict by keeping exactly our side leaves nothing to stage;
// the merge must still be concluded.
func TestConflictResolvedAsOursStillMerges(t *testing.T) {
	parallel(t)

	exe := &fakeExec{fn: func(n int, req agent.ExecRequest) error {
		return os.WriteFile(filepath.Join(req.Dir, "shared.txt"), []byte(filepath.Base(req.Dir)+"\n"), 0o644)
	}}
	h := newHarness(t, exe, model.Project{Name: "p", MaxAutoFixes: 1})
	a, b := h.add("first"), h.add("second")
	h.waitFor(a.ID, model.StatusReview)
	h.waitFor(b.ID, model.StatusReview)
	h.approve(a.ID)
	h.waitFor(a.ID, model.StatusMerged)
	h.approve(b.ID)
	h.waitFor(b.ID, model.StatusMerged)
}

// A commit on main while the merge re-tests is merged in and tested before landing.
func TestMainMovingDuringMergeIsMergedAgain(t *testing.T) {
	parallel(t)

	exe := &fakeExec{fn: func(n int, req agent.ExecRequest) error {
		write(t, req.Dir, "a.txt", "a\n")
		return nil
	}}
	runs := filepath.Join(t.TempDir(), "runs")
	h := newHarness(t, exe, model.Project{Name: "p", MaxAutoFixes: 1})
	commit := func(name string) string {
		return "echo x > " + name + " && git add " + name + " && git -c commit.gpgsign=false -c user.name=t -c user.email=t@t commit -qm " + name
	}
	// Run 1 is the review, run 2 the merge: it commits on main, so run 3 must follow.
	h.proj, _ = h.st.UpdateProject(h.proj.ID, func(p *model.Project) error {
		p.TestCommand = "echo >> " + sq(runs) + "; if [ $(wc -l < " + sq(runs) + ") -eq 2 ]; then (cd " + sq(p.Path) + " && " + commit("c.txt") + "); fi"
		return nil
	})
	td := h.waitFor(h.add("a").ID, model.StatusReview)
	if out, err := shellCmd("cd " + sq(h.proj.Path) + " && " + commit("b.txt")).CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	h.approve(td.ID)
	h.waitFor(td.ID, model.StatusMerged)

	for _, f := range []string{"a.txt", "b.txt", "c.txt"} {
		if _, err := os.Stat(filepath.Join(h.proj.Path, f)); err != nil {
			t.Fatalf("main should have %s: %v", f, err)
		}
	}
	if b, _ := os.ReadFile(runs); strings.Count(string(b), "\n") != 3 {
		t.Fatalf("want 3 test runs (review, merge, re-merge), got %d", strings.Count(string(b), "\n"))
	}
	if log, _ := h.engine.Log.Read(td.ID); !strings.Contains(log, "moved during the merge") {
		t.Fatalf("log should mention the re-merge:\n%s", log)
	}
}

// pauseExec blocks on its first run until canceled, then finishes normally.
type pauseExec struct {
	fakeExec
	started chan struct{}
}

func (p *pauseExec) Run(ctx context.Context, req agent.ExecRequest, emit func(model.RunEvent)) (agent.ExecResult, error) {
	if len(p.Calls()) == 0 {
		p.mu.Lock()
		p.calls = append(p.calls, req)
		p.mu.Unlock()
		close(p.started)
		<-ctx.Done()
		return agent.ExecResult{SessionID: "sess-paused"}, ctx.Err()
	}
	return p.fakeExec.Run(ctx, req, emit)
}

func TestPauseRequeuesAndResumeContinuesTheSession(t *testing.T) {
	parallel(t)

	exe := &pauseExec{started: make(chan struct{}), fakeExec: fakeExec{fn: func(n int, req agent.ExecRequest) error {
		write(t, req.Dir, "a.txt", "done\n")
		return nil
	}}}
	h := newHarness(t, exe, model.Project{Name: "p"})
	td := h.add("make a")
	<-exe.started
	if _, err := h.engine.Pause(td.ID); err != nil {
		t.Fatal(err)
	}
	td = h.waitFor(td.ID, model.StatusQueued)
	if !td.Paused || td.SessionID != "sess-paused" || td.Worktree == nil {
		t.Fatalf("want a paused todo keeping its session and worktree, got paused=%v session=%q", td.Paused, td.SessionID)
	}
	time.Sleep(300 * time.Millisecond)
	if n := len(exe.Calls()); n != 1 {
		t.Fatalf("a paused todo must not be dispatched; got %d runs", n)
	}

	if _, err := h.engine.Resume(td.ID); err != nil {
		t.Fatal(err)
	}
	td = h.waitFor(td.ID, model.StatusReview)
	if calls := exe.Calls(); len(calls) != 2 || calls[1].Resume != "sess-paused" {
		t.Fatalf("resume should continue the paused session, got %+v", calls)
	}
	if got := runKinds(td); got != "first,interrupted" {
		t.Fatalf("run kinds = %s, want first,interrupted", got)
	}
	if td.Paused {
		t.Fatal("paused flag should be cleared")
	}

	if _, err := h.engine.Pause(td.ID); err == nil {
		t.Fatal("pausing a todo in review should fail")
	}
}

func TestEditorEditIsCommittedWithoutClaude(t *testing.T) {
	parallel(t)

	exe := &fakeExec{fn: func(int, agent.ExecRequest) error { return nil }}
	h := newHarness(t, exe, model.Project{Name: "p"})
	ctx := context.Background()
	write(t, h.proj.Path, "a.txt", "old\n")
	if _, err := h.git.CommitAll(ctx, "p", h.proj.Path, "add a.txt"); err != nil {
		t.Fatal(err)
	}
	blob, err := h.git.Blob(ctx, "p", h.proj.Path, "main", "a.txt")
	if err != nil {
		t.Fatal(err)
	}
	queue := func(blob string) model.Todo {
		td, err := h.st.CreateTodo(model.Todo{ProjectID: h.proj.ID, Title: "Edit a.txt",
			Edits: []model.FileEdit{{Path: "a.txt", Blob: blob, Content: "new\n"}}})
		if err != nil {
			t.Fatal(err)
		}
		if td, err = h.st.SetStatus(td.ID, model.StatusQueued, ""); err != nil {
			t.Fatal(err)
		}
		h.engine.Kick()
		return td
	}

	td := h.waitFor(queue(blob).ID, model.StatusReview)
	if !td.EditsApplied || len(exe.Calls()) != 0 {
		t.Fatalf("applied %v, Claude calls %d", td.EditsApplied, len(exe.Calls()))
	}
	if got, _ := os.ReadFile(filepath.Join(td.Worktree.Path, "a.txt")); string(got) != "new\n" {
		t.Fatalf("worktree a.txt = %q", got)
	}

	// An edit of a version main no longer has is refused.
	stale := h.waitFor(queue("0000000000000000000000000000000000000000").ID, model.StatusFailed)
	if !strings.Contains(stale.Error, "changed on main") {
		t.Fatalf("error = %q", stale.Error)
	}
}

func TestInterruptFailsRunningTodosAndTheyCanBeQueuedAgain(t *testing.T) {
	parallel(t)

	exe := &fakeExec{block: true}
	h := newHarness(t, exe, model.Project{Name: "p"})
	td := h.add("make a")
	h.waitFor(td.ID, model.StatusInProgress)
	for deadline := time.Now().Add(waitTimeout); len(exe.Calls()) == 0; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("claude never started")
		}
	}
	if n := h.engine.Interrupt("the hub is unreachable"); n != 1 {
		t.Fatalf("interrupted %d todos, want 1", n)
	}
	td = h.waitFor(td.ID, model.StatusFailed)
	if td.Error != "interrupted: the hub is unreachable" {
		t.Fatalf("error %q", td.Error)
	}
	if td.Worktree == nil {
		t.Fatal("the worktree should be kept to continue")
	}

	// Queued again, it runs again, and a later cancel reads as a cancel.
	if _, err := h.st.SetStatus(td.ID, model.StatusQueued, ""); err != nil {
		t.Fatal(err)
	}
	h.engine.Kick()
	for deadline := time.Now().Add(waitTimeout); len(exe.Calls()) < 2; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("requeued todo never ran")
		}
	}
	h.engine.Cancel(td.ID)
	if td = h.waitFor(td.ID, model.StatusFailed); td.Error != "canceled" {
		t.Fatalf("cancel after an interrupt: %q", td.Error)
	}
}

// An edit with no blob creates a file (e.g. a new skill from the Claude
// settings), with its folders; one that exists by then is refused.
func TestEditorEditCreatesNewFile(t *testing.T) {
	parallel(t)

	exe := &fakeExec{fn: func(int, agent.ExecRequest) error { return nil }}
	h := newHarness(t, exe, model.Project{Name: "p"})
	queue := func(path string) model.Todo {
		td, err := h.st.CreateTodo(model.Todo{ProjectID: h.proj.ID, Title: "Create " + path,
			Edits: []model.FileEdit{{Path: path, Content: "---\nname: x\n---\n"}}})
		if err != nil {
			t.Fatal(err)
		}
		if td, err = h.st.SetStatus(td.ID, model.StatusQueued, ""); err != nil {
			t.Fatal(err)
		}
		h.engine.Kick()
		return td
	}
	td := h.waitFor(queue(".claude/skills/x/SKILL.md").ID, model.StatusReview)
	if got, _ := os.ReadFile(filepath.Join(td.Worktree.Path, ".claude/skills/x/SKILL.md")); string(got) != "---\nname: x\n---\n" || len(exe.Calls()) != 0 {
		t.Fatalf("new file = %q, Claude calls %d", got, len(exe.Calls()))
	}

	write(t, h.proj.Path, "b.txt", "there\n")
	if _, err := h.git.CommitAll(context.Background(), "p", h.proj.Path, "add b.txt"); err != nil {
		t.Fatal(err)
	}
	if failed := h.waitFor(queue("b.txt").ID, model.StatusFailed); !strings.Contains(failed.Error, "changed on main") {
		t.Fatalf("error = %q", failed.Error)
	}
}

// A runner's copy of a hub project approves automatically when the hub's
// link said so: a finished task whose tests pass goes to the merge queue,
// not to review.
func TestHubLinkedProjectAutoApproves(t *testing.T) {
	parallel(t)

	exe := &fakeExec{fn: func(n int, req agent.ExecRequest) error {
		write(t, req.Dir, "a.txt", "pass\n")
		return nil
	}}
	h := newHarness(t, exe, model.Project{Name: "p", HubProjectID: "hub-p1", AutoApprove: true,
		MaxAutoFixes: model.DefaultMaxAutoFixes, TestCommand: "grep -qx pass a.txt"})
	td := h.waitFor(h.add("good").ID, model.StatusMerged)
	log, _ := h.engine.Log.Read(td.ID)
	if !strings.Contains(string(log), "approved automatically") || strings.Contains(string(log), "ready for review") {
		t.Errorf("want the task approved automatically, log:\n%s", log)
	}
}

// TestLostSessionIsRecordedAsRetry: when the session to resume is gone,
// the fresh run with the full prompt is recorded as a retry.
func TestLostSessionIsRecordedAsRetry(t *testing.T) {
	parallel(t)

	exe := &lostSessionExec{fakeExec{fn: func(n int, req agent.ExecRequest) error {
		if n == 1 {
			write(t, req.Dir, "a.txt", "broken\n")
		} else {
			write(t, req.Dir, "a.txt", "pass\n")
		}
		return nil
	}}}
	h := newHarness(t, exe, model.Project{Name: "p", TestCommand: "grep -qx pass a.txt", MaxAutoFixes: 2})
	td := h.add("make a")
	td = h.waitFor(td.ID, model.StatusReview)
	if calls := exe.Calls(); len(calls) != 3 || calls[1].Resume == "" || calls[2].Resume != "" {
		t.Fatalf("want a run, a failed resume and a fresh run, got %+v", calls)
	}
	if got := runKinds(td); got != "first,retry" {
		t.Fatalf("run kinds = %s, want first,retry", got)
	}
}

// Pausing a project pauses its running and queued tasks and holds back new
// ones; resuming it lets them go on, the running one in its own session,
// but leaves a task paused on its own paused.
func TestPauseProjectPausesItsTasksUntilResumed(t *testing.T) {
	parallel(t)

	exe := &pauseExec{started: make(chan struct{}), fakeExec: fakeExec{fn: func(n int, req agent.ExecRequest) error {
		write(t, req.Dir, "f"+strconv.Itoa(n)+".txt", "done\n")
		return nil
	}}}
	h := newHarness(t, exe, model.Project{Name: "p"})
	own, err := h.st.CreateTodo(model.Todo{ProjectID: h.proj.ID, Title: "own", Prompt: "do own"})
	if err == nil {
		own, err = h.st.UpdateTodo(own.ID, func(x *model.Todo) error { x.Status, x.Paused = model.StatusQueued, true; return nil })
	}
	if err != nil {
		t.Fatal(err)
	}
	run := h.add("run")
	<-exe.started

	p, missed, err := h.engine.PauseProject(h.proj.ID, nil)
	if err != nil || missed != 0 || !p.Paused {
		t.Fatalf("pause project: paused %v, missed %d, err %v", p.Paused, missed, err)
	}
	run = h.waitFor(run.ID, model.StatusQueued)
	if !run.Paused || run.SessionID != "sess-paused" {
		t.Fatalf("the running task: paused %v, session %q", run.Paused, run.SessionID)
	}
	later := h.add("later")
	time.Sleep(300 * time.Millisecond)
	if got, _ := h.st.GetTodo(later.ID); got.Status != model.StatusQueued || got.Waiting != ProjectPausedNote {
		t.Fatalf("a task queued while the project is paused: %s, waiting %q", got.Status, got.Waiting)
	}
	if n := len(exe.Calls()); n != 1 {
		t.Fatalf("nothing may run while the project is paused; got %d runs", n)
	}

	if _, err := h.engine.ResumeProject(h.proj.ID); err != nil {
		t.Fatal(err)
	}
	run = h.waitFor(run.ID, model.StatusReview)
	h.waitFor(later.ID, model.StatusReview)
	if got := runKinds(run); got != "first,interrupted" {
		t.Errorf("the paused run should continue its session: run kinds %s", got)
	}
	if got, _ := h.st.GetTodo(own.ID); got.Status != model.StatusQueued || !got.Paused {
		t.Errorf("a task paused on its own: %s, paused %v; want it still paused", got.Status, got.Paused)
	}
	if p, _ := h.st.GetProject(h.proj.ID); p.Paused || len(p.PausedTodos) != 0 {
		t.Errorf("after resume: project paused %v, paused todos %v", p.Paused, p.PausedTodos)
	}
}

// A task made from a commit preview's live edits starts its branch at their
// commit (rebased onto main) instead of running Claude, and goes to Review;
// with a conflict in that commit it goes there at once, its checks failed
// on the conflict, so Review shows it rather than Claude being sent to fix
// failing tests unasked.
func TestLiveCommitTaskStartsAtTheCommit(t *testing.T) {
	parallel(t)

	exe := &fakeExec{fn: func(int, agent.ExecRequest) error { return nil }}
	h := newHarness(t, exe, model.Project{Name: "p"})
	ctx := context.Background()
	write(t, h.proj.Path, "style.css", "red\n")
	if _, err := h.git.CommitAll(ctx, "p", h.proj.Path, "add style.css"); err != nil {
		t.Fatal(err)
	}
	main, _ := h.git.Head(ctx, "p", h.proj.Path, "main")
	main = strings.TrimSpace(main)
	// A commit on top of main, as the runner makes it from live edits.
	commitOnMain := func(content, msg string) string {
		t.Helper()
		tree := strings.TrimSpace(gitOut(t, h.proj.Path, "hash-object", content, "-w", "--stdin"))
		idx := strings.TrimSpace(gitOut(t, h.proj.Path, "mktree", "100644 blob "+tree+"\tstyle.css\n"))
		return strings.TrimSpace(gitOut(t, h.proj.Path, "commit-tree", "", idx, "-p", main, "-m", msg))
	}
	queue := func(commit string, conflicts []string) model.Todo {
		td, err := h.st.CreateTodo(model.Todo{ProjectID: h.proj.ID, Title: "Green", Prompt: "make it green", LiveCommit: commit, LiveConflicts: conflicts})
		if err != nil {
			t.Fatal(err)
		}
		if td, err = h.st.SetStatus(td.ID, model.StatusQueued, ""); err != nil {
			t.Fatal(err)
		}
		h.engine.Kick()
		return td
	}

	green := commitOnMain("green\n", "Make it green")
	td := h.waitFor(queue(green, nil).ID, model.StatusReview)
	if !td.EditsApplied || len(exe.Calls()) != 0 || td.DiffFiles != 1 {
		t.Fatalf("applied %v, Claude calls %d, files %d", td.EditsApplied, len(exe.Calls()), td.DiffFiles)
	}
	if head := strings.TrimSpace(gitOut(t, td.Worktree.Path, "rev-parse", "", "HEAD")); head != green {
		t.Fatalf("branch at %s, want the live commit %s", head, green)
	}
	if td.Worktree.BaseCommit != main {
		t.Errorf("base %s, want main %s", td.Worktree.BaseCommit, main)
	}

	conflicted := commitOnMain("<<<<<<< main\nblue\n=======\npurple\n>>>>>>> live\n", "Purple")
	td = h.waitFor(queue(conflicted, []string{"style.css"}).ID, model.StatusReview)
	if len(exe.Calls()) != 0 || !td.HadConflict || td.Checks == nil || td.Checks.Passed || !strings.Contains(td.Checks.Output, "style.css") {
		t.Fatalf("conflicting live commit: calls %d, conflict %v, checks %+v", len(exe.Calls()), td.HadConflict, td.Checks)
	}
}

// gitOut runs git subcommand sub in dir, with stdin and args.
func gitOut(t *testing.T, dir string, sub, stdin string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@t", sub}, args...)...)
	cmd.Stdin = strings.NewReader(stdin)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %s %v: %v %s", sub, args, err, out)
	}
	return string(out)
}
