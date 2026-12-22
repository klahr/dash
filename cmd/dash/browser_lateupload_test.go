package main

import (
	"fmt"
	"net/http"
	"testing"

	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"
)

// A file still uploading isn't lost when the edit it was added to moves on:
// Undo after cancelling the inline edit, Full editor…, closing the task form
// (opened again before the upload is done, or after) and Undo after Clear
// all have it.
func TestBrowserLateUpload(t *testing.T) {
	endToEnd(t)
	chrome := needChrome(t)
	h := startRunnerHub(t)
	api, pid := h.api, h.project.ID
	b := newBrowser(t, chrome)
	b.signIn(h)

	var task struct{ ID string }
	api.must("POST", "/api/projects/"+pid+"/todos", map[string]any{"title": "Look at this", "prompt": "See the file"}, http.StatusCreated, &task)
	b.waitCard(task.ID, "draft")
	b.openTask(task.ID)
	b.hideTips()

	// Uploads wait until the test lets them through.
	runJS(t, b, `(() => {
		const real = window.fetch;
		window.held = [];
		window.fetch = async (u, o) => {
			if (o?.method === "POST" && String(u).includes("/api/uploads?")) await new Promise((ok) => window.held.push(ok));
			return real(u, o);
		};
		window.dropFile = (sel, name) => {
			const dt = new DataTransfer();
			dt.items.add(new File(["hello"], name, { type: "text/plain" }));
			document.querySelector(sel).dispatchEvent(new DragEvent("drop", { dataTransfer: dt, bubbles: true, cancelable: true }));
		};
		return true;
	})()`)
	drop := func(sel, name string) {
		t.Helper()
		runJS(t, b, fmt.Sprintf(`window.dropFile(%q, %q), true`, sel, name))
		b.waitJS(name+" uploading", `window.held.length === 1`)
	}
	release := func() { t.Helper(); runJS(t, b, `window.held.splice(0).forEach((ok) => ok()), true`) }
	files := func(box, want string) string {
		return fmt.Sprintf(`!document.querySelector("%[1]s .uploading") && [...document.querySelectorAll("%[1]s .chip-name")].map((e) => e.textContent).join() === %[2]q`, box, want)
	}
	uploading := func(box string) string { return fmt.Sprintf(`!!document.querySelector("%s .uploading")`, box) }
	const (
		inline = "#d-prompt-attach"
		form   = "#todo-attach"
		open   = `document.querySelector("#todo-sheet").open`
	)
	openForm := func() {
		t.Helper()
		b.until("open ⋯", `!!document.querySelector(".pop-menu")`, chromedp.Click(chromedp.ID("d-more")))
		b.clickText(".pop-menu button", "Edit in the full form")
		b.waitJS("the task form", open)
	}
	closeForm := func() {
		t.Helper()
		b.until("close the form", `!`+open, chromedp.KeyEvent(kb.Escape))
	}

	// Cancel, then Undo: the file is the only change.
	b.until("edit the instructions", `!document.querySelector("#d-prompt-edit").hidden`, chromedp.Evaluate[chromedp.Void](`document.querySelector("#d-prompt .edit-prompt").click()`))
	drop("#d-prompt-edit", "one.txt")
	b.until("cancel", `document.querySelector("#d-prompt-edit").hidden`, chromedp.Click(chromedp.ID("d-prompt-cancel")))
	b.clickText("#toasts .toast button", "Undo")
	b.waitJS("still uploading after Undo", `!document.querySelector("#d-prompt-edit").hidden && `+uploading(inline))

	// Full editor… while it still uploads.
	b.until("the full editor", open, chromedp.Click(chromedp.ID("d-prompt-full")))
	b.waitJS("still uploading in the form", uploading(form))
	release()
	b.waitJS("the file in the form", files(form, "one.txt"))

	// Close the form during an upload and open it again before it is done.
	drop("#todo-sheet", "two.txt")
	closeForm()
	openForm()
	b.waitJS("still uploading in the form opened again", uploading(form))
	// Close it once more: now the upload ends while the form is closed.
	closeForm()
	release()
	b.waitJS("the file in the stored draft", `Object.entries(localStorage).some(([k, v]) => k.startsWith("dash.draft.") && v.includes("two.txt"))`)
	openForm()
	b.waitJS("both files in the form", files(form, "one.txt,two.txt"))
	b.until("save", `!`+open, chromedp.Click(chromedp.CSS(`#todo-form button[value=draft]`)))
	var td struct{ Attachments []struct{ Name string } }
	waitFor(t, nil, "both files saved", func() bool {
		api.must("GET", "/api/todos/"+task.ID, nil, http.StatusOK, &td)
		return len(td.Attachments) == 2 && td.Attachments[0].Name == "one.txt" && td.Attachments[1].Name == "two.txt"
	})

	// A file is all that changed: it still makes a draft.
	openForm()
	drop("#todo-sheet", "three.txt")
	closeForm()
	b.waitJS("the draft said to be kept", `[...document.querySelectorAll("#toasts .toast")].some((e) => e.textContent.includes("Your draft is kept"))`)
	release()
	b.waitJS("the file in the stored draft", `Object.entries(localStorage).some(([k, v]) => k.startsWith("dash.draft.") && v.includes("three.txt"))`)
	openForm()
	b.waitJS("all three in the form", files(form, "one.txt,two.txt,three.txt"))
	closeForm()

	// Clear, then Undo, in a new task's form.
	b.until("open the new task sheet", `document.querySelector("#quick-sheet").open`, chromedp.Click(chromedp.ID("new-todo")))
	b.moreOptions("open the full form")
	drop("#todo-sheet", "four.txt")
	b.until("clear", `!(`+uploading(form)+`)`, chromedp.Click(chromedp.ID("todo-clear")))
	b.clickText("#toasts .toast button", "Undo")
	b.waitJS("still uploading after Undo", uploading(form))
	release()
	b.waitJS("the file back", files(form, "four.txt"))
}

// Build on goes back to what is saved when the question about running
// another member's task as yours too is cancelled.
func TestBrowserBuildOnCancelled(t *testing.T) {
	endToEnd(t)
	chrome := needChrome(t)
	h := startRunnerHub(t)
	api, pid := h.api, h.project.ID

	var base, wait, theirs struct{ ID string }
	api.must("POST", "/api/projects/"+pid+"/todos", map[string]any{"title": "Lay the ground", "prompt": "add a done file", "enqueue": true}, http.StatusCreated, &base)
	waitStatus(t, api, "/api/todos/"+base.ID, "review", nil)
	api.must("POST", "/api/todos/"+base.ID+"/approve", nil, http.StatusAccepted, nil)
	waitStatus(t, api, "/api/todos/"+base.ID, "merged", nil)
	api.must("POST", "/api/projects/"+pid+"/todos", map[string]any{"title": "Not yet", "prompt": "Stay a draft"}, http.StatusCreated, &wait)

	var me struct{ Org struct{ ID int64 } }
	api.must("GET", "/api/me", nil, http.StatusOK, &me)
	var inv struct{ Token string }
	api.must("POST", fmt.Sprintf("/api/orgs/%d/invitations", me.Org.ID), map[string]any{"email": "ana@example.com", "password": h.password}, http.StatusCreated, &inv)
	ana := newClient(t, h.base)
	ana.must("POST", "/api/invitations/register", map[string]any{"token": inv.Token, "username": "ana", "password": "another-long-password"}, http.StatusCreated, nil)
	// Queued, and waiting for the draft.
	ana.must("POST", "/api/projects/"+pid+"/todos", map[string]any{"title": "Ana's", "prompt": "Later", "depends_on": []string{wait.ID}, "enqueue": true}, http.StatusCreated, &theirs)

	b := newBrowser(t, chrome)
	b.signIn(h)
	b.waitCard(theirs.ID, "queued")
	b.openTask(theirs.ID)
	const sel = `document.querySelector("#d-meta-edit .meta-buildon")`
	b.waitJS("Build on, unset", sel+`?.value === ""`)
	runJS(t, b, fmt.Sprintf(`(() => { const s = %s; s.focus(); s.value = %q; return s.dispatchEvent(new Event("change")); })()`, sel, base.ID))
	b.waitJS("the question", `document.querySelector("#ask-sheet").open && document.querySelector("#ask-sheet").textContent.includes("as yours too?")`)
	b.until("cancel it", `!document.querySelector("#ask-sheet").open`, chromedp.KeyEvent(kb.Escape))
	b.waitJS("Build on back to unset", sel+`.value === ""`)
}
