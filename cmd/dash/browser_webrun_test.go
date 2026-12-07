package main

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"
)

// The header's Run on a web project: ▶ Run previews the latest commit of
// the default branch on the runner, as History's Preview does, in a window on
// the Preview page (/p/{project}/preview): History and its diff don't open (no
// warning: it is today's code). It is ■ Terminate while it runs, and the nav
// has Preview, with the run's dot: another page hides the window, Preview
// (or gw, or the commit and runner beside Terminate) brings it back on the
// same path, and a reload of its page opens it again. History's commit pane
// shows the same session; leaving the commit leaves it running. Terminate
// stops it; Preview stays in the nav, and its page says what can run, with
// Run preview. ▾ has the runners, Pick a commit… and Run in checkout. With
// commit previews off, Run is greyed and says why, and so does the Preview page.
func TestBrowserWebRunPreviewsTheLatestCommit(t *testing.T) {
	endToEnd(t)
	chrome := needChrome(t)
	h := startRunnerHubWith(t, []string{"DASH_PREVIEW_DOMAIN=preview.dash.test"})
	api, pid := h.api, h.project.ID
	// It never opens its port: the preview stays starting.
	api.must("PATCH", "/api/projects/"+pid, map[string]any{"run_command": "echo starting-the-app; sleep 120"}, http.StatusOK, nil)
	waitFor(t, nil, "the runner's clone", func() bool {
		api.try("POST", "/api/projects/"+pid+"/remote/pull", nil)
		code, body := api.try("GET", "/api/projects/"+pid+"/graph", nil)
		var g struct{ Commits []struct{ Subject string } }
		return code == http.StatusOK && json.Unmarshal([]byte(body), &g) == nil && len(g.Commits) >= 1
	})

	b := newBrowser(t, chrome)
	b.signIn(h)
	b.do("a wide screen", chromedp.EmulateViewport(1400, 900), chromedp.Navigate(h.base+"/p/"+pid+"/board"))
	b.waitJS("▶ Run, previewing the latest main on laptop", `(() => {
		const m = document.querySelector("#run-main");
		return !document.querySelector("#run-split").hidden && !m.disabled && !m.classList.contains("stop") && !m.classList.contains("off")
			&& m.textContent === "Run" && m.title === "Preview the latest main on laptop";
	})()`)

	// ▾: the runner, Pick a commit…, Run in checkout, then Configure….
	b.until("open ▾", `!!document.querySelector(".pop-menu")`, chromedp.Click(chromedp.ID("run-pick")))
	b.waitJS("its rows", `(() => {
		const rows = [...document.querySelectorAll(".pop-menu .menu-label")].map((e) => e.textContent);
		return rows.length === 4 && rows[0].startsWith("laptop") && rows[1] === "Pick a commit…" && rows[2] === "Run in checkout" && rows[3] === "Configure…";
	})()`)
	b.until("close ▾", `!document.querySelector(".pop-menu")`, chromedp.KeyEvent(kb.Escape))

	b.waitJS("Preview in the nav before it runs, without a dot", `!document.querySelector("#nav-preview").hidden && document.querySelector("#nav-preview-dot").hidden`)

	// ▶ Run: the preview in its window on the Preview page (the sidebar stays
	// in view), starting; no History, no commit pane, no warning.
	b.toggle("Run", `document.querySelector("#run-main").classList.contains("stop")`, chromedp.Click(chromedp.ID("run-main")))
	inPane := `(() => { const p = document.querySelector("#d-preview"); return !!p && !p.hidden && p.parentElement.id === "run-preview" && !document.querySelector("#run-preview").hidden
		&& !!document.querySelector("#view-preview.active") && location.pathname.endsWith("/preview"); })()`
	b.waitJS("the preview's window on the Preview page", `!document.querySelector("#view-history.active")
		&& document.querySelector("#commit-detail").hidden && `+inPane+` && !document.querySelector("#ask-sheet").open`)
	b.waitJS("Preview in the nav, current, its dot starting", `(() => { const n = document.querySelector("#nav-preview");
		return !n.hidden && n.getAttribute("aria-current") === "page" && document.querySelector("#nav-preview-dot").classList.contains("starting"); })()`)
	b.waitJS("the window covers the main area below the top bar, beside the sidebar, its X at the top right", `(() => {
		const w = document.querySelector("#run-preview").getBoundingClientRect(), x = document.querySelector("#rp-close").getBoundingClientRect();
		const side = document.querySelector(".sidebar").getBoundingClientRect();
		return side.width > 0 && Math.abs(w.left - side.right) < 2 &&Math.abs(w.right - innerWidth) < 2 && w.top > 0 && x.right > w.right - 60 && x.top < w.top + 60
			&& document.querySelector("#rp-close").getAttribute("aria-label") === "Close"
			&& !document.querySelector("#pv-close").getClientRects().length && !document.querySelector("#pv-max").getClientRects().length;
	})()`)
	b.waitJS("starting", `/starting-the-app/.test(document.querySelector("#pv-log-text").textContent)`)
	b.waitJS("■ Terminate, the commit and runner beside it", `(() => {
		const m = document.querySelector("#run-main"), a = document.querySelector("#run-at");
		return m.textContent === "Terminate" && !a.hidden && /^[0-9a-f]{7}/.test(a.textContent) && a.textContent.includes("on laptop");
	})()`)
	var st struct {
		Session *struct{ Kind, Ref, Commit string } `json:"session"`
	}
	api.must("GET", "/api/projects/"+pid+"/try", nil, http.StatusOK, &st)
	if st.Session == nil || st.Session.Kind != "web" || st.Session.Ref != "" {
		t.Fatalf("session after Run: %+v", st.Session)
	}
	b.waitJS("the window names the session's commit", `document.querySelector("#rp-title").textContent === "Preview of main"
		&& document.querySelector("#rp-meta").textContent.startsWith("`+st.Session.Commit[:7]+`") && document.querySelector("#rp-meta").textContent.endsWith("on laptop")`)

	// A newer commit on main (pushed elsewhere: a fetch brings it):
	// New commit · Update, which runs it on the same runner at the same width.
	b.waitJS("no Update while it runs the newest", `document.querySelector("#pv-update").hidden`)
	b.until("Phone width", `document.querySelector(".pv-widths [aria-pressed=true]")?.dataset.width === "390"`,
		chromedp.Click(chromedp.CSS(`.pv-widths [data-width="390"]`)))
	next := strings.TrimSpace(run(t, "", h.gitEnv, "git", "--git-dir", h.origin, "commit-tree", "main^{tree}", "-p", "main", "-m", "the fix"))
	run(t, "", h.gitEnv, "git", "--git-dir", h.origin, "update-ref", "refs/heads/main", next)
	api.must("POST", "/api/projects/"+pid+"/remote/fetch?force=1&wait=1", nil, http.StatusOK, nil) // as History → Refresh does
	b.waitJS("New commit · Update, as tall as Draw", `(() => { const u = document.querySelector("#pv-update");
		return !u.hidden && u.textContent === "New commit `+next[:7]+` · Update" && u.getBoundingClientRect().height === document.querySelector("#pv-draw-btn").getBoundingClientRect().height; })()`)
	b.until("Update", `document.querySelector("#pv-update").hidden`, chromedp.Click(chromedp.ID("pv-update")))
	b.waitJS("no warning; the new commit, starting, at the same width, still not in History", `!document.querySelector("#ask-sheet").open
		&& document.querySelector("#rp-meta").textContent.startsWith("`+next[:7]+`") && `+inPane+`
		&& document.querySelector(".pv-widths [aria-pressed=true]")?.dataset.width === "390"
		&& /starting-the-app/.test(document.querySelector("#pv-log-text").textContent)`)
	api.must("GET", "/api/projects/"+pid+"/try", nil, http.StatusOK, &st)
	if st.Session == nil || st.Session.Commit != next || st.Session.Ref != "" {
		t.Fatalf("session after Update: %+v, want %s", st.Session, next)
	}
	b.waitJS("still no Update", `document.querySelector("#pv-update").hidden`)

	// Esc hides the window, back to the board; the preview keeps running and
	// Preview stays in the nav.
	b.run("go to a path", `document.querySelector("#pv-path").value = "/settings", document.querySelector("#pv-path-form").requestSubmit(), true`)
	runJS(t, b, `document.activeElement?.blur(), true`)
	b.do("press Esc", chromedp.KeyEvent(kb.Escape))
	hidden := `document.querySelector("#d-preview").hidden && document.querySelector("#run-preview").hidden && document.querySelector("#run-main").textContent === "Terminate"
		&& !document.querySelector("#nav-preview").hidden && !document.querySelector("#nav-preview").classList.contains("active")`
	b.waitJS("the window hidden, the board", hidden+` && document.querySelector("#view-board.active") && location.pathname.endsWith("/board")`)
	// Preview brings it back as it was; another page hides it again.
	b.until("Preview", inPane+` && document.querySelector("#pv-path").value === "/settings"`, chromedp.Click(chromedp.ID("nav-preview")))
	b.until("History", hidden+` && document.querySelector("#view-history.active")`, chromedp.Click(chromedp.CSS(`.menu-view[data-view="history"]`)))
	runJS(t, b, `document.activeElement?.blur(), true`)
	b.do("g", chromedp.KeyEvent("g"))
	b.until("gw", inPane, chromedp.KeyEvent("w"))
	// A reload of its page opens it again.
	b.reload()
	b.waitJS("the preview again, after a reload", inPane)
	// The commit beside Terminate opens it too; its X hides it.
	b.until("its X", `document.querySelector("#run-preview").hidden && !!document.querySelector("#view-board.active")`, chromedp.Click(chromedp.ID("rp-close")))
	b.until("open its preview", inPane, chromedp.Click(chromedp.ID("run-at")))
	b.until("its X", `document.querySelector("#run-preview").hidden`, chromedp.Click(chromedp.ID("rp-close")))

	// History's commit pane shows the same session; leaving the commit leaves
	// it running, and Preview brings it to the window.
	b.do("its commit in History", chromedp.Navigate(h.base+"/p/"+pid+"/history/"+next))
	b.until("the commit's Preview", `document.querySelector("#commit-detail").classList.contains("previewing") && !document.querySelector("#d-preview").hidden`,
		chromedp.Click(chromedp.CSS(`#commit-detail .pv-btn`)))
	b.waitJS("no new session, nothing asked", `!document.querySelector("#ask-sheet").open && !document.querySelector("#nav-preview").hidden`)
	runJS(t, b, `document.activeElement?.blur(), true`)
	b.do("Esc: its preview hidden", chromedp.KeyEvent(kb.Escape))
	b.do("Esc: the commit closed", chromedp.KeyEvent(kb.Escape))
	b.waitJS("History, the preview running", `!!document.querySelector("#view-history.active") && document.querySelector("#commit-detail").hidden
		&& document.querySelector("#run-main").textContent === "Terminate" && !document.querySelector("#nav-preview").hidden`)
	b.until("Preview", inPane+` && document.querySelector("#rp-meta").textContent.startsWith("`+next[:7]+`")`, chromedp.Click(chromedp.ID("nav-preview")))

	// On a phone, the commit beside Terminate opens it again, full screen.
	b.do("a phone's screen", chromedp.EmulateViewport(390, 844, chromedp.EmulatePortrait, chromedp.EmulateMobile, chromedp.EmulateTouch),
		chromedp.Navigate(h.base+"/p/"+pid+"/board"))
	b.waitJS("■ Terminate", `document.querySelector("#run-main").textContent === "Terminate" && !document.querySelector("#run-at").hidden`)
	b.until("open its preview", inPane, chromedp.Click(chromedp.ID("run-at")))
	b.waitJS("full screen, with the actions button and Back at the top left", `(() => { const r = document.querySelector("#d-preview").getBoundingClientRect();
		const x = document.querySelector("#rp-close"), xr = x.getBoundingClientRect();
		return Math.abs(r.width - innerWidth) < 2 && r.height > innerHeight * .8 && document.querySelector("#pv-fab").getClientRects().length > 0
			&& x.getAttribute("aria-label") === "Back" && xr.left < 60 && xr.width > 0; })()`)
	b.until("open its actions", `!!document.querySelector(".pop-menu")`, chromedp.Click(chromedp.ID("pv-fab")))
	b.run("Close the preview", `[...document.querySelectorAll(".pop-menu button")].find((e) => e.textContent.includes("Close the preview")).click(); true`)
	b.waitJS("the board, the preview hidden", `document.querySelector("#d-preview").hidden && document.querySelector("#run-preview").hidden && document.querySelector("#view-board.active")`)

	// ■ Terminate stops it: Preview stays in the nav, without its dot.
	b.do("a wide screen", chromedp.EmulateViewport(1400, 900))
	b.toggle("Terminate", `document.querySelector("#run-main").textContent === "Run"`, chromedp.Click(chromedp.ID("run-main")))
	b.waitJS("Preview in the nav, no dot", `!document.querySelector("#nav-preview").hidden && document.querySelector("#nav-preview-dot").hidden`)
	waitFor(t, nil, "no session after Terminate", func() bool {
		st.Session = nil
		api.must("GET", "/api/projects/"+pid+"/try", nil, http.StatusOK, &st)
		return st.Session == nil
	})
	// The Preview page with nothing running stays, and says what can run:
	// the latest commit, the runner, the start server command and Run preview.
	emptyPage := `!!document.querySelector("#view-preview.active") && location.pathname.endsWith("/preview") && document.querySelector("#run-preview").hidden`
	canRun := emptyPage + ` && (() => { const e = document.querySelector("#preview-empty");
		return e.querySelector(".empty-title")?.textContent === "No preview running" && /^[0-9a-f]{7}$/.test(e.querySelector(".pv-empty-commit code")?.textContent || "")
			&& e.textContent.includes("on laptop") && e.querySelector(".pv-empty-cmd code")?.textContent === "echo starting-the-app; sleep 120"
			&& [...e.querySelectorAll(".btn.primary")].some((b) => b.textContent === "Run preview"); })()`
	b.do("the Preview page, with nothing running", chromedp.Navigate(h.base+"/p/"+pid+"/preview"))
	b.waitJS("it stays, saying what can run", canRun)
	b.do("a phone's screen", chromedp.EmulateViewport(390, 844, chromedp.EmulatePortrait, chromedp.EmulateMobile, chromedp.EmulateTouch))
	b.waitJS("the same on a phone, Run preview in view", canRun+` && (() => { const r = [...document.querySelectorAll("#preview-empty .btn.primary")][0].getBoundingClientRect();
		return r.width > 0 && r.right <= innerWidth; })()`)
	b.do("a wide screen", chromedp.EmulateViewport(1400, 900))
	// Run preview is the header's Run: the window over the page; Terminate
	// from there leaves the page saying what can run again.
	b.do("Run preview", chromedp.Click(chromedp.CSS(`#preview-empty .btn.primary`)))
	b.waitJS("the preview's window, started on laptop", inPane+` && /^[0-9a-f]{7} on laptop$/.test(document.querySelector("#run-at").textContent)`)
	b.do("Terminate", chromedp.Click(chromedp.ID("run-main")))
	b.waitJS("the page again, saying what can run", canRun+` && document.querySelector("#run-main").textContent === "Run"`)

	// Commit previews off: Run is greyed and says why; Run in checkout stays.
	api.must("PATCH", "/api/projects/"+pid, map[string]any{"commit_previews": false}, http.StatusOK, nil)
	b.do("the board", chromedp.Navigate(h.base+"/p/"+pid+"/board"))
	b.waitJS("a greyed Run, saying why", `(() => {
		const m = document.querySelector("#run-main");
		return m.disabled && m.textContent === "Run" && m.title.startsWith("Commit previews are off") && m.title.includes("Run in checkout");
	})()`)
	b.until("open ▾", `!!document.querySelector(".pop-menu")`, chromedp.Click(chromedp.ID("run-pick")))
	b.waitJS("the runner and Pick a commit… greyed, Run in checkout not", `(() => {
		const rows = [...document.querySelectorAll(".pop-menu button")];
		const row = (s) => rows.find((e) => e.textContent.includes(s));
		return row("laptop")?.disabled && row("Pick a commit")?.disabled && row("Run in checkout") && !row("Run in checkout").disabled;
	})()`)
	b.until("close ▾", `!document.querySelector(".pop-menu")`, chromedp.KeyEvent(kb.Escape))
	// The Preview page says why, with the way to the setting.
	b.do("the Preview page", chromedp.Navigate(h.base+"/p/"+pid+"/preview"))
	b.waitJS("why it can't run, and Project settings → Commands", emptyPage+` && (() => { const e = document.querySelector("#preview-empty");
		return e.querySelector(".empty-title")?.textContent === "Can't run a preview" && e.textContent.includes("Commit previews are off")
			&& [...e.querySelectorAll(".btn")].some((b) => b.textContent === "Open Project settings → Commands"); })()`)
}
