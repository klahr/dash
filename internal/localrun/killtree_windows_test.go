package localrun

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// Cancelling a bash script kills the processes it started too, so Run
// returns at once instead of waiting for a sleep that holds the output pipe.
func TestGroupKillsTreeWindows(t *testing.T) {
	bash := Bash()
	if _, err := exec.LookPath(bash); err != nil {
		t.Skipf("no bash: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	// A subshell in the middle, so the sleeps are grandchildren.
	cmd := exec.CommandContext(ctx, bash, "-c", "(sleep 30 & sleep 30 & wait) & wait")
	cmd.Dir = t.TempDir() // removing it fails while a sleep still runs there
	Group(cmd, syscall.SIGKILL, 20*time.Second)
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := Start(cmd); err != nil {
		t.Fatal(err)
	}
	defer Reap(cmd)
	time.Sleep(time.Second)
	start := time.Now()
	cancel()
	if err := cmd.Wait(); err == nil {
		t.Fatal("Wait succeeded; want it killed")
	}
	if d := time.Since(start); d > 10*time.Second {
		t.Fatalf("Wait took %v after the cancel; the tree wasn't killed", d)
	}
}

// Reap ends what a finished command left running in the background.
func TestReapEndsLeftoversWindows(t *testing.T) {
	bash := Bash()
	if _, err := exec.LookPath(bash); err != nil {
		t.Skipf("no bash: %v", err)
	}
	// The leftover's parent, a forked bash, is gone by the time Reap runs:
	// it can't be found by parent pids.
	cmd := exec.CommandContext(context.Background(), bash, "-c", "(sleep 2; echo late > late) >/dev/null 2>&1 & echo started")
	cmd.Dir = t.TempDir()
	Group(cmd, syscall.SIGKILL, time.Second)
	var out bytes.Buffer
	cmd.Stdout = &out
	if err := Run(cmd); err != nil || !bytes.Contains(out.Bytes(), []byte("started")) {
		t.Fatalf("Run: %v %q", err, out.String())
	}
	Reap(cmd)
	time.Sleep(4 * time.Second)
	if _, err := os.Stat(filepath.Join(cmd.Dir, "late")); err == nil {
		t.Fatal("what the command left running in the background still ran after Reap")
	}
}
