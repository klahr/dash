package preview

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/klahr/dash/internal/model"
	"github.com/klahr/dash/internal/runner"
	"github.com/klahr/dash/internal/testbin"
)

func terminalProject(command string) model.Project {
	return model.Project{ID: "p1", PreviewKind: model.PreviewTerminal, PreviewCommand: command}
}

// terminalWait is how long readUntil waits. It is long on purpose: macOS
// checks a program the first time it runs, one program at a time for the
// whole machine (about 0.2s each). A full test run starts hundreds of fake
// programs its tests just wrote, so the shell's "tool" can wait behind them
// for over 30s even though the shell is ready.
const terminalWait = 2 * time.Minute

// readUntil reads sess's output until it contains want.
func readUntil(t *testing.T, sess *runner.Session, want string) string {
	t.Helper()
	out := string(sess.Scrollback)
	timeout := time.After(terminalWait)
	for !strings.Contains(out, want) {
		select {
		case b, ok := <-sess.Output:
			if !ok {
				t.Fatalf("terminal ended before %q:\n%s", want, out)
			}
			out += string(b)
		case <-timeout:
			t.Fatalf("waiting for %q:\n%s", want, out)
		}
	}
	return out
}

func waitGone(t *testing.T, m *Manager, id, what string) {
	t.Helper()
	deadline := time.Now().Add(slowWait)
	for {
		if _, ok := m.Get(id); !ok {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal(what)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestTerminalPreview(t *testing.T) {
	t.Parallel()

	m, procs, td := setup(t, "preview.dash.test")
	// The build puts a tool in $DASH_BIN. It copies a stand-in (a link to
	// testbin's shared launcher, and its script) rather than writing a new
	// executable, which macOS would check on its first run: in a full test
	// run that check can hold the tool back for minutes. (Windows has no
	// stand-ins, nor that check.)
	build := `printf '#!/bin/sh\necho tool-ran\n' > "$DASH_BIN/tool"; chmod +x "$DASH_BIN/tool"; echo built; exec bash --norc --noprofile`
	if runtime.GOOS != "windows" {
		stand := filepath.Join(t.TempDir(), "tool")
		testbin.Write(t, stand, "#!/bin/sh\necho tool-ran\n")
		build = fmt.Sprintf(`cp -P '%s' '%s.sh' "$DASH_BIN/"; echo built; exec bash --norc --noprofile`, stand, stand)
	}
	// No run_command needed; it goes live at once, with no port or URL.
	p, err := m.Start(td, terminalProject(build))
	if err != nil {
		t.Fatal(err)
	}
	if p.State != model.PreviewLive || p.Kind != model.PreviewTerminal || p.Port != 0 || p.URL != "" || p.OpenURL != "" || p.LocalURL != "" ||
		p.TerminalURL != "/ws/todos/abc123/preview" || p.ProcessID == "" {
		t.Fatalf("unexpected start %+v", p)
	}
	if proc, err := procs.Get(p.ProcessID); err != nil || proc.Kind != model.ProcPTY || proc.TodoID != td.ID || proc.Dir != td.Worktree.Path {
		t.Fatalf("process %+v %v", proc, err)
	}
	// Starting again returns the same one.
	if again, err := m.Start(td, terminalProject("")); err != nil || again.ProcessID != p.ProcessID {
		t.Fatalf("second start: %+v %v", again, err)
	}
	// The build folder is kept out of git.
	if b, err := os.ReadFile(filepath.Join(td.Worktree.Path, BinDir, ".gitignore")); err != nil || string(b) != "*\n" {
		t.Fatalf(".dash-bin/.gitignore: %q %v", b, err)
	}

	sess, touch, err := m.Terminal(td.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Detach()
	// Wait for the shell's prompt, so the input below reaches a shell that is ready for it.
	if out := readUntil(t, sess, "$ "); !strings.Contains(out, "built") {
		t.Fatalf("no build output before the prompt:\n%s", out)
	}
	if err := sess.Write([]byte("tool; echo \"bin=$DASH_BIN\"; echo sum-$((40+2))\r")); err != nil {
		t.Fatal(err)
	}
	out := readUntil(t, sess, "sum-42")
	if !strings.Contains(out, "tool-ran") || !strings.Contains(out, "bin="+filepath.Join(td.Worktree.Path, BinDir)) {
		t.Fatalf("terminal output:\n%s", out)
	}
	if got := waitState(t, m, td.ID, model.PreviewLive); got.State != model.PreviewLive {
		t.Fatalf("state %+v", got)
	}

	// The scrollback, as plain lines for rework notes.
	log, err := m.Log(td.ID, 3)
	if err != nil {
		t.Fatal(err)
	}
	if lines := strings.Split(string(log), "\n"); len(lines) > 3 || !strings.Contains(string(log), "sum-42") || strings.Contains(string(log), "\x1b") {
		t.Fatalf("log: %q", log)
	}
	if full, _ := m.Log(td.ID, 0); !strings.Contains(string(full), "built") {
		t.Fatalf("full log: %q", full)
	}

	// Keystrokes count as activity; time without them is idle.
	m.IdleAfter = time.Minute
	e := m.entry(td.ID)
	e.seen.Store(time.Now().Add(-2 * time.Minute).UnixNano())
	touch()
	m.sweep(time.Now())
	if _, ok := m.Get(td.ID); !ok {
		t.Fatal("stopped a terminal someone is typing in")
	}

	// Approving the task stops it, and its shell.
	td.Status = model.StatusMerging
	m.Observe(model.Event{Type: model.EvTodoUpdated, TodoID: td.ID, Data: td})
	waitGone(t, m, td.ID, "terminal preview not stopped when the task was approved")
	deadline := time.Now().Add(slowWait)
	for {
		if proc, _ := procs.Get(p.ProcessID); !proc.Running {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the preview's shell kept running")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// Stopping a terminal preview hangs it up, as an interactive shell ignores
// SIGTERM; a web server gets only the SIGTERM. The exit codes say which
// signal ended each.
func TestStopSignals(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("no signals on Windows")
	}
	// The terminal's bash is interactive (-i): it ignores SIGTERM by itself,
	// and can trap SIGHUP even if that was ignored when it started, as it is
	// for everything started under nohup.
	const loop = "; echo ready; while :; do sleep 0.1; done"
	for name, tc := range map[string]struct {
		project model.Project
		want    int
	}{
		"terminal": {terminalProject(`exec bash --norc --noprofile -i -c "trap 'exit 7' HUP` + loop + `"`), 7},
		"web":      {model.Project{ID: "p1", RunCommand: "trap 'exit 8' TERM; trap 'exit 7' HUP" + loop}, 8},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m, procs, td := setup(t, "")
			p, err := m.Start(td, tc.project)
			if err != nil {
				t.Fatal(err)
			}
			deadline := time.Now().Add(slowWait)
			for {
				if log, _ := m.Log(td.ID, 0); strings.Contains(string(log), "ready") {
					break
				}
				if time.Now().After(deadline) {
					t.Fatal("the preview's command did not start")
				}
				time.Sleep(20 * time.Millisecond)
			}
			if err := m.Stop(td.ID, "test"); err != nil {
				t.Fatal(err)
			}
			for {
				proc, err := procs.Get(p.ProcessID)
				if err != nil {
					t.Fatal(err)
				}
				if !proc.Running {
					if proc.ExitCode == nil {
						t.Fatalf("no exit code, want %d", tc.want)
					}
					if *proc.ExitCode != tc.want {
						t.Fatalf("exit code %d, want %d", *proc.ExitCode, tc.want)
					}
					return
				}
				if time.Now().After(deadline) {
					t.Fatal("the preview's process kept running")
				}
				time.Sleep(20 * time.Millisecond)
			}
		})
	}
}

func TestTerminalPreviewIdle(t *testing.T) {
	t.Parallel()

	m, _, td := setup(t, "")
	if _, err := m.Start(td, terminalProject("exec sleep 30")); err != nil {
		t.Fatal(err)
	}
	m.IdleAfter = time.Minute
	m.sweep(time.Now())
	if _, ok := m.Get(td.ID); !ok {
		t.Fatal("stopped a terminal preview that isn't idle")
	}
	m.sweep(time.Now().Add(2 * time.Minute))
	if _, ok := m.Get(td.ID); ok {
		t.Fatal("idle terminal preview kept running")
	}
}

func TestTerminalPreviewCrashKeepsLog(t *testing.T) {
	t.Parallel()

	m, _, td := setup(t, "")
	if _, err := m.Start(td, terminalProject("echo 'main.go:3: undefined: foo' >&2; exit 2")); err != nil {
		t.Fatal(err)
	}
	c := waitState(t, m, td.ID, model.PreviewCrashed)
	if c.ExitCode == nil || *c.ExitCode != 2 {
		t.Fatalf("exit code: %+v", c)
	}
	log, err := m.Log(td.ID, 0)
	if err != nil || !strings.Contains(string(log), "undefined: foo") {
		t.Fatalf("log: %q %v", log, err)
	}
	// Starting again after a fix replaces the crashed one.
	p2, err := m.Start(td, terminalProject("exec sleep 30"))
	if err != nil || p2.ProcessID == c.ProcessID || p2.State != model.PreviewLive {
		t.Fatalf("restart: %+v %v", p2, err)
	}
}

func TestTerminalOnlyForTerminalPreviews(t *testing.T) {
	t.Parallel()

	m, _, td := setup(t, "")
	if _, _, err := m.Terminal(td.ID); err != ErrNotFound {
		t.Fatalf("no preview: %v", err)
	}
	if _, err := m.Start(td, model.Project{ID: "p1", RunCommand: "sleep 30"}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := m.Terminal(td.ID); err != ErrNotTerminal {
		t.Fatalf("web preview: %v", err)
	}
	if _, _, err := m.DialPreview(td.ID); err == nil {
		t.Fatal("dialled a web preview that isn't live yet")
	}
}

func TestPlainText(t *testing.T) {
	t.Parallel()

	for in, want := range map[string]string{
		"\x1b[1;32mok\x1b[0m\r\n":                "ok\n",
		"\x1b]0;title\x07$ ls\r\n":               "$ ls\n",
		"10%\r50%\r100%\n":                       "100%\n",
		"abx\b \bc\r\n":                          "abc\n",
		"\x1b[?2004hprompt$ \x1b[?2004l\r\ndone": "prompt$ \ndone",
		"\x1b(Bplain":                            "plain",
	} {
		if got := string(PlainText([]byte(in))); got != want {
			t.Errorf("PlainText(%q) = %q, want %q", in, got, want)
		}
	}
	if got := string(LastLines([]byte("a\nb\nc\n\n"), 2)); got != "b\nc" {
		t.Errorf("LastLines: %q", got)
	}
}
