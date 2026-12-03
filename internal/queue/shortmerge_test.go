package queue

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/klahr/dash/internal/agent"
	"github.com/klahr/dash/internal/model"
)

// The test command gets DASH_CHECK_SHORT=1 only in the merge queue's run of
// a project whose Tests at merge is Short: never before review, by hand or
// in Claude's run_tests, and never in a project left on Full.
func TestShortChecksEnvOnlyAtMerge(t *testing.T) {
	parallel(t)

	dir := t.TempDir()
	for _, mergeTests := range []string{model.MergeTestsFull, model.MergeTestsShort} {
		p := model.Project{Name: "p", TestCommand: `echo "short=${DASH_CHECK_SHORT:-}"`, MergeTests: mergeTests}
		for _, stage := range []string{"review", "manual", "session", "merge"} {
			c := runChecksLog(context.Background(), nil, func(string) {}, nil, model.Todo{}, p, dir, stage, 0)
			wantShort := stage == "merge" && mergeTests == model.MergeTestsShort
			want := map[bool]string{true: "short=1", false: "short="}[wantShort]
			if !c.Passed || strings.TrimSpace(c.Output) != want || c.Short != wantShort {
				t.Errorf("tests at merge %q, stage %s: passed=%v short=%v output %q, want %q",
					mergeTests, stage, c.Passed, c.Short, c.Output, want)
			}
		}
	}
}

// A task in a project whose Tests at merge is Short is tested in full
// before review and short in the merge queue; on Full both runs are full.
func TestMergeQueueRunsShortChecks(t *testing.T) {
	for _, mergeTests := range []string{model.MergeTestsFull, model.MergeTestsShort} {
		t.Run("merge_tests="+mergeTests, func(t *testing.T) {
			parallel(t)

			log := filepath.Join(t.TempDir(), "runs.log")
			exe := &fakeExec{fn: func(n int, req agent.ExecRequest) error {
				write(t, req.Dir, "a.txt", "pass\n")
				return nil
			}}
			cmd := `echo "${DASH_CHECK_SHORT:-full}" >> '` + log + `' && grep -qx pass a.txt`
			h := newHarness(t, exe, model.Project{Name: "p", TestCommand: cmd, MergeTests: mergeTests})
			td := h.waitFor(h.add("make a").ID, model.StatusReview)
			if td.Checks == nil || !td.Checks.Passed || td.Checks.Short {
				t.Fatalf("want full passing checks in review, got %+v", td.Checks)
			}

			// A commit after review: the merge queue must test again.
			write(t, td.Worktree.Path, "b.txt", "more\n")
			gitIn(t, td.Worktree.Path, "add", "b.txt")
			gitIn(t, td.Worktree.Path, "commit", "-qm", "more")

			h.approveFresh(td.ID)
			td = h.waitFor(td.ID, model.StatusMerged)
			b, err := os.ReadFile(log)
			if err != nil {
				t.Fatal(err)
			}
			want := "full\nfull\n"
			if mergeTests == model.MergeTestsShort {
				want = "full\n1\n"
			}
			if string(b) != want {
				t.Errorf("runs (review, merge) saw DASH_CHECK_SHORT as %q, want %q", b, want)
			}
			short := mergeTests == model.MergeTestsShort
			if td.Checks == nil || td.Checks.Stage != "merge" || td.Checks.Short != short {
				t.Errorf("merge checks %+v, want stage merge, short=%v", td.Checks, short)
			}
		})
	}
}

// A short pass on exactly the files Dash commits doesn't stand in for the
// full run before review: the tests run again, in full.
func TestShortPassIsNotReusedBeforeReview(t *testing.T) {
	parallel(t)

	ids := make(chan string, 1)
	var h *harness
	exe := &fakeExec{fn: func(n int, req agent.ExecRequest) error {
		id := <-ids
		ids <- id
		write(t, req.Dir, "a.txt", "pass\n")
		c, err := h.engine.SessionTests(id)
		if err != nil || !c.Passed || c.Tree == "" {
			t.Errorf("run_tests: %+v %v", c, err)
		}
		// As if it had passed short: it mustn't count.
		if _, err := h.st.UpdateTodo(id, func(x *model.Todo) error { x.Checks.Short = true; return nil }); err != nil {
			t.Error(err)
		}
		return nil
	}}
	h = newHarness(t, exe, model.Project{Name: "p", TestCommand: "grep -qx pass a.txt", MergeTests: model.MergeTestsShort})
	td := h.add("make a")
	ids <- td.ID
	td = h.waitFor(td.ID, model.StatusReview)
	log, err := h.engine.Log.Read(td.ID)
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(string(log), "▶ tests: "); n != 2 || strings.Contains(string(log), "already passed") {
		t.Errorf("want the tests run again before review, log:\n%s", log)
	}
	if td.Checks == nil || !td.Checks.Passed || td.Checks.Short || td.Checks.Stage != "review" {
		t.Errorf("checks before review %+v, want a full pass", td.Checks)
	}
}
