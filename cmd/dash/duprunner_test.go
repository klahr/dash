package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/chromedp/chromedp"
	"github.com/gorilla/websocket"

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
