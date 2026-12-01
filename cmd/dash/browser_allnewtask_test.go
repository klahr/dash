package main

import (
	"fmt"
	"net/http"
	"testing"

	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"
)

// On the all-projects board, New task's Project starts on the project the open
// chat pane shows, ahead of the last one used; General, a closed pane, or the
// phone's board (the chat page closed) fall back to the last one used, and a
// swimlane's + still picks its own project.
func TestBrowserAllBoardNewTaskChatProject(t *testing.T) {
	endToEnd(t)
	chrome := needChrome(t)
	h := startRunnerHub(t)
	app := h.project.ID
	var shop struct{ ID string }
	h.api.must("POST", "/api/projects", map[string]any{"name": "shop", "remote_url": "https://example.com/shop.git", "runs_on": []string{"any"}}, http.StatusCreated, &shop)
	var td struct{ ID string }
	h.api.must("POST", "/api/projects/"+app+"/todos", map[string]any{"title": "Draft one", "prompt": "Stay a draft"}, http.StatusCreated, &td)

	b := newBrowser(t, chrome)
	b.signIn(h)
	b.do("open All projects", chromedp.Navigate(h.base+"/all"))
	b.waitCard(td.ID, "draft")
	// app was used last for New task; the chat's project tab is on shop.
	b.run("the stored picks", fmt.Sprintf(`localStorage.setItem("dash.allNewProject", %q); localStorage.setItem("dash.allChat", %q); true`, app, shop.ID))
	b.reload()
	b.waitCard(td.ID, "draft")

	picked := `document.querySelector("#quick-project").value`
	newTask := func(what, want string) {
		t.Helper()
		b.until("open New task", `document.querySelector("#quick-project-field") && !document.querySelector("#quick-project-field").hidden && !!document.querySelector("dialog[open]")`,
			chromedp.Click(chromedp.CSS(`#new-todo`)))
		b.waitJS(what, fmt.Sprintf(`%s === %q`, picked, want))
		b.until("close New task", `!document.querySelector("dialog[open]")`, chromedp.KeyEvent(kb.Escape))
	}

	newTask("chat closed: the last one used", app)
	b.topMenu("pc-open", `!document.querySelector("#chat-pane").hidden`)
	b.waitJS("the chat on shop", `document.querySelector('#chat-tabs [aria-selected="true"]')?.textContent.includes("shop")`)
	newTask("chat on shop: shop", shop.ID)
	shot(b, "all-board-new-task-chat-project")

	// A swimlane's + picks its own project.
	b.until("Group by project", `document.querySelector("#board").classList.contains("swim")`, chromedp.Click(chromedp.CSS(`#all-group`)))
	b.run("click app's +", fmt.Sprintf(`document.querySelector('#board .swimlane[data-project=%q] .swim-new').click(); true`, app))
	b.waitJS("+ picks app", fmt.Sprintf(`!!document.querySelector("dialog[open]") && %s === %q`, picked, app))
	b.until("close New task", `!document.querySelector("dialog[open]")`, chromedp.KeyEvent(kb.Escape))

	// General: no project, so the last one used.
	b.run("show General", `[...document.querySelectorAll("#chat-tabs .chat-pane-tab-btn")].find((x) => x.textContent.includes("General")).click(); true`)
	b.waitJS("General shown", `document.querySelector('#chat-tabs [aria-selected="true"]')?.textContent.includes("General")`)
	newTask("chat on General: the last one used", app)

	// A phone: the chat is a page of its own, closed again on the board.
	b.run("back to the project tab", `[...document.querySelectorAll("#chat-tabs .chat-pane-tab-btn")].find((x) => x.textContent.includes("shop")).click(); true`)
	b.do("a phone", chromedp.EmulateViewport(390, 844, chromedp.EmulatePortrait, chromedp.EmulateMobile, chromedp.EmulateTouch))
	b.waitJS("the chat page on a phone", `!document.querySelector("#chat-pane").hidden && document.querySelector(".app").classList.contains("chat-open")`)
	b.until("the chat page closed", `document.querySelector("#chat-pane").hidden`, chromedp.Click(chromedp.CSS(`.nav [data-view=board]`)))
	newTask("phone board: the last one used", app)
	shot(b, "all-board-new-task-phone")
}
