package main

import (
	"fmt"
	"net/http"
	"testing"

	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"
)

// What is drawn again as events come keeps the keyboard's place, and what
// was opened: the Scans sheet during a run, a question card as another
// request comes and goes, and Planning's board tabs under the arrows.
func TestBrowserRedrawKeepsFocus(t *testing.T) {
	endToEnd(t)
	chrome := needChrome(t)
	h := startRunnerHub(t)
	h.api.must("POST", "/api/planning/boards", map[string]any{"name": "Mobile"}, http.StatusCreated, nil)
	b := newBrowser(t, chrome)
	b.signIn(h)

	// The Scans sheet, with a run going and an earlier report with an answer.
	b.topMenu("pm-scans", `document.querySelector("#scans-sheet").open && document.querySelector('[data-scan="security"] .scan-more')`)
	b.run("the page's modules", `Promise.all(["scans", "state", "review"].map((m) => import("/app/" + m + ".js"))).then(([s, st, r]) => { window.e2e = { s, st, r }; }); true`)
	b.waitJS("the modules", `!!window.e2e && window.e2e.s.scans.loaded`)
	b.run("focus Details", `document.querySelector('[data-scan="security"] .scan-more').focus(); true`)
	b.do("press Details", chromedp.KeyEvent(kb.Enter))
	b.waitJS("the details open, the focus still on Details", `!!document.querySelector('[data-scan="security"] .scan-details') &&
		document.activeElement.matches('[data-scan="security"] .scan-more[aria-expanded=true]')`)
	b.run("a scan going", `(() => {
		const { scans, onScanRun } = e2e.s, at = new Date().toISOString();
		const s = scans.list.find((x) => x.name === "security");
		s.last_run = { id: "old", scan: "security", status: "succeeded", trigger: "manual", started_at: "2026-01-01T10:00:00Z", finished_at: "2026-01-01T10:01:00Z", findings: 0, answer: "line\n".repeat(200) };
		e2e.event = (more) => onScanRun({ data: { id: "new", scan: "security", status: "running", trigger: "manual", started_at: at, findings: 0, ...more } });
		e2e.event({});
		document.querySelector('[data-run="old"] .scan-answer summary').focus();
		return true;
	})()`)
	b.do("open the answer", chromedp.KeyEvent(kb.Enter))
	const kept = `(() => { const d = document.querySelector('[data-run="old"] .scan-answer');
		return d.open && document.activeElement === d.querySelector("summary") && d.querySelector("pre").scrollTop === 50; })()`
	b.waitJS("the answer open", `document.querySelector('[data-run="old"] .scan-answer').open`)
	b.run("scroll it", `document.querySelector('[data-run="old"] .scan-answer pre').scrollTop = 50; e2e.card = document.querySelector('[data-scan="security"]'); true`)
	b.run("a step of the run", `e2e.event({ activity: "Reading main.go" }); true`)
	b.waitJS("only the status line changed", `document.querySelector('[data-scan="security"]') === e2e.card &&
		e2e.card.querySelector(".scan-line").textContent === "Running… Reading main.go" && `+kept)
	b.frames() // the answer's toggle event is handled
	b.run("draw it all again", `e2e.s.renderScans(); true`)
	b.waitJS("the answer still open, focused and scrolled", `document.querySelector('[data-scan="security"]') !== e2e.card && `+kept)
	// Run now is busy until the run starts; then its card's button has the focus.
	const card = `[data-scan="dead-code"]`
	b.run("focus Run now", `document.querySelector('`+card+` [data-focus=run]').focus(); true`)
	b.do("press Run now", chromedp.KeyEvent(kb.Enter))
	b.waitJS("it ran, the focus still on the button", `document.querySelector('`+card+` .scan-line').textContent !== "Never run" &&
		document.activeElement.matches('`+card+` [data-focus=run]')`)
	b.run("close the sheet", `document.querySelector("#scans-sheet").close(); true`)

	// A question being answered, as other requests come and go.
	b.run("a question", `(() => {
		const { state } = e2e.st, pid = state.project.id;
		e2e.q = { id: "q1", project_id: pid, tool: "AskUserQuestion", input: { questions: [{ question: "Which?", options: [{ label: "A" }] }] } };
		e2e.p = { id: "p0", project_id: pid, tool: "Bash", input: { command: "ls" } };
		e2e.show = (...ps) => { state.perms = ps; e2e.r.renderPerms(); };
		e2e.show(e2e.q);
		document.querySelector("#perm-banner .ask-other-text").focus();
		return true;
	})()`)
	b.do("type", chromedp.KeyEvent("ab"))
	b.run("a request before it, and after", `e2e.show(e2e.p, e2e.q); e2e.show(e2e.p, e2e.q, { ...e2e.p, id: "p2" }); true`)
	b.do("type on", chromedp.KeyEvent("yX"))
	b.run("the first is answered", `e2e.show(e2e.q, { ...e2e.p, id: "p2" }); true`)
	b.do("type more", chromedp.KeyEvent("c"))
	b.waitJS("all of it in the field", `document.activeElement.matches("#perm-banner .ask-other-text") && document.activeElement.value === "abyXc" &&
		document.querySelectorAll("#perm-banner .perm").length === 2`)
	b.run("the order changes", `e2e.show({ ...e2e.p, id: "p2" }, e2e.q); e2e.show(e2e.q, { ...e2e.p, id: "p2" }); true`)
	b.waitJS("still focused", `document.activeElement.matches("#perm-banner .ask-other-text")`)
	b.run("a request focused", `document.querySelector("#perm-banner div.perm .allow").focus(); e2e.show(e2e.p, e2e.q, { ...e2e.p, id: "p2" }); true`)
	b.waitJS("the focus on the same request's Allow", `document.activeElement === document.querySelectorAll("#perm-banner .perm")[2].querySelector(".allow")`)
	b.run("none left", `e2e.show(); true`)

	// The arrows go on from tab to tab.
	b.until("open Planning", `document.querySelectorAll("#view-planning.active .pl-board-tab").length === 3`,
		chromedp.Click(chromedp.CSS(`.nav > button[data-view=planning]`)))
	b.run("focus the board shown", `document.querySelector("#pl-boards [aria-selected=true]").focus(); true`)
	on := func(name string) string {
		return fmt.Sprintf(`document.activeElement.matches("#pl-boards [aria-selected=true]") && document.activeElement.textContent === %q`, name)
	}
	for _, k := range []struct{ what, key, tab string }{
		{"Right", kb.ArrowRight, "Mobile"}, {"Right again", kb.ArrowRight, "All boards"},
		{"End", kb.End, "Mobile"}, {"Home", kb.Home, "All boards"}, {"Right from there", kb.ArrowRight, "Main"},
	} {
		b.do(k.what, chromedp.KeyEvent(k.key))
		b.waitJS(k.what+" focuses "+k.tab, on(k.tab))
	}
	b.do("F2", chromedp.KeyEvent(kb.F2))
	b.waitJS("F2 renames it", `document.activeElement.matches(".pl-board-input") && document.activeElement.value === "Main"`)
}
