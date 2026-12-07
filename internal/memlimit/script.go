package memlimit

import (
	"context"
	"os/exec"
	"syscall"
	"time"

	"github.com/klahr/dash/internal/localrun"
)

// ScriptOpts is a bash script for Script to run.
type ScriptOpts struct {
	What   string   // what localrun.Check logs if the hub refuses it ("deploy: …")
	Dir    string   // where it runs
	Script string   // run with bash -lc
	Env    []string // its environment (nil: this process's)
	// Signal and Grace stop it when ctx ends: Signal to its process group,
	// then SIGKILL after Grace (localrun.Group).
	Signal syscall.Signal
	Grace  time.Duration
	// MemGroup names the cgroup it runs in with the runner's memory limit
	// (New): a script that eats the RAM is killed, not the runner.
	MemGroup string
	// LowPriority starts it, and what it starts, at low CPU priority
	// (localrun.LowPriority): a test run leaves the CPU to the desktop.
	LowPriority bool
}

// Script makes the command running o.Script with bash in its own process
// group and memory cgroup, not started: set its output, then localrun.Start
// (and Wait) or localrun.Run it. Call finish with what Wait or Run returned, however it
// ended (also when it didn't start): it ends what the script left running
// (localrun.Reap), removes the cgroup and gives the exit code. finish's
// error is Reason when the kernel killed the script for using too much
// memory, or Wait's error when the script couldn't run (see
// localrun.ExitStatus); a non-zero exit is no error. Script's own error is
// the hub's refusal (localrun.Check).
func Script(ctx context.Context, o ScriptOpts) (cmd *exec.Cmd, finish func(werr error) (int, error), err error) {
	if err := localrun.Check(o.What); err != nil {
		return nil, nil, err
	}
	cmd = exec.CommandContext(ctx, localrun.Bash(), "-lc", o.Script)
	cmd.Dir, cmd.Env = o.Dir, o.Env
	localrun.Group(cmd, o.Signal, o.Grace)
	mem := New(o.MemGroup)
	mem.Contain(cmd) // after Group, which sets SysProcAttr
	if o.LowPriority {
		localrun.LowPriority(cmd)
	}
	finish = func(werr error) (int, error) {
		localrun.Reap(cmd) // a server it started with & (and forgot) goes too
		defer mem.Close()
		if err := mem.Err(); err != nil {
			return -1, err
		}
		code, ok := localrun.ExitStatus(werr)
		if !ok {
			return code, werr
		}
		return code, nil
	}
	return cmd, finish, nil
}
