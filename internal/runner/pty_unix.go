//go:build !windows

package runner

import (
	"errors"
	"os"
	"os/exec"
	"sync"
	"time"

	"github.com/creack/pty"
	"golang.org/x/sys/unix"
)

// resizeRecheck is how long after a resize the terminal's size is checked
// again, and resizeRetries how many times a lost resize is applied again.
//
// Readline (bash's line editor) reads the window size and writes it straight
// back each time it prompts. A resize that lands between that read and write
// is undone: the terminal goes back to the old size, and the shell gets a
// SIGWINCH for it. So a resize is checked once more after a moment and
// applied again if it was lost.
const (
	resizeRecheck = 100 * time.Millisecond
	resizeRetries = 3
)

// unixTerminal is a process on a pseudo-terminal from pty.Start, which uses
// Setsid: that already makes the child a process-group leader, so Setpgid
// must not be set as well (the kernel rejects the combination).
type unixTerminal struct {
	*os.File
	cmd *exec.Cmd

	mu      sync.Mutex
	want    unix.Winsize // the size last asked for by Resize
	recheck *time.Timer  // runs reapply
	retries int          // times reapply has set want again since Resize
}

func startTerminal(cmd *exec.Cmd, cols, rows uint16) (terminal, error) {
	tty, err := pty.StartWithSize(cmd, &pty.Winsize{Cols: cols, Rows: rows})
	if errors.Is(err, pty.ErrUnsupported) {
		return nil, ErrNoTerminals
	}
	if err != nil {
		return nil, err
	}
	return &unixTerminal{File: tty, cmd: cmd}, nil
}

func (t *unixTerminal) Resize(cols, rows uint16) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.want = unix.Winsize{Col: cols, Row: rows}
	if err := t.setsize(); err != nil {
		return err
	}
	t.retries = 0
	if t.recheck == nil {
		t.recheck = time.AfterFunc(resizeRecheck, t.reapply)
	} else {
		t.recheck.Reset(resizeRecheck)
	}
	return nil
}

// reapply sets the size Resize asked for again if something put the old one
// back (see resizeRecheck).
func (t *unixTerminal) reapply() {
	t.mu.Lock()
	defer t.mu.Unlock()
	var ws *unix.Winsize
	err := t.control(func(fd int) (err error) {
		ws, err = unix.IoctlGetWinsize(fd, unix.TIOCGWINSZ)
		return err
	})
	if err != nil || ws.Col == t.want.Col && ws.Row == t.want.Row {
		return // closed, or the size held
	}
	if t.setsize() == nil && t.retries < resizeRetries {
		t.retries++
		t.recheck.Reset(resizeRecheck)
	}
}

func (t *unixTerminal) setsize() error {
	return t.control(func(fd int) error { return unix.IoctlSetWinsize(fd, unix.TIOCSWINSZ, &t.want) })
}

// control runs f on the terminal's descriptor while holding it open, so a
// Close at the same time can't let the number go to another file first
// (pty.Setsize uses File.Fd, which doesn't hold it).
func (t *unixTerminal) control(f func(fd int) error) error {
	rc, err := t.File.SyscallConn()
	if err != nil {
		return err
	}
	var ferr error
	if err := rc.Control(func(fd uintptr) { ferr = f(int(fd)) }); err != nil {
		return err
	}
	return ferr
}

func (t *unixTerminal) Close() error {
	t.mu.Lock()
	if t.recheck != nil {
		t.recheck.Stop()
	}
	t.mu.Unlock()
	return t.File.Close()
}

func (t *unixTerminal) Pid() int    { return t.cmd.Process.Pid }
func (t *unixTerminal) Wait() error { return t.cmd.Wait() }
