package runner

import "github.com/klahr/dash/internal/localrun"

// terminateGroup ends the process tree under pid. Windows has no SIGTERM
// for console programs without a console of their own, so it is killed.
func terminateGroup(pid int) error {
	_ = localrun.KillTree(pid) // already gone is fine, as with ESRCH
	return nil
}

// killGroup ends the process tree under pid, if it is still there.
func killGroup(pid int) { _ = localrun.KillTree(pid) }

// hangUpGroup does nothing: there is no SIGHUP, and Stop kills the tree.
func hangUpGroup(int) {}
