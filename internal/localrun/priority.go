package localrun

import (
	"os/exec"
	"strconv"
	"sync"
	"sync/atomic"
)

// LowNice is the niceness of a command started at low priority on Linux and
// macOS: the desktop (at 0) gets the CPU first, the command what is left.
const LowNice = 10

// PriorityEnv is the variable that sets a runner's -low-priority.
const PriorityEnv = "DASH_LOW_PRIORITY"

// lowOff is set while commands marked with LowPriority start at normal
// priority (SetLowPriority(false)); low priority is on by default.
var lowOff atomic.Bool

// SetLowPriority sets whether commands marked with LowPriority start at
// low priority (on by default). A runner sets it from -low-priority.
func SetLowPriority(on bool) { lowOff.Store(!on) }

// LowPriorityOn says whether commands marked with LowPriority start at low
// priority.
func LowPriorityOn() bool { return !lowOff.Load() }

// low are the commands LowPriority marked, until Start starts them.
var low sync.Map // *exec.Cmd → struct{}

// LowPriority makes cmd, and everything it starts, run at low CPU priority
// when Start starts it, so a test run's go test, builds and headless
// Chromes leave the CPU to the desktop: on Linux at niceness LowNice and
// the lowest best-effort I/O priority, on macOS at niceness LowNice, on
// Windows in the below-normal priority class. Killing it (Group) works as
// before. It does nothing while SetLowPriority(false) is in effect. Start
// cmd with Start (or Run), not cmd.Start.
func LowPriority(cmd *exec.Cmd) {
	if cmd != nil && LowPriorityOn() {
		low.Store(cmd, struct{}{})
	}
}

// startCmd is cmd.Start, at low priority if LowPriority marked it.
func startCmd(cmd *exec.Cmd) error {
	if _, ok := low.LoadAndDelete(cmd); ok {
		return startLow(cmd)
	}
	return cmd.Start()
}

// wrapNice makes cmd run its command under nice (at path), at niceness
// LowNice: `nice -n 10 <cmd.Path> <args…>`. The process is still cmd's own
// (nice execs the command), so its pid and process group stay the same.
func wrapNice(cmd *exec.Cmd, nice string) {
	args := append([]string{nice, "-n", strconv.Itoa(LowNice), cmd.Path}, cmd.Args[1:]...)
	cmd.Path, cmd.Args = nice, args
}
