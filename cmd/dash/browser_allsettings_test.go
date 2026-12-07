package main

import (
	"fmt"
	"net/http"
	"testing"

	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"
)

// On the all-projects board a project's settings are reachable: the ⋮
// menu's Project settings… picks a project, and in Group by project each
// row's head has a settings button. Both open that project's settings on
// its own board.
func TestBrowserAllBoardProjectSettings(t *testing.T) {
	endToEnd(t)
	chrome := needChrome(t)
	h := startRunnerHub(t)
	pid := h.project.ID
	var td struct{ ID string }
	var proj struct{ Name string }
	h.api.must("GET", "/api/projects/"+pid, nil, http.StatusOK, &proj)
	h.api.must("POST", "/api/projects/"+pid+"/todos", map[string]any{"title": "Draft one", "prompt": "Stay a draft"}, http.StatusCreated, &td)

	b := newBrowser(t, chrome)
	b.signIn(h)
	settingsOpen := `document.querySelector("#settings-sheet")?.open && location.pathname.startsWith("/p/") && new URLSearchParams(location.search).get("sheet") === "settings"`
	openAll := func() {
		b.do("open All projects", chromedp.Navigate(h.base+"/all"))
		b.waitCard(td.ID, "draft")
	}

	// The ⋮ menu: Project settings… lists the projects; a pick opens its settings.
	openAll()
	b.waitJS("Project settings… in the menu, the one project's items hidden", `!document.querySelector("#pm-all").hidden && document.querySelector("#pm-project").hidden`)
	b.run("open the menu", `document.querySelector("#project-menu").open = true; true`)
	b.run("click Project settings…", `document.querySelector("#pm-all-settings").click(); true`)
	b.waitJS("the projects listed", `[...document.querySelectorAll(".pop-menu [role=menuitem]")].some((el) => el.textContent.includes(`+fmt.Sprintf("%q", proj.Name)+`))`)
	shot(b, "all-board-settings-menu")
	b.run("pick the project", `[...document.querySelectorAll(".pop-menu [role=menuitem]")].find((el) => el.textContent.includes(`+fmt.Sprintf("%q", proj.Name)+`)).click(); true`)
	b.waitJS("its settings open", settingsOpen)
	b.until("close the settings", `!document.querySelector("#settings-sheet").open`, chromedp.KeyEvent(kb.Escape))

	// Group by project: the row head's settings button.
	openAll()
	b.until("Group by project", `document.querySelector("#board").classList.contains("swim")`, chromedp.Click(chromedp.CSS(`#all-group`)))
	row := fmt.Sprintf(`document.querySelector('#board .swimlane[data-project=%q]')`, pid)
	b.waitJS("the row's settings button", row+`?.querySelector(".swim-settings")?.getAttribute("aria-label")?.endsWith("Project settings")`)
	b.run("click settings", row+`.querySelector(".swim-settings").click(); true`)
	b.waitJS("its settings open", settingsOpen)
}
