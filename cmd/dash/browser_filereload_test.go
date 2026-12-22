package main

import (
	"context"
	"testing"

	"github.com/chromedp/chromedp"
)

// A file that changed on main since it was opened in the editor is loaded
// again with Reload on the refused save, or a click on it in the tree; both
// ask before unsaved changes go. Once a task saved from the editor is merged,
// the next edit is saved from the merged version.
func TestBrowserFileReload(t *testing.T) {
	chrome := needChrome(t)
	h := startRunnerHub(t)
	b := newBrowser(t, chrome)
	b.signIn(h)

	// The branch's file is this object: the test changes it as a merge would.
	b.waitJS("the file's requests answered here", `(() => {
		window.main = { blob: "b1", content: "one\n" };
		window.saves = [];
		const real = window.fetch;
		const json = (status, body) => new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } });
		window.fetch = async (u, o) => {
			const path = new URL(u, location.href).pathname;
			if (path.endsWith("/files")) return json(200, { files: ["a.txt"], local: [] });
			if (path.endsWith("/file")) return json(200, { path: "a.txt", size: main.content.length, ...main });
			if (!path.endsWith("/edits")) return real(u, o);
			const req = JSON.parse(o.body);
			if (req.blob !== main.blob) return json(409, { error: "a.txt changed on main since it was opened; reload it and edit again" });
			saves.push(req);
			return json(201, { id: "t1", title: "Edit a.txt" });
		};
		window.type = (v) => { const f = document.querySelector("#file-text"); f.value = v; f.dispatchEvent(new Event("input", { bubbles: true })); return true; };
		return true;
	})()`)
	holds := func(what, text string) {
		t.Helper()
		b.waitJS(what, `document.querySelector("#file-text").value === "`+text+`"`)
	}
	// answer presses the question's button until it closes: a click while the
	// sheet still slides in can miss.
	answer := func(button string) {
		t.Helper()
		b.clickTextUntil("#ask-sheet button", button, `!document.querySelector("#ask-sheet").open`)
	}
	save := func() {
		t.Helper()
		b.waitJS("Save as task on", `!document.querySelector("#file-save").disabled`)
		b.do("save", chromedp.Click(chromedp.ID("file-save")))
		b.waitJS("the task's name asked", `document.querySelector("#ask-sheet").open`)
		answer("Save as task")
	}
	asked := func() {
		t.Helper()
		b.waitJS("asked before the changes go", `document.querySelector("#ask-sheet").open && document.querySelector("#ask-title").textContent.startsWith("Reload a.txt")`)
	}

	b.until("the Files page", `!!document.querySelector("#file-tree .file-item")`, chromedp.Func(func(ctx context.Context, tg *chromedp.Target) error {
		_, err := chromedp.Evaluate[bool](`(document.querySelector('.menu-view[data-view="code"]').click(), true)`)(ctx, tg)
		return err
	}))
	// The tree may be drawn again under the click, as the project loads.
	b.clickTextUntil("#file-tree .file-item", "a.txt", `document.querySelector("#file-text").value === "one\n"`)

	// Refused: Reload loads main's version, once the question is answered.
	b.waitJS("an edit, and main moved on", `type("mine\n") && (main = { blob: "b2", content: "two\n" }, true)`)
	save()
	b.clickText("#toasts .toast-action", "Reload")
	asked()
	b.until("the question closed", `!document.querySelector("#ask-sheet").open`, chromedp.Click(chromedp.CSS(`#ask-sheet button[aria-label="Close"]`)))
	holds("the edit kept", `mine\n`)
	b.clickText("#file-tree .file-item", "a.txt")
	asked()
	answer("Reload")
	holds("main's version", `two\n`)

	// Without unsaved changes, a click loads it again at once.
	b.waitJS("main moved on", `(main = { blob: "b3", content: "three\n" }, true)`)
	b.clickText("#file-tree .file-item", "a.txt")
	holds("main's newer version", `three\n`)

	// A saved edit is merged: the next one starts from it.
	b.waitJS("an edit", `type("four\n")`)
	save()
	b.waitJS("saved", `saves.length === 1 && document.querySelector("#file-state").textContent === "Saved as a task"`)
	b.waitJS("merged, and edited again", `(main = { blob: "b4", content: "four\n" }, type("five\n"))`)
	save()
	b.waitJS("saved from the merged version", `saves.length === 2 && saves[1].blob === "b4" && saves[1].content === "five\n"`)
}
