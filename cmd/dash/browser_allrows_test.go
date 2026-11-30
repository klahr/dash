package main

import (
	"fmt"
	"net/http"
	"testing"

	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"
)

// On the all-projects board with Group by project, a click anywhere on a
// project row's head collapses the row, and again opens it; + keeps its own
// action. Collapsed, the head counts the row's tasks in each column, live,
// on a phone as on a wide screen, and a reload keeps the row collapsed.
func TestBrowserAllBoardRowCollapse(t *testing.T) {
	endToEnd(t)
	chrome := needChrome(t)
	h := startRunnerHub(t)
	pid := h.project.ID
	draft := func(title string) string {
		var td struct{ ID string }
		h.api.must("POST", "/api/projects/"+pid+"/todos", map[string]any{"title": title, "prompt": "Stay a draft"}, http.StatusCreated, &td)
		return td.ID
	}
	first := draft("Draft one")
	draft("Draft two")

	b := newBrowser(t, chrome)
	b.signIn(h)
	b.do("open All projects", chromedp.Navigate(h.base+"/all"))
	b.waitCard(first, "draft")
	b.until("Group by project", `document.querySelector("#board").classList.contains("swim")`, chromedp.Click(chromedp.CSS(`#all-group`)))

	row := fmt.Sprintf(`document.querySelector('#board .swimlane[data-project=%q]')`, pid)
	open := row + `?.querySelector(".swim-toggle")?.getAttribute("aria-expanded") === "true"`
	folded := row + `?.querySelector(".swim-toggle")?.getAttribute("aria-expanded") === "false"`
	b.waitJS("the open row: its total and its columns", `(() => {
		const r = `+row+`, t = r?.querySelector(".swim-toggle");
		if (!t) return false;
		const cols = document.getElementById(t.getAttribute("aria-controls"));
		return t.getAttribute("aria-expanded") === "true" && t.querySelector(".n").textContent === "2 tasks" &&
			cols && !cols.hidden && cols.closest(".swimlane") === r && r.querySelectorAll(".todo").length === 2 &&
			getComputedStyle(r.querySelector(".swim-head")).cursor === "pointer";
	})()`)
	shot(b, "all-board-row-open")

	// + adds a task in the project: it doesn't collapse the row.
	b.run("click +", row+`.querySelector(".swim-new").click(); true`)
	b.waitJS("New task open", `!!document.querySelector("dialog[open]")`)
	b.until("close New task", `!document.querySelector("dialog[open]")`, chromedp.KeyEvent(kb.Escape))
	b.waitJS("the row still open", open)

	// A click on the head itself, beside its title, collapses the row.
	b.run("click the head", row+`.querySelector(".swim-head").click(); true`)
	b.waitJS("the collapsed row: counts per column, no columns", `(() => {
		const r = `+row+`, t = r?.querySelector(".swim-toggle");
		const cols = t && document.getElementById(t.getAttribute("aria-controls"));
		return t?.getAttribute("aria-expanded") === "false" && t.querySelector(".n").textContent === "Drafts 2" &&
			cols?.hidden && !cols.offsetHeight && !r.querySelector(".todo, .col") &&
			getComputedStyle(t.querySelector(":scope > .ico")).transform !== "none";
	})()`)
	shot(b, "all-board-row-collapsed")

	// The counts follow the board, and a reload keeps the row collapsed.
	draft("Draft three")
	b.waitJS("a live count", row+`?.querySelector(".swim-toggle .n")?.textContent === "Drafts 3"`)
	b.reload()
	b.waitJS("still collapsed after a reload", folded+` && `+row+`.querySelector(".swim-toggle .n").textContent === "Drafts 3"`)

	// A phone: the collapsed head counts the same, and they fit (wrapping).
	b.do("a phone", chromedp.EmulateViewport(390, 844, chromedp.EmulatePortrait, chromedp.EmulateMobile, chromedp.EmulateTouch))
	b.waitJS("the collapsed head on a phone", `(() => {
		const r = `+row+`, head = r?.querySelector(".swim-head");
		return !!head && head.scrollWidth <= head.clientWidth && r.querySelector(".swim-toggle .n").textContent === "Drafts 3" &&
			r.querySelector(".swim-toggle").getAttribute("aria-expanded") === "false";
	})()`)
	shot(b, "all-board-row-collapsed-phone")

	// The keyboard: Enter on the head's button opens it, and the focus stays there.
	b.do("a wide screen", chromedp.EmulateViewport(1600, 1000))
	b.run("focus the head", row+`.querySelector(".swim-toggle").focus(); true`)
	b.do("press Enter", chromedp.KeyEvent(kb.Enter))
	b.waitJS("open again, focus kept", open+` && document.activeElement === `+row+`.querySelector(".swim-toggle") && `+row+`.querySelectorAll(".todo").length === 3`)
	b.do("press Space", chromedp.KeyEvent(" "))
	b.waitJS("collapsed by Space", folded)
}
