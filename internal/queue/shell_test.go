package queue

import (
	"context"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

// A line over maxShellLine is skipped, with a note, and the output after it
// still reaches emit and the tail.
func TestRunShellKeepsOutputAfterLongLine(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("needs bash")
	}
	t.Parallel()
	cmd := "echo before; head -c 9000000 /dev/zero | tr '\\0' x; echo; echo after"
	var emitted []string
	exit, tail, err := runShell(context.Background(), t.TempDir(), cmd, time.Minute, nil, func(l string) { emitted = append(emitted, l) })
	if err != nil || exit != 0 {
		t.Fatalf("runShell: %d %v", exit, err)
	}
	got := strings.Join(emitted, "|")
	if !strings.Contains(got, "before|after|") || !strings.Contains(got, "skipped 1 output line") {
		t.Fatalf("emitted %q", got)
	}
	if !strings.Contains(tail, "after") || !strings.Contains(tail, "skipped 1 output line") {
		t.Fatalf("tail %q", tail)
	}
}

// A command that reaches its time limit gets SIGQUIT first, so a hung Go
// test prints its stacks into the log; one that is cancelled is killed
// without it.
func TestRunShellQuitsAtTheTimeLimit(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no SIGQUIT on Windows")
	}
	t.Parallel()
	cmd := "trap 'echo got SIGQUIT; exit 3' QUIT; echo started; while :; do sleep 0.1; done"

	// The deadline passes once the trap is set: bash ignores a SIGQUIT that
	// comes before it, and `bash -l` can take longer than any fixed time
	// limit to get there on a loaded machine.
	deadline := newExpiringCtx()
	_, tail, err := runShell(deadline, t.TempDir(), cmd, time.Minute, nil, func(l string) {
		if l == "started" {
			deadline.expire()
		}
	})
	if err == nil || !strings.HasPrefix(err.Error(), "timed out after ") {
		t.Fatalf("err %v; want a time-out", err)
	}
	if !strings.Contains(tail, "got SIGQUIT") {
		t.Fatalf("tail %q; want the command's SIGQUIT handler to have run", tail)
	}

	ctx, cancel := context.WithCancel(context.Background())
	started := make(chan struct{})
	go func() {
		<-started
		cancel()
	}()
	var once bool
	_, tail, err = runShell(ctx, t.TempDir(), cmd, time.Minute, nil, func(l string) {
		if l == "started" && !once {
			once = true
			close(started)
		}
	})
	if err == nil || strings.Contains(tail, "got SIGQUIT") {
		t.Fatalf("cancelled: err %v, tail %q; want it killed without SIGQUIT", err, tail)
	}
}

// expiringCtx is a context that reaches its deadline when expire is called,
// as one from context.WithTimeout does when its time is up.
type expiringCtx struct {
	context.Context
	done chan struct{}
	once sync.Once
}

func newExpiringCtx() *expiringCtx {
	return &expiringCtx{Context: context.Background(), done: make(chan struct{})}
}

func (c *expiringCtx) expire() { c.once.Do(func() { close(c.done) }) }

func (c *expiringCtx) Done() <-chan struct{} { return c.done }

func (c *expiringCtx) Err() error {
	select {
	case <-c.done:
		return context.DeadlineExceeded
	default:
		return nil
	}
}
