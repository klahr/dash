package localrun

import (
	"os/exec"
	"time"
)

// ReapGrace is how long what a finished command left running in its process
// group gets between SIGTERM and SIGKILL (see ReapGroup).
const ReapGrace = 5 * time.Second

// Start starts cmd, set up with Group, and puts it in its group: on Windows,
// a job object, which everything it starts joins too (see startedGroup). Use
// it instead of cmd.Start for a command run with Group: with cmd.Start,
// cancelling it on Windows only finds what it started by their parent pids.
func Start(cmd *exec.Cmd) error {
	startingGroup(cmd)
	if err := startCmd(cmd); err != nil {
		return err
	}
	startedGroup(cmd)
	return nil
}

// Run is cmd.Run with Start: it starts cmd and waits for it.
func Run(cmd *exec.Cmd) error {
	if err := Start(cmd); err != nil {
		return err
	}
	return cmd.Wait()
}

// Reap ends what a command run with Group left running in its process group,
// once it has exited and been waited for (see ReapGroup). Call it after
// cmd.Wait (or Run) returns, however it ended; a command that never started
// is fine.
func Reap(cmd *exec.Cmd) {
	if cmd == nil {
		return
	}
	reapGroup(cmd)
}
