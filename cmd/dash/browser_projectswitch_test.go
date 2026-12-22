package main

import (
	"fmt"
	"net/http"
	"testing"

	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"
)

// A new task's draft on the all-projects board keeps the project picked for
// it, in the quick sheet and the full form, whatever they would start on
// when opened again. When that project is gone, they ask for one and file
// nothing until it is picked.
func TestBrowserAllBoardDraftKeepsProject(t *testing.T) {
	endToEnd(t)
	chrome := needChrome(t)
	h := startRunnerHub(t)
	app := h.project.ID
	var shop, td struct{ ID string }
	h.api.must("POST", "/api/projects", map[string]any{"name": "shop", "remote_url": "https://example.com/shop.git", "runs_on": []string{"any"}}, http.StatusCreated, &shop)
	h.api.must("POST", "/api/projects/"+app+"/todos", map[string]any{"title": "Draft one", "prompt": "Stay a draft"}, http.StatusCreated, &td)

	b := newBrowser(t, chrome)
	b.signIn(h)
	b.do("open All projects", chromedp.Navigate(h.base+"/all"))
	b.waitCard(td.ID, "draft")

	for _, form := range []struct {
		name, sheet, field, project, draft string
		open                               chromedp.Action[chromedp.Void]
	}{
		{"quick", "#quick-sheet", "#quick-rows .quick-row", "#quick-project", "dash.draft.quick/*all", chromedp.Click(chromedp.ID("new-todo"))},
		{"full", "#todo-sheet", "#todo-form input[name=title]", "#todo-form select[name=project]", "dash.draft./new", chromedp.KeyEvent("N")},
	} {
		text := "Only for shop, " + form.name
		isOpen := fmt.Sprintf(`document.querySelector(%q).open`, form.sheet)
		picked := fmt.Sprintf(`document.querySelector(%q).selectedOptions[0]?.textContent.split(" · ")[0]`, form.project)
		holds := fmt.Sprintf(`%s && document.querySelector(%q).value === %q`, isOpen, form.field, text)
		pick := func(name string) {
			t.Helper()
			b.run("pick "+name, fmt.Sprintf(`(() => {
				const s = document.querySelector(%q);
				s.value = [...s.options].find((o) => o.textContent.split(" · ")[0] === %q).value;
				s.dispatchEvent(new Event("change", { bubbles: true }));
				return true;
			})()`, form.project, name))
		}
		shut := func() {
			t.Helper()
			b.until("close the "+form.name+" form", `!`+isOpen, chromedp.KeyEvent(kb.Escape))
		}
		// New task starts on app: the last project used.
		b.run("app used last", fmt.Sprintf(`localStorage.setItem("dash.allNewProject", %q); true`, app))

		b.until("open the "+form.name+" form", isOpen, form.open)
		b.waitJS("it starts on app", picked+` === "app"`)
		b.typeInto("write a task", form.field, text)
		pick("shop")
		shut()
		b.until("open it again", isOpen, form.open)
		b.waitJS("the text and its project back", holds+` && `+picked+` === "shop"`)
		shut()

		if form.name == "full" {
			// Opened again in the same task as the close, before its event and the autosave.
			b.until("open it to close and open at once", isOpen, form.open)
			pick("app")
			b.run("pick shop, close, open", `import("/app/todos.js").then((m) => {
				const f = document.querySelector("#todo-form"), sheet = document.querySelector("#todo-sheet");
				f.project.value = [...f.project.options].find((o) => o.textContent.startsWith("shop")).value;
				f.project.dispatchEvent(new Event("change", { bubbles: true }));
				sheet.close();
				m.openTodoForm();
				window.reopened = f.project.selectedOptions[0].textContent;
			}); true`)
			b.waitJS("the project picked last is kept", holds+` && window.reopened?.startsWith("shop")`)
			shut()
		}

		// The draft's project is gone (once the close, which saves it, is handled).
		b.frames()
		b.run("a draft of a project that is gone", fmt.Sprintf(`(() => {
			const d = JSON.parse(localStorage.getItem(%[1]q));
			d.project = "gone";
			localStorage.setItem(%[1]q, JSON.stringify(d));
			return true;
		})()`, form.draft))
		b.until("open it once more", isOpen, form.open)
		b.waitJS("it asks for a project", holds+` && `+picked+` === "Pick a project…"`)
		b.run("save without one", fmt.Sprintf(`document.querySelector(%q).click(); true`, form.sheet+" button[value=draft]"))
		b.waitJS("it says to pick one", `[...document.querySelectorAll(".toast")].some((e) => e.textContent.includes("Select a project first"))`)
		b.waitJS("the form still open, on its Project", holds+fmt.Sprintf(` && document.activeElement === document.querySelector(%q)`, form.project))
		pick("shop")
		b.run("save it", fmt.Sprintf(`document.querySelector(%q).click(); true`, form.sheet+" button[value=draft]"))
		b.waitJS("the draft forgotten", fmt.Sprintf(`!%s && localStorage.getItem(%q) === null`, isOpen, form.draft))
		b.waitJS("the task saved in shop", fmt.Sprintf(`localStorage.getItem("dash.allNewProject") === %q`, shop.ID))
	}
	b.waitJS("both tasks on the board", `document.querySelectorAll('#board .todo[data-id]').length === 3`)
	for pid, want := range map[string]int{app: 1, shop.ID: 2} {
		var todos []todo
		h.api.must("GET", "/api/projects/"+pid+"/todos", nil, http.StatusOK, &todos)
		if len(todos) != want {
			t.Errorf("project %s has %d tasks, want %d: %+v", pid, len(todos), want, todos)
		}
	}
}

// Select ends when another project, or the all-projects board, opens: there
// Select all and Queue would take every project's drafts.
func TestBrowserSwitchProjectEndsSelect(t *testing.T) {
	endToEnd(t)
	chrome := needChrome(t)
	h := startRunnerHub(t)
	var one, two struct{ ID string }
	h.api.must("POST", "/api/projects/"+h.project.ID+"/todos", map[string]any{"title": "Draft one", "prompt": "One"}, http.StatusCreated, &one)
	h.api.must("POST", "/api/projects/"+h.project.ID+"/todos", map[string]any{"title": "Draft two", "prompt": "Two"}, http.StatusCreated, &two)
	b := newBrowser(t, chrome)
	b.signIn(h)
	b.waitCard(one.ID, "draft")
	b.waitCard(two.ID, "draft")

	const picking = `(!document.querySelector("#combine-bar").hidden || document.body.classList.contains("picking"))`
	b.until("Select", picking, chromedp.Click(chromedp.CSS(`#board .col[data-lane="draft"] .select-drafts`)))
	b.until("open All projects", `location.pathname === "/all"`, chromedp.Click(chromedp.CSS(`#side-project-list .side-all .side-project`)))
	b.waitCard(one.ID, "draft")
	b.waitJS("no selection bar on All projects", `!`+picking)
	b.clickTextUntil(`#side-project-list li:not(.side-all) .side-project`, "app", `location.pathname.startsWith("/p/")`)
	b.waitCard(one.ID, "draft")
	b.waitJS("nor back in the project", `!`+picking)
}

// Undo of a deleted diff comment, pressed after another project opened, adds
// it back to its own task, on that project's computer, and leaves the task
// off the other project's board.
func TestBrowserUndoCommentAfterSwitch(t *testing.T) {
	endToEnd(t)
	chrome := needChrome(t)
	h := startRunnerHub(t)
	var web, td struct{ ID string }
	// web is the runner's own project: its calls go to another computer.
	h.api.must("POST", "/peer/laptop/api/projects", map[string]any{"name": "web"}, http.StatusCreated, &web)
	h.api.must("POST", "/api/projects/"+h.project.ID+"/todos", map[string]any{"title": "Commented", "prompt": "Add a done file", "enqueue": true}, http.StatusCreated, &td)
	waitStatus(t, h.api, "/api/todos/"+td.ID, "review", func(x todo) bool { return x.Status == "review" })
	h.api.must("POST", "/api/todos/"+td.ID+"/comments", map[string]any{"file": "done-by-runner.txt", "side": "new", "line": 1, "code": "x", "text": "Say it louder"}, http.StatusOK, nil)
	comments := func() int {
		var x struct{ Comments []struct{ Text string } }
		h.api.must("GET", "/api/todos/"+td.ID, nil, http.StatusOK, &x)
		return len(x.Comments)
	}

	b := newBrowser(t, chrome)
	b.signIn(h)
	b.waitCard(td.ID, "review")
	b.openTask(td.ID)
	b.do("show the changes", chromedp.Click(chromedp.CSS(`.pane-tabs button[data-pane=diff]`)))
	del := `#d-diff .comment button[aria-label^="Delete comment"]`
	b.waitJS("the comment", fmt.Sprintf(`!!document.querySelector(%q)`, del))
	// The toast's Undo goes after a few seconds: keep its button to press later.
	b.run("delete it", fmt.Sprintf(`document.querySelector(%q).click(); true`, del))
	b.waitJS("Undo offered", `[...document.querySelectorAll(".toast")].some((e) => e.textContent.includes("Comment deleted") && e.querySelector(".toast-action"))`)
	if n := comments(); n != 0 {
		t.Fatalf("%d comments after the delete, want none", n)
	}
	b.run("note where Undo's request goes", `(() => {
		const real = window.fetch;
		window.fetch = async (u, o) => {
			const res = await real(u, o);
			if (o?.method === "POST" && String(u).endsWith("/comments")) setTimeout(() => { window.undone = String(u) + " " + res.status; }, 100);
			return res;
		};
		return true;
	})()`)
	b.run("open web", `[...document.querySelectorAll("#side-project-list li:not(.side-all) .side-project")].find((e) => e.textContent.includes("web")).click(); true`)
	b.waitJS("web shown", fmt.Sprintf(`location.pathname.startsWith("/p/%s@laptop/")`, web.ID))
	b.run("Undo", `[...document.querySelectorAll(".toast")].find((e) => e.textContent.includes("Comment deleted")).querySelector(".toast-action").click(); true`)
	b.waitJS("the comment sent to its task's computer", fmt.Sprintf(`window.undone === "/api/todos/%s/comments 200"`, td.ID))
	if n := comments(); n != 1 {
		t.Errorf("%d comments after Undo, want 1", n)
	}
	b.waitJS("the task not on web's board", fmt.Sprintf(`!document.querySelector(%q)`, cardSel(td.ID)))
}
