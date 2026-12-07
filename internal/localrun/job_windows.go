package localrun

import (
	"os/exec"
	"sync"

	"golang.org/x/sys/windows"
)

// A command run with Group is put in a job object of its own as it starts
// (Start), and every process it starts joins the job. Its tree can't always
// be found by parent pids: Git for Windows' bash runs `sleep 30 &` as a forked
// bash that starts sleep.exe and exits, so sleep's parent pid names a process
// that no longer exists, and KillTree can't tell it is the command's.

// groups are the jobs of the commands set up with Group, until Reap.
var groups sync.Map // *exec.Cmd → *jobGroup

// jobGroup is a command's job object.
type jobGroup struct {
	mu     sync.Mutex
	job    windows.Handle // 0 until the command is in it
	killed bool           // cancelled: kill the job as soon as there is one
	closed bool
}

// startedGroup puts cmd, just started, in its job, if Group set one up. A
// process can start others before it joins (it is already running), but
// nothing Dash starts does so that soon; Cancel still kills what KillTree
// finds, too.
func startedGroup(cmd *exec.Cmd) {
	v, ok := groups.Load(cmd)
	if !ok || cmd.Process == nil {
		return
	}
	job, err := newJob(cmd.Process.Pid)
	if err != nil {
		return // KillTree alone, as before
	}
	g := v.(*jobGroup)
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.closed {
		_ = windows.TerminateJobObject(job, 1)
		_ = windows.CloseHandle(job)
		return
	}
	g.job = job
	if g.killed {
		_ = windows.TerminateJobObject(job, 1)
	}
}

// newJob makes a job object and puts the process pid in it. Its processes
// can't leave it: Cygwin (Git for Windows' bash) starts every process with
// CREATE_BREAKAWAY_FROM_JOB when a job allows that, so with
// JOB_OBJECT_LIMIT_BREAKAWAY_OK nothing a bash script started would stay in.
func newJob(pid int) (windows.Handle, error) {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return 0, err
	}
	p, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, uint32(pid))
	if err != nil {
		_ = windows.CloseHandle(job)
		return 0, err
	}
	defer windows.CloseHandle(p)
	if err := windows.AssignProcessToJobObject(job, p); err != nil {
		_ = windows.CloseHandle(job)
		return 0, err
	}
	return job, nil
}

// kill ends every process in the job (Cancel).
func (g *jobGroup) kill() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.killed = true
	if g.job != 0 {
		_ = windows.TerminateJobObject(g.job, 1)
	}
}

// reapGroup ends what is left of cmd's job, once cmd has exited, and lets
// go of it.
func reapGroup(cmd *exec.Cmd) {
	v, ok := groups.LoadAndDelete(cmd)
	if !ok {
		return
	}
	g := v.(*jobGroup)
	g.mu.Lock()
	defer g.mu.Unlock()
	g.closed = true
	if g.job != 0 {
		_ = windows.TerminateJobObject(g.job, 1)
		_ = windows.CloseHandle(g.job)
		g.job = 0
	}
}
