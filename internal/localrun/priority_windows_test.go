package localrun

import (
	"context"
	"os/exec"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

// A command started at low priority, in its group and job, is in the
// below-normal priority class, and cancelling it still kills its group.
func TestLowPriorityWindows(t *testing.T) {
	// Group sets cmd.Cancel, which exec allows only on a CommandContext.
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cmd := exec.CommandContext(ctx, "cmd", "/c", "ping -n 30 127.0.0.1 >NUL")
	Group(cmd, syscall.SIGKILL, 5*time.Second)
	LowPriority(cmd)
	if err := Start(cmd); err != nil {
		t.Fatal(err)
	}
	defer Reap(cmd)
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(cmd.Process.Pid))
	if err != nil {
		t.Fatal(err)
	}
	class, err := windows.GetPriorityClass(h)
	_ = windows.CloseHandle(h)
	if err != nil {
		t.Fatal(err)
	}
	if class != windows.BELOW_NORMAL_PRIORITY_CLASS {
		t.Errorf("priority class = %#x, want BELOW_NORMAL_PRIORITY_CLASS", class)
	}
	if cmd.SysProcAttr.CreationFlags&createNewProcessGroup == 0 {
		t.Error("LowPriority dropped Group's CREATE_NEW_PROCESS_GROUP")
	}
	cancel()
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("Wait didn't return after the cancel: the group wasn't killed")
	}
}
