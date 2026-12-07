package localrun

import (
	"context"
	"os/exec"
	"syscall"
	"time"
)

// createNewProcessGroup is CREATE_NEW_PROCESS_GROUP: the child doesn't get
// the Ctrl+C meant for the runner's console.
const createNewProcessGroup = 0x00000200

// Group runs cmd in its own process group and job object, so cancelling it
// (its context ending) ends everything it started, not just the direct child.
// Windows has no signals to send, so sig is ignored and the whole job is
// killed, and its tree as KillTree finds it. wait bounds how long Wait then
// waits for output pipes a leftover grandchild may still hold (see
// exec.Cmd.WaitDelay). Start it with Start (or Run), which puts it in the
// job, and Reap it after cmd.Wait, which ends what is left of the job.
func Group(cmd *exec.Cmd, _ syscall.Signal, wait time.Duration) {
	g := &jobGroup{}
	groups.Store(cmd, g)
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: createNewProcessGroup}
	cmd.Cancel = func() error {
		g.kill()
		return KillTree(cmd.Process.Pid)
	}
	cmd.WaitDelay = wait
}

// ReapGroup does nothing on Windows: once the main process has exited, its
// tree can't be found safely by its pid any more (KillTree follows parent
// pids, and the pid may already belong to something else). Reap ends a
// finished command's leftovers with its job object instead.
func ReapGroup(int, time.Duration) {}

// Detach starts cmd in a process group of its own, so it outlives the
// request (or console) that started it. Call it before cmd.Start.
func Detach(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: createNewProcessGroup}
}

// QuitOnDeadline does nothing on Windows, which has no SIGQUIT: a command
// that reaches its time limit is killed with its tree, as Group sets up.
func QuitOnDeadline(context.Context, *exec.Cmd) {}
