package queue

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strings"
	"syscall"
	"time"

	"github.com/klahr/dash/internal/localrun"
	"github.com/klahr/dash/internal/memlimit"
)

const tailLines = 200

// maxShellLine is the longest output line runShell passes on; a longer one
// is skipped, and a note at the end says how many were.
const maxShellLine = 4 << 20

// quitGrace is how long a command that reached its time limit has, after
// SIGQUIT, to finish writing (a Go test's stack dump) before what is left
// of it is ended (localrun.QuitOnDeadline, localrun.Reap).
const quitGrace = 10 * time.Second

// runShell runs command with bash in dir, in its own process group, streaming
// each output line to emit. env is its environment (nil: this process's,
// with CI=1). It returns the exit code and the last lines of output. err is
// only set when the command could not run, timed out or was killed for
// using more memory than the runner allows.
func runShell(ctx context.Context, dir, command string, timeout time.Duration, env []string, emit func(string)) (exit int, tail string, err error) {
	return runShellGrace(ctx, dir, command, timeout, quitGrace, env, emit)
}

// runShellGrace is runShell with its own grace in place of quitGrace, for a
// test whose command must get to handle SIGQUIT however loaded the machine
// is.
func runShellGrace(ctx context.Context, dir, command string, timeout, grace time.Duration, env []string, emit func(string)) (exit int, tail string, err error) {
	if timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	if env == nil {
		env = localrun.Environ("CI=1")
	}
	// In a cgroup of its own with the runner's memory limit: a test that
	// eats the RAM is killed, not the runner (internal/memlimit). At low
	// priority, so many test runs at once (go test, headless Chromes) don't
	// leave the desktop without CPU (-low-priority).
	cmd, finish, err := memlimit.Script(ctx, memlimit.ScriptOpts{
		What: "shell: " + command, Dir: dir, Script: command, Env: env,
		Signal: syscall.SIGKILL, Grace: grace, MemGroup: "shell",
		LowPriority: true,
	})
	if err != nil {
		return -1, "", err
	}
	// At the time limit, SIGQUIT first: a hung Go test prints its
	// goroutines' stacks, so the log shows which test hung. A cancel (the
	// task stopped) still kills at once.
	localrun.QuitOnDeadline(ctx, cmd)

	pr, pw := io.Pipe()
	cmd.Stdout, cmd.Stderr = pw, pw
	if err := localrun.Start(cmd); err != nil {
		_, _ = finish(err)
		return -1, "", err
	}

	var lines []string
	done := make(chan struct{})
	go func() {
		defer close(done)
		skipped := localrun.PumpLines(pr, maxShellLine, func(l string) {
			emit(l)
			lines = append(lines, l)
			if len(lines) > tailLines {
				lines = lines[len(lines)-tailLines:]
			}
		})
		if skipped > 0 {
			l := fmt.Sprintf("[dash: skipped %d output line(s) over %d MiB]", skipped, maxShellLine>>20)
			emit(l)
			lines = append(lines, l)
		}
	}()
	code, err := finish(cmd.Wait())
	pw.Close()
	<-done

	tail = strings.Join(lines, "\n")
	if ctx.Err() != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return -1, tail, errors.New("timed out after " + timeout.String())
		}
		return -1, tail, ctx.Err()
	}
	return code, tail, err
}

// lowPriority is contain, which puts an agent's command in its task's
// cgroup, followed by localrun.LowPriority: the agent, and the builds and
// tests it runs, start at low CPU priority (-low-priority).
func lowPriority(contain func(*exec.Cmd)) func(*exec.Cmd) {
	return func(cmd *exec.Cmd) {
		contain(cmd)
		localrun.LowPriority(cmd)
	}
}
