package localrun

import (
	"bytes"
	"context"
	"os/exec"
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
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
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
