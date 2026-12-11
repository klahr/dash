package main

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"
)

// History's Preview on a web project's older commit: a warning the first
// time (the newest commit is today's code: none), then the app at that commit starting on the runner, its start-up log in
// the preview pane beside the commit (full screen on a phone), its Draw
// waiting for the live page. Esc hides
// the pane, then the commit; Preview again reattaches to the running one;
// Stop stops it.
func TestBrowserCommitPreview(t *testing.T) {
	endToEnd(t)
	chrome := needChrome(t)
	h := startRunnerHubWith(t, []string{"DASH_PREVIEW_DOMAIN=preview.dash.test"})
	api, pid := h.api, h.project.ID
	// It never opens its port: the preview stays starting, its log growing.
	api.must("PATCH", "/api/projects/"+pid, map[string]any{"setup_command": "echo installing-deps",
		"run_command": "echo starting-the-app; sleep 120"}, http.StatusOK, nil)
	// A second commit on main, so the first is an old one.
	first := strings.TrimSpace(run(t, "", h.gitEnv, "git", "--git-dir", h.origin, "rev-parse", "main"))
	next := strings.TrimSpace(run(t, "", h.gitEnv, "git", "--git-dir", h.origin, "commit-tree", "main^{tree}", "-p", "main", "-m", "second"))
	run(t, "", h.gitEnv, "git", "--git-dir", h.origin, "update-ref", "refs/heads/main", next)
	waitFor(t, nil, "the runner's clone", func() bool {
		api.try("POST", "/api/projects/"+pid+"/remote/pull", nil)
		code, body := api.try("GET", "/api/projects/"+pid+"/graph", nil)
		var g struct{ Commits []struct{ Subject string } }
		return code == http.StatusOK && json.Unmarshal([]byte(body), &g) == nil && len(g.Commits) >= 2
	})
	oldCommit := `#graph li[data-hash="` + first + `"] .graph-commit`

	b := newBrowser(t, chrome)
	b.signIn(h)
	b.until("open History", `document.querySelector("#view-history.active")`,
		chromedp.Click(chromedp.CSS(`.nav [data-view=history]`)))
	b.waitJS("both commits", `document.querySelectorAll("#graph li").length >= 2`)
	b.until("open the old commit", `!document.querySelector("#commit-detail").hidden`, chromedp.Click(chromedp.CSS(oldCommit)))
	previewBtn := `[...document.querySelectorAll("#cd-actions button")].find((e) => /preview/i.test(e.textContent))`
	b.waitJS("Preview in the commit's actions", previewBtn+`?.disabled === false`)

	// The first time, for an old commit, a warning about the shared dev database.
	runJS(t, b, previewBtn+`.click(), true`) // click Preview
	b.waitJS("the warning", `document.querySelector("#ask-sheet").open && /dev database/.test(document.querySelector("#ask-body").textContent)`)
	b.until("accept it", `!document.querySelector("#ask-sheet").open`, chromedp.Click(chromedp.ID("ask-ok")))

	// The pane, in the commit's, shows the start-up and its log.
	inPane := `(() => { const p = document.querySelector("#d-preview"); return !!p && !p.hidden && p.parentElement.id === "commit-detail" && document.querySelector("#commit-detail").classList.contains("previewing"); })()`
	b.waitJS("the preview pane in the commit pane", inPane)
	b.waitJS("starting, with the setup and the server in its log",
		`/Setting up and starting the server/.test(document.querySelector("#pv-status").textContent) && /installing-deps/.test(document.querySelector("#pv-status").textContent) && /starting-the-app/.test(document.querySelector("#pv-log-text").textContent)`)
	// The app takes the pane's whole width: the commit keeps only its head, on a line above it.
	b.waitJS("below the commit's head, as wide as the pane", `(() => { const p = document.querySelector("#d-preview").getBoundingClientRect(), c = document.querySelector("#cd-title").getBoundingClientRect(),
		pane = document.querySelector("#commit-detail").getBoundingClientRect(); return p.top >= c.bottom - 1 && p.width >= pane.width - 2 && getComputedStyle(document.querySelector("#cd-body")).display === "none"; })()`)
	b.waitJS("Draw, greyed out until the page is live", `(() => { const d = document.querySelector("#pv-draw-btn"); return getComputedStyle(d).display !== "none" && d.disabled && /attach it to a chat/.test(d.title); })()`)
	b.waitJS("the button says Hide preview", previewBtn+`?.textContent.includes("Hide preview")`)
	var st struct {
		Session *struct{ Kind, State, URL, OpenURL, Commit string } `json:"session"`
	}
	api.must("GET", "/api/projects/"+pid+"/try", nil, http.StatusOK, &st)
	if st.Session == nil || st.Session.Kind != "web" || !strings.Contains(st.Session.URL, pid+"--laptop.preview.dash.test") || st.Session.Commit != first {
		t.Fatalf("session: %+v", st.Session)
	}

	// Esc hides the preview, then closes the commit.
	runJS(t, b, `document.activeElement?.blur(), true`) // blur
	b.do("press Esc", chromedp.KeyEvent(kb.Escape))
	b.waitJS("the preview hidden, the commit open", `document.querySelector("#d-preview").hidden && document.querySelector("#d-preview").parentElement.id === "detail" && !document.querySelector("#commit-detail").hidden && !document.querySelector("#commit-detail").classList.contains("previewing")`)
	b.do("press Esc again", chromedp.KeyEvent(kb.Escape))
	b.waitJS("the commit closed", `document.querySelector("#commit-detail").hidden`)

	// Preview again: the running one, no warning, on a phone full screen.
	b.do("a phone's screen", chromedp.EmulateViewport(390, 844, chromedp.EmulatePortrait, chromedp.EmulateMobile, chromedp.EmulateTouch))
	b.until("open the old commit", `!document.querySelector("#commit-detail").hidden`, chromedp.Click(chromedp.CSS(oldCommit)))
	b.waitJS("Preview, marked starting", previewBtn+`?.querySelector(".pv-dot.starting")`)
	runJS(t, b, previewBtn+`.click(), true`) // click Preview
	b.waitJS("the pane, no warning", inPane+` && !document.querySelector("#ask-sheet").open`)
	b.waitJS("full screen", `(() => { const r = document.querySelector("#d-preview").getBoundingClientRect(); return Math.abs(r.width - innerWidth) < 2 && r.height > innerHeight * .9; })()`)
	b.waitJS("the actions button", `document.querySelector("#pv-fab").getClientRects().length > 0`)

	// Stop, from the wide screen's bar.
	b.do("a wide screen", chromedp.EmulateViewport(1400, 900))

	// The pane's checks of the session (GET …/try/log), answered by the page:
	// tl.mode "502" or "404" answers so, "hold" holds the real answer until
	// tl.held's function is called. With tl.holdStop, Stop's DELETE waits
	// for tl.sendStop(). An "online" event makes the pane check at once.
	runJS(t, b, `(() => {
		if (window.__tl) return true;
		const tl = window.__tl = { mode: "", hits: 0, held: [], released: 0, holdStop: false, sendStop: null }, real = window.fetch;
		window.fetch = function (u, ...rest) {
			const url = String(u?.url || u);
			if (tl.holdStop && rest[0]?.method === "DELETE" && /\/try$/.test(url)) return new Promise((res) => { tl.sendStop = () => res(real.call(this, u, ...rest)); });
			if (!tl.mode || !url.includes("/try/log")) return real.call(this, u, ...rest);
			tl.hits++;
			const answer = (status) => Promise.resolve(new Response(JSON.stringify({ error: "test" }), { status, headers: { "Content-Type": "application/json" } }));
			if (tl.mode === "502") return answer(502);
			if (tl.mode === "404") return answer(404);
			return real.call(this, u, ...rest).then((r) => new Promise((res) => { tl.held.push(() => { tl.released++; res(r); }); }));
		};
		return true;
	})()`)
	running := `/Setting up and starting the server/.test(document.querySelector("#pv-status").textContent)`
	stopped := `/isn't running/.test(document.querySelector("#pv-status").textContent)`
	navStarting := `document.querySelector("#nav-preview .nav-pv-dot.starting:not([hidden])")`
	navNone := `document.querySelector("#nav-preview .nav-pv-dot").hidden`
	b.waitJS("running, the nav's Preview following it", running+` && `+navStarting)

	// A check that fails otherwise than 404 (a tunnel's 502) keeps the session:
	// the pane and the nav's Preview still follow it, and it checks again.
	runJS(t, b, `window.__tl.mode = "502", window.dispatchEvent(new Event("online")), true`)
	b.waitJS("two failed checks, still running", `window.__tl.hits >= 2 && `+running+` && `+navStarting)
	// Only the server's 404 says it stopped.
	runJS(t, b, `window.__tl.mode = "404", window.dispatchEvent(new Event("online")), true`)
	b.waitJS("a 404: stopped, the nav's Preview too", stopped+` && `+navNone)
	// It still runs on the runner: a real check finds it again.
	runJS(t, b, `window.__tl.mode = "", window.dispatchEvent(new Event("online")), true`)
	b.waitJS("found running again", running+` && `+navStarting)

	// Checks on their way while it stops (one asked before Stop, one while its
	// DELETE is on its way) answer "running" after it stopped: neither puts
	// the stopped preview back.
	runJS(t, b, `window.__tl.mode = "hold", window.__tl.holdStop = true, window.dispatchEvent(new Event("online")), true`)
	b.waitJS("a check held", `window.__tl.held.length === 1`)
	runJS(t, b, `document.querySelector("#pv-stop").click(), true`)
	b.waitJS("Stop's DELETE held", `typeof window.__tl.sendStop === "function"`)
	runJS(t, b, `window.dispatchEvent(new Event("online")), true`)
	b.waitJS("a check during the stop held", `window.__tl.held.length === 2`)
	runJS(t, b, `window.__tl.mode = "", window.__tl.holdStop = false, window.__tl.sendStop(), true`)
	b.waitJS("stopped", stopped+` && `+navNone)
	runJS(t, b, `window.__tl.held.forEach((f) => f()), true`)
	b.waitJS("the held answers arrived", `window.__tl.released === 2`)
	// Checked once, not waited for: a later check (a 404) would stop it again.
	time.Sleep(300 * time.Millisecond)
	b.run("still stopped", stopped+` && `+navNone)
	st.Session = nil
	api.must("GET", "/api/projects/"+pid+"/try", nil, http.StatusOK, &st)
	if st.Session != nil {
		t.Fatalf("session after Stop: %+v", st.Session)
	}
}

// runJS evaluates expr (which ends in a value) in the page.
func runJS(t *testing.T, b *browser, expr string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(b.ctx, slow(30*time.Second))
	defer cancel()
	if _, err := chromedp.Run(ctx, chromedp.Evaluate[any](expr)); err != nil {
		t.Fatalf("%s: %v", expr, err)
	}
}
