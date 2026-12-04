package queue

import (
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/klahr/dash/internal/model"
)

// originSubjects are the subjects of origin's main's last n commits, newest first.
func originSubjects(t *testing.T, origin string, n int) []string {
	t.Helper()
	return strings.Split(gitRun(t, origin, "log", fmt.Sprintf("-%d", n), "--format=%s", "main"), "\n")
}

// countPushes counts the pushes of h's project's default branch.
func (h *harness) countPushes() func() int {
	var mu sync.Mutex
	n := 0
	h.merges.OnPushed = func(p model.Project, branch, sha string) {
		mu.Lock()
		defer mu.Unlock()
		n++
	}
	return func() int { mu.Lock(); defer mu.Unlock(); return n }
}

// A project shared with runners batches too: the batch is tested once and
// lands on origin in one push, one squashed commit per task.
func TestSharedBatchLandsWithOnePush(t *testing.T) {
	parallel(t)

	titles := []string{"a", "b", "c"}
	runs := runsLog(t)
	h := newHarness(t, byTitle(t, titles, ownFile), model.Project{Name: "p", MergeBatch: 3,
		TestCommand: fmt.Sprintf("pwd >> '%s'", runs)})
	origin, _, ghCalls := h.runnerProject()
	if n := h.proj.MergeBatchSize(); n != 3 {
		t.Fatalf("a shared project's batch size is %d, want 3", n)
	}
	pushes := h.countPushes()
	tds := h.reviewed(titles...)
	h.approveTogether(tds)

	for _, td := range tds {
		td = h.waitFor(td.ID, model.StatusMerged)
		if body := gitRun(t, origin, "log", "-1", "--format=%B", td.MergedCommit); !strings.Contains(body, "Dash-Todo: "+td.ID) {
			t.Errorf("%s's merged commit %s isn't its own on origin:\n%s", td.Title, td.MergedCommit, body)
		}
		if log := h.logOf(td.ID); !strings.Contains(log, "batch of 3 passed") || !strings.Contains(log, "merged into main and pushed, tested in a batch with") {
			t.Errorf("%s's log should record the batch and the push:\n%s", td.Title, log)
		}
		noPR(t, td, ghCalls)
	}
	if n := batchRuns(t, runs); n != 1 {
		t.Errorf("the batch's tests ran %d times, want once", n)
	}
	if n := pushes(); n != 1 {
		t.Errorf("pushed %d times, want one push for the batch", n)
	}
	if got := originSubjects(t, origin, 3); !slices.Equal(got, []string{"c", "b", "a"}) {
		t.Errorf("origin's commits = %q, want one per task, in order", got)
	}
	if got, want := gitRun(t, h.proj.Path, "rev-parse", "main"), gitRun(t, origin, "rev-parse", "main"); got != want {
		t.Errorf("the clone's main is %s, origin's %s", got, want)
	}
}

// A shared project's batch that fails: the culprit is found one by one and
// sent back; the others land on origin.
func TestSharedBatchFailureBlamesOnlyTheCulprit(t *testing.T) {
	slow(t)
	parallel(t)

	titles := []string{"good1", "bad", "good2"}
	runs := runsLog(t)
	files := func(title string) map[string]string {
		if title == "bad" {
			return map[string]string{"bad.txt": "broken\n"}
		}
		return ownFile(title)
	}
	h := newHarness(t, byTitle(t, titles, files), model.Project{Name: "p", MergeBatch: 3,
		TestCommand: fmt.Sprintf("pwd >> '%s'; ! test -e bad.txt", runs)})
	origin, _, _ := h.runnerProject()
	pushes := h.countPushes()
	tds := h.reviewed(titles...)
	h.approveTogether(tds)

	for _, td := range []model.Todo{tds[0], tds[2]} {
		h.waitForWithin(td.ID, model.StatusMerged, 3*waitTimeout)
	}
	bad := h.waitFor(tds[1].ID, model.StatusFailed)
	if fb := strings.Join(bad.Feedback, "\n"); !strings.Contains(fb, "in a batch of 3") {
		t.Errorf("bad's feedback should say it was batched:\n%s", fb)
	}
	if _, err := gitRunErr(origin, "cat-file", "-e", "main:bad.txt"); err == nil {
		t.Error("the culprit landed on origin")
	}
	if got := originSubjects(t, origin, 2); !slices.Equal(got, []string{"good2", "good1"}) {
		t.Errorf("origin's commits = %q", got)
	}
	if n := batchRuns(t, runs); n != 4 {
		t.Errorf("tests ran %d times in the batch's checkout, want 4 (the batch, then each task)", n)
	}
	if n := pushes(); n != 1 {
		t.Errorf("pushed %d times, want one push for the tasks that passed", n)
	}
}

// Origin moves while a shared project's batch is tested: the push is
// rejected, nothing lands twice, and the batch is built and tested again on
// top of origin's new tip before it is pushed.
func TestSharedBatchRetestsWhenOriginMoves(t *testing.T) {
	slow(t)
	parallel(t)

	titles := []string{"a", "b"}
	runs := runsLog(t)
	h := newHarness(t, byTitle(t, titles, ownFile), model.Project{Name: "p", MergeBatch: 2,
		TestCommand: fmt.Sprintf("pwd >> '%s'", runs)})
	origin, other, _ := h.runnerProject()
	pushes := h.countPushes()
	tds := h.reviewed(titles...)
	var once sync.Once
	h.merges.batchTested = func() { once.Do(func() { pushFrom(t, other, "theirs.txt", "theirs\n") }) }
	h.approveTogether(tds)

	for _, td := range tds {
		td = h.waitFor(td.ID, model.StatusMerged)
		if log := h.logOf(td.ID); !strings.Contains(log, "moved on before the push; building and testing it again") {
			t.Errorf("%s's log should say origin moved:\n%s", td.Title, log)
		}
		if td.Checks == nil || !td.Checks.Passed || !slices.Equal(td.Checks.Batch, []string{tds[0].ID, tds[1].ID}) {
			t.Errorf("%s: want the batch's passing checks, got %+v", td.Title, td.Checks)
		}
	}
	if n := batchRuns(t, runs); n != 2 {
		t.Errorf("the batch's tests ran %d times, want 2 (again on top of origin's new tip)", n)
	}
	if n := pushes(); n != 1 {
		t.Errorf("pushed %d times, want 1", n)
	}
	if got := originSubjects(t, origin, 3); !slices.Equal(got, []string{"b", "a", "elsewhere: theirs.txt"}) {
		t.Errorf("origin's commits = %q, want each task once, on top of the other push", got)
	}
	// What landed is what was tested last.
	if tree, tested := gitRun(t, origin, "rev-parse", "main^{tree}"), h.batchTree(); tree != tested {
		t.Errorf("origin's tree %s isn't the tested tree %s", tree, tested)
	}
}
