package queue

import (
	"fmt"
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
