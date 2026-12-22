package queue

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/klahr/dash/internal/model"
)

// A batch whose test command says the machine can't run the tests just now
// (model.TestsUnavailableExit) blames nobody and tests nobody on their own:
// its tasks wait, are tried again later, and land.
func TestUnavailableTestsRetryLater(t *testing.T) {
	slow(t)
	parallel(t)

	titles := []string{"a", "b"}
	runs := runsLog(t)
	flag := filepath.ToSlash(filepath.Join(t.TempDir(), "down"))
	h := newHarness(t, byTitle(t, titles, ownFile), model.Project{Name: "p", MergeBatch: 2,
		TestCommand: fmt.Sprintf("pwd >> '%s'; case \"$PWD\" in *_batch*) test -e '%s' || { touch '%s'; exit %d; };; esac",
			runs, flag, flag, model.TestsUnavailableExit)})
	h.merges.unavailableRetry = 200 * time.Millisecond
	tds := h.reviewed(titles...)
	h.approveTogether(tds)
	for _, td := range tds {
		td = h.waitFor(td.ID, model.StatusMerged)
		if td.Error != "" || len(td.Feedback) > 0 {
			t.Errorf("%s: error %q, feedback %q", td.Title, td.Error, td.Feedback)
		}
		if log := h.logOf(td.ID); !strings.Contains(log, "not blaming the task, trying again") {
			t.Errorf("%s's log should say it waits to try again:\n%s", td.Title, log)
		}
		if log := h.logOf(td.ID); strings.Contains(log, "testing it on its own") {
			t.Errorf("%s was tested on its own to find a culprit:\n%s", td.Title, log)
		}
	}
}

// The same for a task merging on its own: tests that can't run just now don't
// send it back to Claude. It waits, is tested again and lands.
func TestUnavailableTestsRetryLaterForSingleTask(t *testing.T) {
	slow(t)
	parallel(t)

	exe := byTitle(t, []string{"a"}, ownFile)
	flag := filepath.ToSlash(filepath.Join(t.TempDir(), "down"))
	// main.txt comes in with the merge: the tests pass in review, can't run
	// the first time they see it, and pass after that.
	h := newHarness(t, exe, model.Project{Name: "p", MaxAutoFixes: 1,
		TestCommand: fmt.Sprintf("if test -e main.txt && ! test -e '%s'; then touch '%s'; exit %d; fi",
			flag, flag, model.TestsUnavailableExit)})
	h.merges.unavailableRetry = 200 * time.Millisecond
	td := h.reviewed("a")[0]
	if td.Checks == nil || !td.Checks.Passed {
		t.Fatalf("want passing checks in review, got %+v", td.Checks)
	}

	h.commitOnMain("main.txt", "from main\n")
	h.approve(td.ID)
	td = h.waitFor(td.ID, model.StatusMerged)
	if td.Error != "" || len(td.Feedback) > 0 {
		t.Errorf("error %q, feedback %q", td.Error, td.Feedback)
	}
	if log := h.logOf(td.ID); !strings.Contains(log, "not blaming the task, trying again") {
		t.Errorf("the log should say it waits to try again:\n%s", log)
	}
	if n := testRuns(t, h, td.ID); n != 3 {
		t.Errorf("tests ran %d times, want 3: in review, unavailable, and again", n)
	}
	if n := len(exe.Calls()); n != 1 {
		t.Errorf("Claude ran %d times, want once", n)
	}
}

// A merge waiting to run its tests again says so, and is dropped when the
// task leaves merging meanwhile: it isn't tested again, nor marked failed.
func TestUnavailableTestsRetryCancelled(t *testing.T) {
	slow(t)
	parallel(t)

	runs := runsLog(t)
	h := newHarness(t, byTitle(t, []string{"a"}, ownFile), model.Project{Name: "p",
		TestCommand: fmt.Sprintf("echo run >> '%s'; exit %d", runs, model.TestsUnavailableExit)})
	// Long enough to cancel the merge before it is tried again, also on a
	// busy machine.
	h.merges.unavailableRetry = 2 * time.Second
	ran := func() int {
		t.Helper()
		b, err := os.ReadFile(runs)
		if err != nil {
			t.Fatal(err)
		}
		return strings.Count(string(b), "run")
	}
	td := h.reviewed("a")[0]
	inReview := ran()

	h.approve(td.ID)
	h.waitStep(td.ID, "retry", atStep(model.MergeStepRetry))
	// The worker takes this up once it is all done with the merge job, whose
	// end (settle) must keep the step.
	if err := h.merges.Do(context.Background(), h.proj.ID, func(context.Context) {}); err != nil {
		t.Fatal(err)
	}
	got, err := h.st.GetTodo(td.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != model.StatusMerging || got.MergeStep == nil || got.MergeStep.Step != model.MergeStepRetry ||
		!strings.HasPrefix(got.Error, "Not merged yet") {
		t.Errorf("while waiting: status %s, merge step %s, error %q", got.Status, stepString(got.MergeStep), got.Error)
	}
	if _, err := h.st.SetStatus(td.ID, model.StatusReview, ""); err != nil {
		t.Fatal(err)
	}
	before := ran()
	if before != inReview+1 {
		t.Errorf("the merge ran the tests %d times before it was cancelled, want once", before-inReview)
	}

	// The wait is over once its goroutine forgets the task; a job it then
	// queued by mistake gets a moment to show up.
	for deadline := time.Now().Add(waitTimeout); ; time.Sleep(20 * time.Millisecond) {
		if _, busy := h.merges.waiting.Load(td.ID); !busy {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the wait to try again never ended")
		}
	}
	time.Sleep(200 * time.Millisecond)
	h.drained()
	if got, err = h.st.GetTodo(td.ID); err != nil {
		t.Fatal(err)
	}
	if got.Status != model.StatusReview || got.Error != "" {
		t.Errorf("after the wait: status %s, error %q; want still in review", got.Status, got.Error)
	}
	if n := ran(); n != before {
		t.Errorf("the tests ran %d more times after the merge was cancelled", n-before)
	}
}

// Tests that couldn't run when Claude finished aren't sent back to Claude
// to fix: the task goes to Review with them.
func TestUnavailableTestsNotSentToClaude(t *testing.T) {
	parallel(t)

	exe := byTitle(t, []string{"x"}, ownFile)
	h := newHarness(t, exe, model.Project{Name: "p", MaxAutoFixes: 2,
		TestCommand: fmt.Sprintf("exit %d", model.TestsUnavailableExit)})
	td := h.waitFor(h.add("x").ID, model.StatusReview)
	if td.AutoFixes != 0 || td.Checks == nil || !td.Checks.Unavailable() {
		t.Errorf("auto fixes %d, checks %+v", td.AutoFixes, td.Checks)
	}
	if n := len(exe.Calls()); n != 1 {
		t.Errorf("Claude ran %d times, want once", n)
	}
}
