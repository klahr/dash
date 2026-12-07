package localrun

import (
	"os/exec"
	"runtime"

	"golang.org/x/sys/unix"
)

// ioprioLow is the lowest best-effort I/O priority (class 2, level 7), as
// `ionice -c2 -n7` sets it: the command's reads and writes wait for the
// desktop's, but aren't starved like the idle class's.
const ioprioLow = 2<<13 | 7

// startLow starts cmd at niceness LowNice and the lowest best-effort I/O
// priority. On Linux both belong to a thread and a process inherits them
// from the thread that forked it, so cmd is started from a thread of its
// own that is set to them first: cmd has them from its first instruction,
// before it can start anything, and no binary (nice, ionice) is needed.
// That thread is never given back to the Go runtime (it stays locked to the
// goroutine, which ends: the thread ends with it, or, if it is the main
// thread, Go parks it for good), so nothing else of Dash runs at its
// priority.
func startLow(cmd *exec.Cmd) error {
	errc := make(chan error, 1)
	go func() {
		runtime.LockOSThread() // never unlocked: the thread ends with this goroutine
		lowerThread(unix.Gettid())
		errc <- cmd.Start()
	}()
	return <-errc
}

// lowerThread sets thread tid to niceness LowNice and the lowest best-effort
// I/O priority, unless it is lower already. A failure leaves it as it is:
// the command then runs at normal priority, as it did before.
func lowerThread(tid int) {
	// The raw getpriority returns 20 - niceness.
	if p, err := unix.Getpriority(unix.PRIO_PROCESS, tid); err == nil && 20-p < LowNice {
		_ = unix.Setpriority(unix.PRIO_PROCESS, tid, LowNice)
	}
	const whoProcess = 1 // IOPRIO_WHO_PROCESS: a thread, by its id
	_, _, _ = unix.Syscall(unix.SYS_IOPRIO_SET, whoProcess, uintptr(tid), ioprioLow)
}
