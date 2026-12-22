package main

import (
	"net/http"
	"testing"

	"github.com/chromedp/chromedp"
)

// Delete task… in the ⋯ menu closes the deleted task only: another task
// opened before the request finishes stays open, with the edit under way.
func TestBrowserDeleteKeepsOtherTaskOpen(t *testing.T) {
	chrome := needChrome(t)
	h := startRunnerHub(t)
	api, pid := h.api, h.project.ID
	b := newBrowser(t, chrome)
	b.signIn(h)

	var gone, kept struct{ ID string }
	api.must("POST", "/api/projects/"+pid+"/todos", map[string]any{"title": "Delete me", "prompt": "One"}, http.StatusCreated, &gone)
	api.must("POST", "/api/projects/"+pid+"/todos", map[string]any{"title": "Keep me", "prompt": "Two"}, http.StatusCreated, &kept)
	b.waitCard(gone.ID, "draft")
	b.waitCard(kept.ID, "draft")

	// The answer to the delete is held back until the test lets it through.
	b.waitJS("the delete's answer held", `(() => {
		const real = window.fetch;
		window.fetch = async (u, o) => {
			const res = await real(u, o);
			if (o?.method === "DELETE") await new Promise((ok) => { window.letDelete = ok; });
			return res;
		};
		return true;
	})()`)
	b.openTask(gone.ID)
	b.until("open ⋯", `!!document.querySelector(".pop-menu")`, chromedp.Click(chromedp.ID("d-more")))
	b.clickText(".pop-menu button", "Delete task…")
	b.waitJS("the question", `document.querySelector("#ask-sheet").open`)
	b.clickText("#ask-sheet button", "Delete")
	b.waitJS("the task deleted, its answer held", `!!window.letDelete && !document.querySelector('`+cardSel(gone.ID)+`')`)

	b.openTask(kept.ID)
	b.until("edit the title", `!document.querySelector("#d-title-input").hidden`, chromedp.Click(chromedp.ID("d-title")))
	b.do("type", chromedp.KeyEvent("Half typed"))
	b.waitJS("the answer let through", `(window.letDelete(), true)`)
	b.waitJS("the toast", `[...document.querySelectorAll("#toasts .toast")].some((e) => e.textContent.includes("Task deleted"))`)
	b.waitJS("the other task open, its edit kept", `!document.querySelector("#detail").hidden && !document.querySelector("#detail").classList.contains("closing") &&
		!document.querySelector("#d-title-input").hidden && document.querySelector("#d-title-input").value === "Half typed"`)
}
