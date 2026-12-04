package queue

import (
	"runtime"
	"sync"
	"testing"
	"time"
)

// waitTimeout bounds a test's wait for background work (a merge job, a
// fake gh call). Alone that work takes well under a second, but under a
// full `go test ./...` on a busy machine (macOS especially) it has taken
// over 10 seconds, and on Windows a single merge step (git subprocesses)
// over 20, so a batch merge, or a merge with its tests and a fix by Claude,
// can take well over a minute. The bound is generous: a
// passing test never waits for it.
const waitTimeout = 3 * time.Minute

// allStacks is every goroutine's stack, for a test that reports something
// stuck.
func allStacks() string {
	buf := make([]byte, 1<<20)
	return string(buf[:runtime.Stack(buf, true)])
}

// slow skips t under -short: it is an end-to-end test that runs git
// hundreds of times, which is slow where starting a process is (Windows).
// Project settings → Tests at merge: Short runs go test -short; the full
// run keeps it.
func slow(t *testing.T) {
	t.Helper()
	if testing.Short() {
		t.Skip("slow end-to-end test (skipped with -short)")
	}
}

// parallelTests holds the tests that already called t.Parallel, which
// panics when called twice.
var parallelTests sync.Map // *testing.T → struct{}

// parallel runs t in parallel with the other tests, once: both a test and
// newHarness call it.
func parallel(t *testing.T) {
	if _, set := parallelTests.LoadOrStore(t, struct{}{}); set {
		return
	}
	t.Cleanup(func() { parallelTests.Delete(t) })
	t.Parallel()
}
