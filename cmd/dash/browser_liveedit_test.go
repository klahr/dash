package main

import (
	"encoding/json"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"
)

// livePage is the app the live-edit test previews: a heading styled by
// style.css, which it reloads by itself when the file changes (as a dev
// server's hot reload does), telling Dash's page what it applied and since
// when the page has been loaded (so a full reload would show).
const livePage = `<!doctype html><html><head><style id="s"></style></head><body><h1>Live</h1><script>
let last = null;
async function tick() {
  try {
    const t = await (await fetch("/style.css", { cache: "no-store" })).text();
    if (t !== last) { last = t; document.getElementById("s").textContent = t; }
    parent.postMessage({ type: "test-css", css: t, loaded: performance.timeOrigin }, "*");
  } catch {}
  setTimeout(tick, 250);
}
tick();
</script></body></html>
`

// The live-edit loop in a commit preview: Change… asks for a colour, the
// page shows it without reloading, Undo puts it back, a second change,
// its diff beside the page (Esc closes it), Commit… makes a task that
// reaches Review with the change on its branch. On a phone: the actions
// menu's Ask for a change…, the diff full screen with Back, and Stop
// asking what to do with the uncommitted change first.
func TestBrowserLiveEdit(t *testing.T) {
	endToEnd(t)
	chrome := needChrome(t)
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("needs python3 for the app's server")
	}
	h := startRunnerHubWith(t, []string{"DASH_PREVIEW_DOMAIN=preview.dash.test"})
	api, pid := h.api, h.project.ID

	// The app, committed on main: the heading red.
	work := filepath.Join(t.TempDir(), "work")
	run(t, "", h.gitEnv, "git", "clone", "-q", h.origin, work)
	for name, content := range map[string]string{"index.html": livePage, "style.css": "h1 { color: red; }\n"} {
		if err := os.WriteFile(filepath.Join(work, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	run(t, work, h.gitEnv, "git", "add", ".")
	run(t, work, h.gitEnv, "git", "commit", "-q", "-m", "a styled page")
	run(t, work, h.gitEnv, "git", "push", "-q", "origin", "HEAD:main")
	api.must("PATCH", "/api/projects/"+pid, map[string]any{"run_command": "exec python3 -m http.server --bind 127.0.0.1 $PORT"}, http.StatusOK, nil)
	waitFor(t, nil, "the runner's clone", func() bool {
		api.try("POST", "/api/projects/"+pid+"/remote/pull", nil)
		_, body := api.try("GET", "/api/projects/"+pid+"/graph", nil)
		return strings.Contains(body, "a styled page")
	})

	_, port, err := net.SplitHostPort(h.addr)
	if err != nil {
		t.Fatal(err)
	}
	b := newBrowser(t, chrome, chromedp.Flag("host-resolver-rules", "MAP dash.test 127.0.0.1, MAP *.dash.test 127.0.0.1"))
	h.base = "http://dash.test:" + port
	b.signIn(h)
	b.do("a wide screen", chromedp.EmulateViewport(1400, 900))

	// The newest commit's preview, live.
	b.until("open History", `document.querySelector("#view-history.active")`, chromedp.Click(chromedp.CSS(`.nav [data-view=history]`)))
	b.until("open the newest commit", `!document.querySelector("#commit-detail").hidden`, chromedp.Click(chromedp.CSS(`#graph li:first-child .graph-commit`)))
	previewBtn := `[...document.querySelectorAll("#cd-actions button")].find((e) => /preview/i.test(e.textContent))`
	b.waitJS("Preview in the commit's actions", previewBtn+`?.disabled === false`)
	runJS(t, b, `window.__css = null, addEventListener("message", (e) => { if (e.data?.type === "test-css") window.__css = e.data; }), true`)
	runJS(t, b, previewBtn+`.click(), true`)
	b.waitJS("the page, live and red", `document.querySelector("#d-preview").dataset.state === "live" && /red/.test(window.__css?.css || "")`)
	loaded := evalNum(t, b, `window.__css.loaded`)
	b.waitJS("Change in the bar", `(() => { const c = document.querySelector("#pv-ask-btn"); return !c.hidden && !c.disabled; })()`)

	// Change…: the heading goes green, without reloading the page.
	ask := func(text string) {
		t.Helper()
		b.until("open Change", `!document.querySelector("#pv-ask").hidden`, chromedp.Click(chromedp.ID("pv-ask-btn")))
		runJS(t, b, `(() => { const ta = document.querySelector("#pv-ask-text"); ta.value = `+jsString(text)+`; ta.form.requestSubmit(); return true; })()`)
	}
	ask("make the heading green")
	b.waitJS("the reply", `/Made the heading green/.test(document.querySelector("#pv-live-status").textContent)`)
	b.waitJS("green, hot-reloaded", `/green/.test(window.__css?.css || "") && window.__css.loaded === `+jsNum(loaded))
	b.waitJS("1 file changed · Diff · Undo · Commit…", `(() => { const p = document.querySelector("#pv-pending"); return !p.hidden && /1 file changed/.test(p.textContent.replace(/\s+/g, " ")) && /Diff/.test(p.textContent) && /Undo/.test(p.textContent) && /Commit/.test(p.textContent) && /Discard all/.test(p.textContent); })()`)

	// Undo: red again.
	b.until("undo", `document.querySelector("#pv-pending").hidden && /red/.test(window.__css?.css || "")`,
		chromedp.Click(chromedp.CSS(`#pv-pending button[title^="Undo"]`)))

	// Ask again: blue. Its diff beside the page; Esc closes the diff, not the pane.
	ask("make the heading blue")
	b.waitJS("blue", `/blue/.test(window.__css?.css || "") && !document.querySelector("#pv-pending").hidden && /Made the heading blue/.test(document.querySelector("#pv-live-status").textContent)`)
	diffBtn := `[...document.querySelectorAll("#pv-pending button")].find((x) => /Diff/.test(x.textContent))`
	runJS(t, b, diffBtn+`.click(), true`)
	b.waitJS("the diff beside the page", `(() => { const d = document.querySelector("#pv-diff"), f = document.querySelector("#pv-frame"); if (d.hidden) return false; const dr = d.getBoundingClientRect(), fr = f.getBoundingClientRect(); return dr.left >= fr.right - 1 && dr.width > 200 && /\+h1 \{ color: blue; \}/.test(d.textContent) && /-h1 \{ color: red; \}/.test(d.textContent) && document.querySelector("#pv-diff-close").getAttribute("aria-label") === "Close"; })()`)
	runJS(t, b, `document.activeElement?.blur(), true`)
	b.do("press Esc", chromedp.KeyEvent(kb.Escape))
	b.waitJS("the diff closed, the preview still open", `document.querySelector("#pv-diff").hidden && !document.querySelector("#d-preview").hidden && !document.querySelector("#commit-detail").hidden`)

	// Commit…: a task, which reaches Review with the change on its branch.
	b.until("Commit…", `document.querySelector("#ask-sheet").open`, chromedp.Click(chromedp.CSS(`#pv-pending .btn.primary`)))
	runJS(t, b, `document.querySelector("#ask-input").value = "Blue heading", true`)
	b.until("commit it", `!document.querySelector("#ask-sheet").open`, chromedp.Click(chromedp.ID("ask-ok")))
	b.waitJS("the task made, the edits no longer pending", `/Task made/.test(document.querySelector(".toasts")?.textContent || "") && document.querySelector("#pv-pending").hidden`)
	var task struct {
		ID, Status string
		LiveCommit string `json:"live_commit"`
	}
	waitFor(t, nil, "the task in Review", func() bool {
		_, body := api.try("GET", "/api/projects/"+pid+"/todos", nil)
		var list []struct {
			ID, Title, Status string
			LiveCommit        string `json:"live_commit"`
		}
		if json.Unmarshal([]byte(body), &list) != nil {
			return false
		}
		for _, x := range list {
			if x.Title == "Blue heading" {
				task.ID, task.Status, task.LiveCommit = x.ID, x.Status, x.LiveCommit
			}
		}
		return task.Status == "review"
	})
	if code, diff := api.try("GET", "/api/todos/"+task.ID+"/diff", nil); code != http.StatusOK || !strings.Contains(diff, "+h1 { color: blue; }") || task.LiveCommit == "" {
		t.Fatalf("the task's diff: %d %s (live commit %q)", code, diff, task.LiveCommit)
	}
	if strings.Contains(readFile(t, h.calls), "task ") {
		t.Error("the live edits' task ran Claude")
	}

	// A phone: Ask for a change… from the actions menu.
	b.do("a phone's screen", chromedp.EmulateViewport(390, 844, chromedp.EmulatePortrait, chromedp.EmulateMobile, chromedp.EmulateTouch))
	b.waitJS("full screen", `(() => { const r = document.querySelector("#d-preview").getBoundingClientRect(); return Math.abs(r.width - innerWidth) < 2; })()`)
	b.until("the actions menu", `!!document.querySelector(".pop-menu")`, chromedp.Click(chromedp.ID("pv-fab")))
	runJS(t, b, `[...document.querySelectorAll(".pop-menu button")].find((x) => /Ask for a change/.test(x.textContent)).click(), true`)
	b.waitJS("the request box", `!document.querySelector("#pv-ask").hidden && document.querySelector("#pv-ask").getClientRects().length > 0`)
	runJS(t, b, `(() => { const ta = document.querySelector("#pv-ask-text"); ta.value = "make the heading purple"; ta.form.requestSubmit(); return true; })()`)
	b.waitJS("purple", `/purple/.test(window.__css?.css || "") && !document.querySelector("#pv-pending").hidden && document.querySelector("#pv-pending").getClientRects().length > 0`)
	b.waitJS("the reply, the run over", `/Made the heading purple/.test(document.querySelector("#pv-live-status").textContent) && !document.querySelector("#pv-pending .btn.primary").disabled`)
	b.waitJS("the bars fit a phone", `["#pv-ask", "#pv-pending"].every((s) => document.querySelector(s).getBoundingClientRect().height < 60)`)
	runJS(t, b, diffBtn+`.click(), true`)
	b.waitJS("the diff full screen, with Back", `(() => { const d = document.querySelector("#pv-diff").getBoundingClientRect(); return !document.querySelector("#pv-diff").hidden && Math.abs(d.width - innerWidth) < 2 && document.querySelector("#pv-diff-close").getClientRects().length > 0 && document.querySelector("#pv-diff-close").getAttribute("aria-label") === "Back"; })()`)
	b.until("Back", `document.querySelector("#pv-diff").hidden`, chromedp.Click(chromedp.ID("pv-diff-close")))

	// Stop asks first: the uncommitted change would go with the worktree.
	b.do("a wide screen", chromedp.EmulateViewport(1400, 900))
	b.until("Stop", `!!document.querySelector("dialog.sheet[open]") && /changed live/.test(document.querySelector("dialog.sheet[open]").textContent)`, chromedp.Click(chromedp.ID("pv-stop")))
	b.until("cancel", `!document.querySelector("dialog.sheet[open]")`, chromedp.Click(chromedp.CSS(`dialog.sheet[open] button[value="cancel"]:not(.icon-btn)`)))
	b.waitJS("still running", `document.querySelector("#d-preview").dataset.state === "live" && !document.querySelector("#pv-pending").hidden`)
	b.do("Stop", chromedp.Click(chromedp.ID("pv-stop")))
	b.until("discard and stop", `/isn't running/.test(document.querySelector("#pv-status").textContent)`, chromedp.Click(chromedp.CSS(`dialog.sheet[open] button[value="discard"]`)))
}

func jsString(s string) string { b, _ := json.Marshal(s); return string(b) }

func jsNum(f float64) string { b, _ := json.Marshal(f); return string(b) }

func readFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return string(b)
}
