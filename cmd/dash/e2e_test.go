package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/klahr/dash/internal/store"
	"github.com/klahr/dash/internal/testbin"
	"github.com/klahr/dash/internal/testgit"
)

// The end-to-end tests (hub*_test.go, browser_test.go) run dash's real
// binaries. They build them once per package run, into a directory TestMain
// removes (or, in scripts/check.sh on macOS, one in $DASH_TEST_BIN_DIR that
// the script removes), and run in parallel: each has its own temporary
// directories and free ports. `go test -short` skips them.

func TestMain(m *testing.M) {
	store.UseMigratedTemplateInTests() // in-process stores; the built dash migrates for real
	// The dash processes find only the CLIs the tests put on their PATH,
	// not ones installed in the usual folders (localrun.AgentPath).
	os.Setenv("DASH_AGENT_PATH", "off")
	if err := killChildrenOnExit(); err != nil {
		// Not fatal: the tests still stop their servers when they finish.
		fmt.Fprintln(os.Stderr, "dash e2e: servers may outlive a killed test run:", err)
	}
	code := testgit.Run(m)
	if bins.dir != "" && os.Getenv("DASH_TEST_BIN_DIR") == "" {
		_ = os.RemoveAll(bins.dir)
	}
	os.Exit(code)
}

var bins struct {
	once       sync.Once
	dir        string
	dash, fake string
	leftovers  io.Closer // held open until this process ends (stopLeftovers)
	err        error
}

// endToEnd marks an end-to-end test: skipped with -short, and run in
// parallel with the other end-to-end tests.
func endToEnd(t *testing.T) {
	t.Helper()
	if testing.Short() {
		t.Skip("end-to-end: builds and runs dash (skipped with -short)")
	}
	t.Parallel()
}

// buildDash returns dash and testdata/fakeclaude, built on the first call.
// The fake claude is alone in its directory, named claude, for a PATH.
func buildDash(t *testing.T) (dash, fakeClaude string) {
	t.Helper()
	bins.once.Do(func() {
		if bins.dir, bins.err = os.MkdirTemp(os.Getenv("DASH_TEST_BIN_DIR"), "dash-e2e-"); bins.err != nil {
			return
		}
		var err error
		if bins.leftovers, err = stopLeftovers(bins.dir); err != nil {
			// Not fatal: the tests still stop their servers when they finish.
			fmt.Fprintln(os.Stderr, "dash e2e: servers may outlive a killed test run:", err)
		}
		bins.dash = filepath.Join(bins.dir, testbin.Exe("dash"))
		bins.fake = filepath.Join(bins.dir, "fakebin", testbin.Exe("claude"))
		var wg sync.WaitGroup
		errs := make([]error, 2)
		for i, b := range [][2]string{{bins.dash, "."}, {bins.fake, "./testdata/fakeclaude"}} {
			wg.Go(func() {
				if out, err := exec.Command("go", "build", "-ldflags", os.Getenv("DASH_TEST_LDFLAGS"), "-o", b[0], b[1]).CombinedOutput(); err != nil {
					errs[i] = fmt.Errorf("go build %s: %v\n%s", b[1], err, out)
				}
			})
		}
		wg.Wait()
		if bins.err = errors.Join(errs...); bins.err != nil {
			return
		}
		// Run each new binary once, together, before any test starts one.
		for i, b := range [][]string{{bins.dash, "version"}, {bins.fake, "--version"}} {
			wg.Go(func() { errs[i] = warmUp(b[0], b[1:]...) })
		}
		wg.Wait()
		bins.err = errors.Join(errs...)
	})
	if bins.err != nil {
		t.Fatal(bins.err)
	}
	return bins.dash, bins.fake
}

// warmUp runs a newly built binary once, with time to spare. macOS checks
// a new executable the first time it runs, and on a busy machine that took
// a minute or more: longer than the 30 seconds dash gives `claude
// --version` (clicheck.RunTimeout; a dash that finds no claude takes no
// task), and a large part of the time a test gives a hub to start. Here
// the check is paid once, before any test runs the binary. scripts/check.sh
// kills a binary that still hasn't started after 4 minutes, and knows the
// tests that failed for it by this error ("run dash once: signal: killed").
func warmUp(bin string, args ...string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, args...)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("run %s once: %v\n%s", filepath.Base(bin), err, out)
	}
	return nil
}

// runTimeout is how long a test gives a dash command that ends by itself
// (dash -h, a hub that can't listen): it fails then, instead of hanging
// until go test's own time limit.
const runTimeout = 3 * time.Minute

// commandTimed is exec.Command with runTimeout.
func commandTimed(t *testing.T, name string, args ...string) *exec.Cmd {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), runTimeout)
	t.Cleanup(cancel)
	return exec.CommandContext(ctx, name, args...)
}
