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
	"unsafe"

	"golang.org/x/sys/windows"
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

var isProcessInJob = windows.NewLazySystemDLL("kernel32.dll").NewProc("IsProcessInJob")

// Start puts the command in its job before it runs (it starts suspended and is
// resumed once it's in), and a command started with plain cmd.Start isn't left
// suspended.
func TestStartJoinsJobBeforeRunningWindows(t *testing.T) {
	bash := Bash()
	if _, err := exec.LookPath(bash); err != nil {
		t.Skipf("no bash: %v", err)
	}
	cmd := exec.CommandContext(context.Background(), bash, "-c", "echo ran")
	Group(cmd, syscall.SIGKILL, time.Second)
	var out bytes.Buffer
	cmd.Stdout = &out
	if err := Start(cmd); err != nil {
		t.Fatal(err)
	}
	defer Reap(cmd)
	v, _ := groups.Load(cmd)
	g := v.(*jobGroup)
	g.mu.Lock()
	job := g.job
	g.mu.Unlock()
	if job == 0 {
		t.Fatal("Start made no job")
	}
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(cmd.Process.Pid))
	if err == nil { // else it has exited already
		var in int32
		ok, _, err := isProcessInJob.Call(uintptr(h), uintptr(job), uintptr(unsafe.Pointer(&in)))
		if ok == 0 || in == 0 {
			t.Errorf("after Start the process isn't in its job (in=%v, err=%v)", in, err)
		}
		_ = windows.CloseHandle(h)
	}
	if err := cmd.Wait(); err != nil || !bytes.Contains(out.Bytes(), []byte("ran")) {
		t.Fatalf("Wait: %v %q", err, out.String())
	}

	plain := exec.CommandContext(context.Background(), bash, "-c", "echo ran")
	Group(plain, syscall.SIGKILL, time.Second)
	done := make(chan error, 1)
	go func() { done <- plain.Run() }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal("cmd.Run:", err)
		}
	case <-time.After(30 * time.Second):
		_ = plain.Process.Kill()
		t.Fatal("cmd.Run with Group never finished: left suspended")
	}
	Reap(plain)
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
