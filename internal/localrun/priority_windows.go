package localrun

import (
	"os/exec"
	"syscall"
)

// belowNormalPriorityClass is BELOW_NORMAL_PRIORITY_CLASS.
const belowNormalPriorityClass = 0x00004000

// startLow starts cmd in the below-normal priority class. The processes it
// starts get that class too: Windows gives a child the below-normal (or
// idle) class of its parent unless it asks for another.
func startLow(cmd *exec.Cmd) error {
	lowerClass(cmd)
	return cmd.Start()
}

// lowerClass makes cmd start in the below-normal priority class.
func lowerClass(cmd *exec.Cmd) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.CreationFlags |= belowNormalPriorityClass
}
