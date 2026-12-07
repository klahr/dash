package localrun

import (
	"bufio"
	"context"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// niceOf is process pid's niceness.
func niceOf(t *testing.T, pid int) int {
	t.Helper()
	p, err := unix.Getpriority(unix.PRIO_PROCESS, pid)
	if err != nil {
		t.Fatalf("getpriority %d: %v", pid, err)
	}
	return 20 - p // the raw syscall's value
}

// ioprioOf is process pid's I/O priority, as ioprio_get gives it.
func ioprioOf(t *testing.T, pid int) int {
	t.Helper()
	const whoProcess = 1
	r, _, errno := unix.Syscall(unix.SYS_IOPRIO_GET, whoProcess, uintptr(pid), 0)
	if errno != 0 {
		t.Fatalf("ioprio_get %d: %v", pid, errno)
	}
	return int(r)
}

// normalNice is the niceness of a command started at normal priority:
// Dash's own. (The process's own reads its main thread, which a low start
// may have used: Go parks a locked main thread instead of ending it.)
func normalNice(t *testing.T) int {
	t.Helper()
	n := exec.Command("sleep", "5")
	if err := Start(n); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = n.Process.Kill(); _ = n.Wait() }()
	return niceOf(t, n.Process.Pid)
}

// A command started at low priority has niceness LowNice and the lowest
// best-effort I/O priority, and so does what it starts (a test run's
// Chromes); cancelling it still kills its process group; and a command
// started normally afterwards has Dash's own priority: the thread that
// started the low one didn't go back to the Go runtime.
func TestLowPriorityLinux(t *testing.T) {
	own := normalNice(t)
	wantNice := max(own, LowNice)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cmd := exec.CommandContext(ctx, "sh", "-c", "sleep 30 & echo $!; wait")
	Group(cmd, syscall.SIGKILL, 5*time.Second)
	LowPriority(cmd)
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := Start(cmd); err != nil {
		t.Fatal(err)
	}
	line, err := bufio.NewReader(out).ReadString('\n')
	if err != nil {
		t.Fatalf("read the sleep's pid: %v", err)
	}
	child, err := strconv.Atoi(strings.TrimSpace(line))
	if err != nil {
		t.Fatalf("sleep's pid %q: %v", line, err)
	}
	for _, pid := range []int{cmd.Process.Pid, child} {
		if n := niceOf(t, pid); n != wantNice {
			t.Errorf("niceness of %d = %d, want %d", pid, n, wantNice)
		}
		if p := ioprioOf(t, pid); p != ioprioLow {
			t.Errorf("I/O priority of %d = %#x, want %#x (best-effort, level 7)", pid, p, ioprioLow)
		}
	}

	cancel()
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Wait didn't return after the cancel: the group wasn't killed")
	}
	Reap(cmd)
	if err := syscall.Kill(child, 0); err == nil {
		// The kill reaches the sleep at once; give the kernel a moment.
		deadline := time.Now().Add(2 * time.Second)
		for syscall.Kill(child, 0) == nil && time.Now().Before(deadline) {
			time.Sleep(20 * time.Millisecond)
		}
		if syscall.Kill(child, 0) == nil {
			t.Errorf("the sleep (%d) outlived the cancel", child)
		}
	}

	// Several normal starts, so one would likely land on a thread a low
	// start left behind, if it had.
	for range 20 {
		if got := normalNice(t); got != own {
			t.Fatalf("a command started normally has niceness %d, want Dash's own %d", got, own)
		}
	}
}

// With low priority off, a marked command starts at Dash's own priority.
func TestLowPriorityOffLinux(t *testing.T) {
	own := normalNice(t)
	SetLowPriority(false)
	defer SetLowPriority(true)
	cmd := exec.Command("sleep", "5")
	LowPriority(cmd)
	if err := Start(cmd); err != nil {
		t.Fatal(err)
	}
	got := niceOf(t, cmd.Process.Pid)
	_ = cmd.Process.Kill()
	_ = cmd.Wait()
	if got != own {
		t.Errorf("niceness = %d, want Dash's own %d", got, own)
	}
}
