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
			c := checker{}.run(context.Background(), model.Todo{}, p, dir, stage, func(string) {})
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

// shortChecksEntries is the entries of env that set DASH_CHECK_SHORT.
func shortChecksEntries(env []string) []string {
	var out []string
	for _, kv := range env {
		if strings.HasPrefix(kv, "DASH_CHECK_SHORT=") {
			out = append(out, kv)
		}
	}
	return out
}

// checksEnv drops a DASH_CHECK_SHORT the given environment already holds
// from a full run, and leaves a short run with exactly one DASH_CHECK_SHORT=1;
// the other variables stay, in order.
func TestChecksEnvShortVariable(t *testing.T) {
	parallel(t)

	for _, tc := range []struct {
		name  string
		env   []string
		short bool
		want  []string
	}{
		{"full, not set", []string{"PATH=/bin", "CI=1"}, false, []string{"PATH=/bin", "CI=1"}},
		{"full, set", []string{"PATH=/bin", "DASH_CHECK_SHORT=1"}, false, []string{"PATH=/bin"}},
		{"full, set twice", []string{"DASH_CHECK_SHORT=1", "PATH=/bin", "DASH_CHECK_SHORT=0"}, false, []string{"PATH=/bin"}},
		{"full, empty env", []string{}, false, []string{}},
		{"short, not set", []string{"PATH=/bin"}, true, []string{"PATH=/bin", "DASH_CHECK_SHORT=1"}},
		{"short, set", []string{"DASH_CHECK_SHORT=1", "PATH=/bin"}, true, []string{"PATH=/bin", "DASH_CHECK_SHORT=1"}},
		{"short, set to another value", []string{"PATH=/bin", "DASH_CHECK_SHORT=0"}, true, []string{"PATH=/bin", "DASH_CHECK_SHORT=1"}},
		{"another variable with the same prefix", []string{"DASH_CHECK_SHORTER=1"}, false, []string{"DASH_CHECK_SHORTER=1"}},
	} {
		in := append([]string(nil), tc.env...)
		got := checksEnv(tc.env, tc.short)
		if strings.Join(got, "\n") != strings.Join(tc.want, "\n") {
			t.Errorf("%s: checksEnv(%q, %v) = %q, want %q", tc.name, in, tc.short, got, tc.want)
		}
		if strings.Join(tc.env, "\n") != strings.Join(in, "\n") {
			t.Errorf("%s: checksEnv changed its argument: %q, was %q", tc.name, tc.env, in)
		}
	}
}

// With no environment given, checksEnv starts from Dash's own: a
// DASH_CHECK_SHORT that Dash was started with does not reach a full run, and
// a short run holds it once. Not parallel: it sets the process environment.
func TestChecksEnvDropsInheritedShortVariable(t *testing.T) {
	t.Setenv("DASH_CHECK_SHORT", "1")

	full := checksEnv(nil, false)
	if got := shortChecksEntries(full); len(got) != 0 {
		t.Errorf("full run inherited %q", got)
	}
	if len(full) == 0 {
		t.Error("full run has an empty environment, want Dash's own without DASH_CHECK_SHORT")
	}
	if got := shortChecksEntries(checksEnv(nil, true)); len(got) != 1 || got[0] != model.ShortChecksEnv {
		t.Errorf("short run has %q, want exactly %q", got, model.ShortChecksEnv)
	}

	// And through the checker: the test command of a full run does not see it.
	p := model.Project{Name: "p", TestCommand: `echo "short=${DASH_CHECK_SHORT:-}"`, MergeTests: model.MergeTestsFull}
	c := checker{}.run(context.Background(), model.Todo{}, p, t.TempDir(), "merge", func(string) {})
	if !c.Passed || strings.TrimSpace(c.Output) != "short=" || c.Short {
		t.Errorf("full run under DASH_CHECK_SHORT=1: passed=%v short=%v output %q, want %q", c.Passed, c.Short, c.Output, "short=")
	}
}
