//go:build !windows

package runner

import (
	"bytes"
	"os"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/klahr/dash/internal/memlimit"
	"github.com/klahr/dash/internal/model"
)

func TestPTYRoundTripAndStop(t *testing.T) {
	t.Parallel()

	m := NewManager(nopPub{})
	p, err := m.StartPTY("proj", t.TempDir(), "bash --norc --noprofile", 80, 24)
	if err != nil {
		t.Fatal(err)
	}
	s, err := m.Attach(p.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Detach()

	if err := s.Write([]byte("echo dash-$((40+2))\n")); err != nil {
		t.Fatal(err)
	}
	readUntil(t, s, "dash-42")

	// A child in the background must die with the group.
	if err := s.Write([]byte("sleep 300 &\n")); err != nil {
		t.Fatal(err)
	}
	time.Sleep(200 * time.Millisecond)

	if err := m.Stop(p.ID); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(6 * time.Second)
	for time.Now().Before(deadline) {
		if syscall.Kill(-p.PID, 0) == syscall.ESRCH {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatal("process group still alive after Stop")
}

func TestTaskExitCode(t *testing.T) {
	t.Parallel()

	m := NewManager(nopPub{})
	p, err := m.StartTask("proj", t.TempDir(), "echo out; exit 3")
	if err != nil {
		t.Fatal(err)
	}
	s, err := m.Attach(p.ID)
	if err != nil {
		t.Fatal(err)
	}
	readUntil(t, s, "out")
	for range s.Output {
	}
	time.Sleep(50 * time.Millisecond)
	got := m.List("proj")[0]
	if got.Running || got.ExitCode == nil || *got.ExitCode != 3 {
		t.Fatalf("want exited with 3, got %+v", got)
	}
}

// A task that starts something in the background and then exits normally
// doesn't leave it running.
func TestTaskLeftoversEndWithIt(t *testing.T) {
	t.Parallel()

	m := NewManager(nopPub{})
	p, err := m.StartTask("proj", t.TempDir(), "sleep 300 & echo leftover=$!")
	if err != nil {
		t.Fatal(err)
	}
	s, err := m.Attach(p.ID)
	if err != nil {
		t.Fatal(err)
	}
	out := readUntil(t, s, "\n")
	for range s.Output {
	}
	_, rest, _ := strings.Cut(out, "leftover=")
	pid, err := strconv.Atoi(strings.TrimSpace(rest))
	if err != nil {
		t.Fatalf("no pid in %q", out)
	}
	t.Cleanup(func() { _ = syscall.Kill(pid, syscall.SIGKILL) })
	if got, _ := m.Get(p.ID); got.Running || got.ExitCode == nil || *got.ExitCode != 0 {
		t.Fatalf("want exited with 0, got %+v", got)
	}
	// SIGTERM usually ends sleep at once, but it can miss (it lands while
	// bash's forked child hasn't exec'd sleep yet, or a busy machine is slow
	// to reap the orphan): the SIGKILL after leftoverGrace is the guarantee,
	// so wait past it.
	deadline := time.Now().Add(leftoverGrace + 5*time.Second)
	for time.Now().Before(deadline) {
		if gone(pid) {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("background sleep (pid %d) still running after its task ended", pid)
}

// gone reports whether pid has ended: no such process, or a zombie its new
// parent hasn't reaped yet (in a container without an init, never).
func gone(pid int) bool {
	if syscall.Kill(pid, 0) == syscall.ESRCH {
		return true
	}
	b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return false
	}
	i := strings.LastIndex(string(b), ") ") // the name may hold spaces and parentheses
	return i >= 0 && strings.HasPrefix(string(b)[i+2:], "Z")
}

func TestKeepRestoresLastRuns(t *testing.T) {
	t.Parallel()

	path := t.TempDir() + "/processes.json"
	dir := t.TempDir()
	m := NewManager(nopPub{})
	if err := m.Keep(path); err != nil {
		t.Fatal(err)
	}
	pass, _ := m.StartTask("proj", dir, "echo ok")
	fail, _ := m.StartTask("proj", dir, "exit 3")
	srv, _ := m.StartWeb("proj", dir, "sleep 30")
	for _, id := range []string{pass.ID, fail.ID} {
		s, err := m.Attach(id)
		if err != nil {
			t.Fatal(err)
		}
		for range s.Output {
		}
	}
	time.Sleep(50 * time.Millisecond) // wait() saves after closing subscribers
	m.StopAll()

	r := NewManager(nopPub{})
	if err := r.Keep(path); err != nil {
		t.Fatal(err)
	}
	got := map[string]model.Process{}
	for _, p := range r.List("proj") {
		got[p.ID] = p
	}
	if p := got[pass.ID]; p.Running || p.ExitCode == nil || *p.ExitCode != 0 {
		t.Fatalf("passed task restored as %+v", p)
	}
	if p := got[fail.ID]; p.ExitCode == nil || *p.ExitCode != 3 {
		t.Fatalf("failed task restored as %+v", p)
	}
	if p, ok := got[srv.ID]; !ok || p.Running || p.ExitCode != nil {
		t.Fatalf("interrupted server restored as %+v", p)
	}
	s, err := r.Attach(pass.ID)
	if err != nil || !strings.Contains(string(s.Scrollback), "ok") {
		t.Fatalf("scrollback not restored: %v %q", err, s.Scrollback)
	}
	if err := r.Stop(srv.ID); err != nil {
		t.Fatal(err)
	}
}

func TestExitedRunsAreForgotten(t *testing.T) {
	t.Parallel()

	m := NewManager(nopPub{})
	dir := t.TempDir()
	finish := func(command string) model.Process {
		t.Helper()
		p, err := m.StartTask("proj", dir, command)
		if err != nil {
			t.Fatal(err)
		}
		s, err := m.Attach(p.ID)
		if err != nil {
			t.Fatal(err)
		}
		for range s.Output {
		}
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			if got, err := m.Get(p.ID); err != nil || !got.Running {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		time.Sleep(50 * time.Millisecond) // wait() prunes after closing subscribers
		return p
	}
	first := finish("echo one")
	other := finish("echo other")
	second := finish("echo one")
	if _, err := m.Get(first.ID); err != ErrNotFound {
		t.Fatalf("older run of the same command kept: %v", err)
	}
	for _, p := range []model.Process{other, second} {
		if _, err := m.Get(p.ID); err != nil {
			t.Fatalf("latest run %q forgotten: %v", p.Command, err)
		}
	}
	if n := len(m.List("proj")); n != 2 {
		t.Fatalf("want 2 processes, got %d", n)
	}
}

// Of the project's shells the one that ended last is kept, also when a newer
// one ended before it: its last screen is the one shown. Other runs keep the
// newest, whichever ended last.
func TestTheShellThatEndedLastIsKept(t *testing.T) {
	t.Parallel()

	now := time.Now()
	for _, c := range []struct {
		name string
		info model.Process
		kept string
	}{
		{"shell", model.Process{Kind: model.ProcPTY, Main: true}, "older"},
		{"test run", model.Process{Kind: model.ProcTask, Main: true, Preset: "test"}, "newer"},
		{"task's terminal", model.Process{Kind: model.ProcPTY, TodoID: "t1"}, "newer"},
	} {
		m := NewManager(nopPub{})
		add := func(id string, started, ended time.Time) {
			info := c.info
			info.ID, info.StartedAt = id, started
			m.procs[id] = &proc{info: info, ended: ended}
		}
		add("older", now.Add(-time.Hour), now)
		add("newer", now.Add(-time.Minute), now.Add(-time.Second))
		m.prune()
		if l := m.List(""); len(m.procs) != 1 || m.procs[c.kept] == nil {
			t.Errorf("%s: want only the %s one kept, got %v", c.name, c.kept, l)
		}
	}
}

// A task the kernel killed for using too much memory says so at the end of
// its output. Not parallel: FakeOOM is for every process started meanwhile.
func TestTaskKilledForMemory(t *testing.T) {
	defer memlimit.FakeOOM(1 << 30)()
	m := NewManager(nopPub{})
	p, err := m.StartTask("proj", t.TempDir(), "echo out")
	if err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if got, err := m.Get(p.ID); err == nil && !got.Running {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the task didn't end")
		}
	}
	s, err := m.Attach(p.ID)
	if err != nil {
		t.Fatal(err)
	}
	if out := string(s.Scrollback); !strings.Contains(out, "[dash: killed: out of memory") {
		t.Fatalf("output %q", out)
	}
}

func TestAppendScrollbackStaysBounded(t *testing.T) {
	t.Parallel()

	var buf []byte
	chunk := bytes.Repeat([]byte("x"), 32*1024-1)
	for i := 0; i < 100; i++ {
		chunk[len(chunk)-1] = byte('a' + i%26)
		buf = appendScrollback(buf, chunk)
	}
	if len(buf) != scrollbackSize {
		t.Fatalf("len %d, want %d", len(buf), scrollbackSize)
	}
	if cap(buf) > scrollbackSize*3/2 {
		t.Fatalf("cap %d grew past the scrollback", cap(buf))
	}
	if want := byte('a' + 99%26); buf[len(buf)-1] != want {
		t.Fatalf("last byte %q, want %q", buf[len(buf)-1], want)
	}
	big := bytes.Repeat([]byte("y"), scrollbackSize+10)
	if got := appendScrollback(buf, big); len(got) != scrollbackSize || got[0] != 'y' {
		t.Fatalf("oversized chunk: len %d", len(got))
	}
}
