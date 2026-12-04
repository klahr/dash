package runner

import (
	"bytes"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/klahr/dash/internal/localrun"
	"github.com/klahr/dash/internal/model"
)

type nopPub struct{}

func (nopPub) Publish(model.Event) {}

// outputWait is how long readUntil and readSize wait for output. It is long
// on purpose: under a full test run on a loaded Windows machine, bash on a
// new ConPTY can take well over 10s to show its first prompt (the console
// host's start-up sequences come first). Waiting longer costs nothing when
// the output comes.
const outputWait = time.Minute

func readUntil(t *testing.T, s *Session, want string) string {
	t.Helper()
	var buf bytes.Buffer
	buf.Write(s.Scrollback)
	deadline := time.After(outputWait)
	for !strings.Contains(buf.String(), want) {
		select {
		case b, ok := <-s.Output:
			if !ok {
				t.Fatalf("output closed before %q; got %q", want, buf.String())
			}
			buf.Write(b)
		case <-deadline:
			t.Fatalf("timeout waiting for %q; got %q", want, buf.String())
		}
	}
	return buf.String()
}

// readSize reads new output until "stty size" shows the size before or
// after the resize ("rows cols") and returns it.
func readSize(t *testing.T, s *Session) string {
	t.Helper()
	var buf bytes.Buffer
	deadline := time.After(outputWait)
	for {
		for _, size := range []string{"30 100", "24 80"} {
			if strings.Contains(buf.String(), size) {
				return size
			}
		}
		select {
		case b, ok := <-s.Output:
			if !ok {
				t.Fatalf("output closed before a size; got %q", buf.String())
			}
			buf.Write(b)
		case <-deadline:
			t.Fatalf("timeout waiting for a size; got %q", buf.String())
		}
	}
}

// stopAndWait stops process id, if it still runs, and waits until it has
// ended (Manager.Stop kills it after a grace period at the latest).
func stopAndWait(t *testing.T, m *Manager, id string) {
	t.Helper()
	if err := m.Stop(id); err != nil {
		t.Errorf("Stop: %v", err)
		return
	}
	deadline := time.Now().Add(outputWait)
	for time.Now().Before(deadline) {
		if got, _ := m.Get(id); !got.Running {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Errorf("process %s still running %v after Stop", id, outputWait)
}

// TestPTYEchoResizeStop runs on every system, Windows (ConPTY) included.
func TestPTYEchoResizeStop(t *testing.T) {
	t.Parallel()
	if _, err := exec.LookPath(localrun.Bash()); err != nil {
		t.Skip("no bash")
	}

	m := NewManager(nopPub{})
	p, err := m.StartPTY("proj", t.TempDir(), "bash --norc --noprofile", 80, 24)
	if err != nil {
		t.Fatal(err)
	}
	// Registered after t.TempDir, so it runs before TempDir's cleanup: if the
	// test fails before its own Stop, the shell must not still hold its
	// directory (Windows can't remove a directory a process is in).
	t.Cleanup(func() { stopAndWait(t, m, p.ID) })
	s, err := m.Attach(p.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Detach()

	// The sum shows only in the output, not in the echoed input.
	if err := s.Write([]byte("echo h$((1-1))i\r")); err != nil {
		t.Fatal(err)
	}
	readUntil(t, s, "h0i")
	if err := s.Resize(100, 30); err != nil {
		t.Fatal(err)
	}
	// The shell may still see the old size for a moment after Resize: ConPTY
	// passes a resize on to the console host in the background, and bash's
	// readline can undo a resize that lands while it prompts (it writes back
	// the size it just read), which Resize then applies again shortly after.
	// So ask again, without resizing again, until the shell sees it.
	for try := 1; ; try++ {
		if err := s.Write([]byte("stty size\r")); err != nil {
			t.Fatal(err)
		}
		size := readSize(t, s)
		if size == "30 100" {
			break
		}
		if try == 10 {
			t.Fatalf("stty size still %q after Resize(100, 30)", size)
		}
		time.Sleep(100 * time.Millisecond)
	}

	if err := m.Stop(p.ID); err != nil {
		t.Fatal(err)
	}
	deadline := time.After(10 * time.Second)
	for open := true; open; {
		select {
		case _, open = <-s.Output:
		case <-deadline:
			t.Fatal("output still open after Stop")
		}
	}
	for range 100 {
		if got, _ := m.Get(p.ID); !got.Running {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("still running after Stop")
}
