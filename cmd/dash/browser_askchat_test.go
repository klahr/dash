package main

import (
	"fmt"
	"net/http"
	"testing"

	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"
)

// A canned question (a task's Review with Claude, the palette's Ask) goes to
// its chat without the composer: what is written and attached there, and its
// Rework mode, stay. The chat's socket is a fake.
func TestBrowserAskKeepsComposer(t *testing.T) {
	endToEnd(t)
	chrome := needChrome(t)
	h := startRunnerHub(t)
	b := newBrowser(t, chrome)
	b.signIn(h)
	var td struct{ ID string }
	h.api.must("POST", "/api/projects/"+h.project.ID+"/todos", map[string]any{"title": "Review me", "prompt": "Add a done file", "enqueue": true}, http.StatusCreated, &td)
	waitStatus(t, h.api, "/api/todos/"+td.ID, "review", nil)
	b.waitCard(td.ID, "review")

	runJS(t, b, `(() => {
		const Real = window.WebSocket;
		const sent = window.__sent = [];
		class Fake {
			readyState = 0;
			constructor() { setTimeout(() => { this.readyState = 1; this.opened?.forEach((f) => f()); }, 20); }
			addEventListener(kind, f) { if (kind === "open") (this.opened ??= []).push(f); }
			send(m) { sent.push(JSON.parse(m)); }
			close() { this.readyState = 3; }
		}
		window.WebSocket = function (url, ...rest) { return String(url).includes("/ws/chat") ? new Fake() : new Real(url, ...rest); };
		return true;
	})()`)
	// draft writes text in a chat's box and attaches a file; kept says both are still there.
	draft := func(form, text string) {
		t.Helper()
		runJS(t, b, fmt.Sprintf(`(() => {
			const q = document.querySelector(%q + " textarea"), data = new DataTransfer();
			q.value = %q; q.dispatchEvent(new Event("input"));
			data.items.add(new File(["notes"], "notes.txt", { type: "text/plain" }));
			q.dispatchEvent(new ClipboardEvent("paste", { clipboardData: data, cancelable: true }));
			return true;
		})()`, form, text))
		b.waitJS("the file attached", fmt.Sprintf(`document.querySelector(%q + " .attach").textContent.includes("notes.txt") && !document.querySelector(%q + " .uploading")`, form, form))
	}
	kept := func(form, text string) string {
		return fmt.Sprintf(`document.querySelector(%q + " textarea").value === %q && document.querySelector(%q + " .attach").textContent.includes("notes.txt")`, form, text, form)
	}
	sent := func(n int) string {
		return fmt.Sprintf(`window.__sent.length === %d && !window.__sent.at(-1).messages.at(-1).attachments`, n)
	}

	b.openTask(td.ID)
	b.hideTips()
	const rework = `document.querySelector('#d-chat-mode [data-mode=rework]').getAttribute("aria-checked") === "true"`
	b.until("switch to Rework", rework, chromedp.Click(chromedp.CSS(`#d-chat-mode button[data-mode=rework]:not(:disabled)`)))
	draft("#d-chat-form", "Half a note")
	// The card's Ask Claude is the same review as the task menu's.
	b.run("Ask Claude on its card", fmt.Sprintf(`document.querySelector('#board .todo[data-id=%q] .ask-claude-chip').click(); true`, td.ID))
	b.waitJS("the review asked", sent(1)+` && window.__sent[0].review === true && window.__sent[0].todo === `+jsq(td.ID))
	b.waitJS("the rework notes kept", rework+` && `+kept("#d-chat-form", "Half a note"))
	b.until("close the task", `document.querySelector("#detail").hidden`, chromedp.Click(chromedp.ID("d-close")))

	ask := func(q, action string) {
		t.Helper()
		b.run("open the palette", `document.activeElement?.blur(); document.querySelector("#palette-open").click(); true`)
		b.typeInto("search", "#palette-input", q)
		b.clickText("#palette-list .palette-item", action+": "+q)
	}
	draft("#chat-form", "Half a question")
	ask("why is it slow", "Ask Claude")
	b.waitJS("the question asked", sent(2)+` && window.__sent[1].messages.at(-1).content === "why is it slow"`)
	b.waitJS("the general draft kept", kept("#chat-form", "Half a question"))

	ask("what is next", "Ask the project chat")
	b.waitJS("the project asked", sent(3)+` && window.__sent[2].project === `+jsq(h.project.ID))
}

// On the all-projects board / finds every project's tasks, each with its
// project's name, and the palette's New task asks for the project.
func TestBrowserAllBoardPalette(t *testing.T) {
	endToEnd(t)
	chrome := needChrome(t)
	h := startRunnerHub(t)
	var shop struct{ ID string }
	h.api.must("POST", "/api/projects", map[string]any{"name": "shop", "remote_url": "https://example.com/shop.git", "runs_on": []string{"any"}}, http.StatusCreated, &shop)
	var one, two struct{ ID string }
	h.api.must("POST", "/api/projects/"+h.project.ID+"/todos", map[string]any{"title": "Draft one", "prompt": "Stay a draft"}, http.StatusCreated, &one)
	h.api.must("POST", "/api/projects/"+shop.ID+"/todos", map[string]any{"title": "Draft two", "prompt": "Stay a draft"}, http.StatusCreated, &two)

	b := newBrowser(t, chrome)
	b.signIn(h)
	b.do("open All projects", chromedp.Navigate(h.base+"/all"))
	b.waitCard(one.ID, "draft")
	b.waitCard(two.ID, "draft")
	// Not chromedp.KeyEvent: its char event types a / in the palette, which keydown's preventDefault stops in a real press.
	b.run("press /", `document.body.dispatchEvent(new KeyboardEvent("keydown", { key: "/", bubbles: true, cancelable: true })); true`)
	item := func(texts ...string) string {
		out := `[...document.querySelectorAll("#palette-list .palette-item")].some((x) => true`
		for _, s := range texts {
			out += ` && x.textContent.includes(` + jsq(s) + `)`
		}
		return out + `)`
	}
	b.waitJS("both projects' tasks", item("Draft one", "Draft")+` && `+item("Draft two", "shop · Draft"))
	shot(b, "all-board-palette")
	b.do("a phone", chromedp.EmulateViewport(390, 844, chromedp.EmulatePortrait, chromedp.EmulateMobile, chromedp.EmulateTouch))
	b.waitJS("the results fit a phone", `(() => { const l = document.querySelector("#palette-list"); return l.scrollWidth <= l.clientWidth; })()`)
	shot(b, "all-board-palette-phone")
	b.do("a wide screen", chromedp.EmulateViewport(1600, 1000))
	b.until("close the palette", `!document.querySelector("#palette").open`, chromedp.KeyEvent(kb.Escape))

	b.run("open the palette", `document.querySelector("#palette-open").click(); true`)
	b.typeInto("search", "#palette-input", "Sell more")
	b.clickText("#palette-list .palette-item", "New task: Sell more")
	b.waitJS("the form, with its project to pick", `document.querySelector("#todo-sheet").open && !document.querySelector("#todo-project-field").hidden && document.querySelector("#todo-form").prompt.value === "Sell more"`)
}
