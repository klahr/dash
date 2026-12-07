//go:build unix && !linux

package localrun

import (
	"os/exec"
	"syscall"
)

// startLow starts cmd at niceness LowNice: under nice, which every macOS
// and BSD has, so it has it before it can start anything. Without nice it
// is set on cmd's process group just after it started.
func startLow(cmd *exec.Cmd) error {
	if cmd.Err == nil && cmd.Path != "" {
		if nice, err := exec.LookPath("nice"); err == nil {
			wrapNice(cmd, nice)
			return cmd.Start()
		}
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	_ = syscall.Setpriority(syscall.PRIO_PROCESS, cmd.Process.Pid, LowNice)
	return nil
}
