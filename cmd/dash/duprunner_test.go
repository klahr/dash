package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/chromedp/chromedp"
	"github.com/gorilla/websocket"

	"github.com/klahr/dash/internal/runnerctl"
	"github.com/klahr/dash/internal/tunnel"
)

// runnerDataDir is the -data of h's runner.
func runnerDataDir(t *testing.T, h *runnerHub) string {
	t.Helper()
	i := slices.Index(h.runnerArgs, "-data")
	if i < 0 || i+1 >= len(h.runnerArgs) {
		t.Fatal("the runner has no -data")
	}
	return h.runnerArgs[i+1]
}

// shareToken connects to h's hub with its runner's token, as a second
// runner on another computer would, three times: each connection takes over
// the one before (the first, the real runner's), which marks the runner as
// duplicated. The last one stays, answering the hub's pings.
func shareToken(t *testing.T, h *runnerHub) {
	t.Helper()
	creds, err := tunnel.LoadCredentials(filepath.Join(runnerDataDir(t, h), "runner.json"))
	if err != nil {
		t.Fatal(err)
	}
	url := "ws" + strings.TrimPrefix(h.base, "http") + "/runner/connect"
	for i := range 3 {
		hdr := http.Header{"Authorization": {"Bearer " + creds.Token}, tunnel.HostHeader: {"other-mac"}}
		ws, _, err := websocket.DefaultDialer.Dial(url, hdr)
		if err != nil {
			t.Fatalf("connect %d: %v", i+1, err)
		}
		t.Cleanup(func() { ws.Close() })
		go func() {
			for {
				if _, _, err := ws.ReadMessage(); err != nil {
					return
				}
			}
		}()
		time.Sleep(200 * time.Millisecond) // the hub takes the tunnel
	}
	waitFor(t, h.hub, "the runner to be marked as duplicated", func() bool {
		var rs struct {
			Runners []struct {
				Name      string
				Duplicate *tunnel.Duplicate
			}
		}
		h.api.must("GET", "/api/runners", nil, http.StatusOK, &rs)
		return len(rs.Runners) == 1 && rs.Runners[0].Duplicate != nil && slices.ContainsFunc(rs.Runners[0].Duplicate.Peers, func(p string) bool {
			return strings.HasPrefix(p, "other-mac (")
		})
	})
}

// One runner per data directory: a second `dash runner` on the real
// runner's directory exits at once, naming it. A second runner with the
// same token elsewhere is caught by the hub: the replaced runner is told
// why and waits, and the hub warns.
func TestTwoRunnersWithOneIdentity(t *testing.T) {
	endToEnd(t)
	h := startRunnerHub(t)

	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, h.dash, h.runnerArgs...)
	// Started by hand: no service's variables, so it doesn't wait.
	cmd.Env = append(append(os.Environ(), h.runnerEnv...), "XPC_SERVICE_NAME=", "INVOCATION_ID=")
	start := time.Now()
	out, err := cmd.CombinedOutput()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 1 {
		t.Fatalf("second runner: %v, want exit status 1\n%s", err, out)
	}
	want := fmt.Sprintf("another dash runner (pid %d) is already running with data directory %s", h.runner.cmd.Process.Pid, runnerDataDir(t, h))
	if !strings.Contains(string(out), want) {
		t.Errorf("second runner said:\n%s\nwant %q", out, want)
	}
	if d := time.Since(start); d > 20*time.Second {
		t.Errorf("the second runner took %v to give up, want at once", d)
	}

	shareToken(t, h)
	waitFor(t, h.runner, "the replaced runner to say why and wait", func() bool {
		return strings.Contains(h.runner.String(), "another runner is using this runner's token")
	})
	waitFor(t, h.hub, "the hub's warning", func() bool {
		return strings.Contains(h.hub.String(), "two runners are using one runner's token") && strings.Contains(h.hub.String(), "runner=laptop")
	})
}

// A runner that restarted itself, or that its service started, waits for the
// runner it replaces to let go of the data directory, then comes online. The
// programs it starts don't see that it restarted.
func TestRestartedRunnerWaitsForTheLock(t *testing.T) {
	endToEnd(t)
	h := startRunnerHub(t)
	data := runnerDataDir(t, h)
	online := func() bool {
		var rs struct {
			Runners []struct {
				ID     string
				Online bool
			}
		}
		h.api.must("GET", "/api/runners", nil, http.StatusOK, &rs)
		for _, r := range rs.Runners {
			if r.ID == h.runnerID {
				return r.Online
			}
		}
		return false
	}

	// What UnderService looks for on each system.
	service := runnerctl.SupervisedEnv + "=1"
	switch runtime.GOOS {
	case "linux":
		service = "INVOCATION_ID=test"
	case "darwin":
		service = "XPC_SERVICE_NAME=" + runnerctl.LaunchdLabel
	}
	for _, c := range []struct{ name, env string }{
		{"restarted", runnerctl.RestartedEnv + "=1"},
		{"started by its service", service},
	} {
		h.runner.stop()
		waitFor(t, h.hub, "the runner to go offline", func() bool { return !online() })

		// This test stands in for the old runner, still stopping.
		lock, err := runnerctl.LockData(data)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		t.Cleanup(func() { lock.Close() })
		seen := filepath.Join(t.TempDir(), "restarted-env")
		// Neither variable but c's: the test itself may run under a service.
		env := append(slices.Clone(h.runnerEnv), "XPC_SERVICE_NAME=", "INVOCATION_ID=",
			runnerctl.SupervisedEnv+"=", runnerctl.RestartedEnv+"=", "FAKECLAUDE_RESTARTED_LOG="+seen, c.env)
		h.runner = startDash(t, h.dash, env, h.runnerArgs...)
		waitFor(t, h.runner, "the runner to start", func() bool {
			return strings.Contains(h.runner.String(), "msg=dash version=")
		})
		time.Sleep(2 * time.Second) // one that doesn't wait gives up at once
		if strings.Contains(h.runner.String(), "is already running with data directory") {
			t.Fatalf("%s: the runner gave up instead of waiting for the lock:\n%s", c.name, h.runner)
		}
		if pid, held := runnerctl.LockHolder(data); !held || pid != os.Getpid() {
			t.Fatalf("%s: the lock's holder is pid %d (held %v), want this test, %d", c.name, pid, held, os.Getpid())
		}
		if online() {
			t.Fatalf("%s: the runner came online without the lock", c.name)
		}

		if err := lock.Close(); err != nil {
			t.Fatal(err)
		}
		waitFor(t, h.runner, "the "+c.name+" runner to come online", online)
		if pid, held := runnerctl.LockHolder(data); !held || pid != h.runner.cmd.Process.Pid {
			t.Errorf("%s: the lock's holder is pid %d (held %v), want the runner, %d", c.name, pid, held, h.runner.cmd.Process.Pid)
		}

		var got []byte
		waitFor(t, h.runner, "the runner to check its claude", func() bool {
			got, _ = os.ReadFile(seen)
			return strings.HasSuffix(string(got), "\n")
		})
		for _, l := range strings.Fields(string(got)) {
			if l != `""` {
				t.Errorf("%s: a program the runner started has %s=%s, want it cleared", c.name, runnerctl.RestartedEnv, l)
			}
		}
	}
}

// The Runners sheet shows the warning on the runner, wide and on a phone.
func TestBrowserDuplicateRunnerWarning(t *testing.T) {
	endToEnd(t)
	chrome := needChrome(t)
	h := startRunnerHub(t)

	open := func(b *browser) {
		b.openStatus(`!!document.querySelector("#status-list .status-runner:not(.status-runner-more)")`)
		b.until("open the runner's page", `document.querySelector("#runners-sheet").open && !!document.querySelector("#runners-main .current .runner-title")`,
			chromedp.Click(chromedp.CSS(`#status-list .status-runner:not(.status-runner-more)`)))
		b.waitJS("the warning", `(() => {
			const w = document.querySelector("#runner-detail .runner-dup-warn");
			return !!w && w.textContent.includes("Two runners are using this runner's token")
				&& w.textContent.includes("other-mac (") && w.textContent.includes("pgrep -fl 'dash runner'");
		})()`)
		b.waitJS("the rail marks it", `document.querySelector("#runners-nav .runner-rail .runner-rail-warn")?.title === "Two runners, one token"`)
		b.waitJS("the sheet slid in", `!document.querySelector("#runners-sheet").getAnimations().length`)
	}
	// Signed in first: the board loads the project from the runner, which
	// the stand-in second runner doesn't answer for.
	wide := newBrowser(t, chrome)
	wide.signIn(h)
	phone := newBrowser(t, chrome)
	phone.do("a phone's screen", chromedp.EmulateViewport(390, 844, chromedp.EmulatePortrait, chromedp.EmulateMobile, chromedp.EmulateTouch))
	phone.signIn(h)
	shareToken(t, h)

	open(wide)
	shot(wide, "duplicate-runner-wide")
	open(phone)
	phone.waitJS("no sideways scrolling", `(() => { const m = document.querySelector("#runners-main"); return m.scrollWidth <= m.clientWidth + 1; })()`)
	shot(phone, "duplicate-runner-phone")
}
