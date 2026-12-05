package gitops

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A git or gh a test starts must not hang the package. On a loaded Mac a
// child that never exited (or whose own child kept the output pipe open)
// held `go test ./...` until its time limit, and every package still
// running was killed with it. Started with context.Background and a plain
// exec.Command, nothing ever stopped it. testCtx and testCommand bound each
// test's commands, so a stuck one fails that test, by name, within minutes.
const (
	testCtxTimeout = 5 * time.Minute // all of a test's commands
	testCmdTimeout = 2 * time.Minute // one git a test helper runs
	testWaitDelay  = 5 * time.Second // as command() gives Dash's git
	standInTimeout = time.Minute     // a test whose git runs one quick stand-in
)

// standInCtx is testCtx for a test whose git runs a stand-in (for ssh or
// gh) once, which takes well under a second: a hang fails it within
// standInTimeout instead of testCtxTimeout.
//
// Such a stand-in is run by sh, or is a link to sh, rather than being a new
// executable git execs. macOS checks every new executable, scripts too,
// with syspolicyd on its first launch (about a third of a second each),
// and when many tests run at once that check can hold the launch back for
// minutes.
func standInCtx(t testing.TB) context.Context {
	return boundedCtx(t, standInTimeout)
}

// testCtx returns a context for t's commands that ends when t ends, after
// testCtxTimeout, or shortly before go test's own -timeout, whichever is
// first: a stuck command is then killed and t fails, instead of go test
// panicking with every test of the package still running.
func testCtx(t testing.TB) context.Context {
	return boundedCtx(t, testCtxTimeout)
}

func boundedCtx(t testing.TB, d time.Duration) context.Context {
	deadline := time.Now().Add(d)
	if td, ok := t.(interface{ Deadline() (time.Time, bool) }); ok {
		if end, ok := td.Deadline(); ok && end.Add(-30*time.Second).Before(deadline) {
			deadline = end.Add(-30 * time.Second)
		}
	}
	ctx, cancel := context.WithDeadline(t.Context(), deadline)
	t.Cleanup(cancel)
	return ctx
}

// The package's tests start their commands through testCtx and
// testCommand, never with an unbounded context or exec.Command.
func TestTestsBoundTheirCommands(t *testing.T) {
	t.Parallel()
	files, err := filepath.Glob("*_test.go")
	if err != nil {
		t.Fatal(err)
	}
	banned := []string{"context." + "Background()", "context." + "TODO()", "exec." + "Command("}
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for i, line := range strings.Split(string(b), "\n") {
			for _, s := range banned {
				if strings.Contains(line, s) {
					t.Errorf("%s:%d: %s: use testCtx(t) or testCommand(t, …), which can't hang the package", f, i+1, s)
				}
			}
		}
	}
}

// testCommand is exec.Command for a test helper, bounded like Dash's own
// git: killed after testCmdTimeout, and its output not waited for past
// testWaitDelay once it has exited or been killed.
func testCommand(t testing.TB, name string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(boundedCtx(t, testCmdTimeout), name, args...)
	cmd.WaitDelay = testWaitDelay
	return cmd
}
