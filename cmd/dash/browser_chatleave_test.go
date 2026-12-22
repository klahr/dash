package main

import (
	"net/http"
	"strconv"
	"testing"

	"github.com/chromedp/chromedp"
)

// Every task shares one chat composer and conversation view. What belongs to
// one task's chat stays that task's when another is opened, or its pane
// closed, meanwhile: a late suggested reply, a question whose reply fails, a
// queued message, a message waiting for its upload and an edit. The chat's
// socket is a fake the test answers on.
func TestBrowserTaskChatLeft(t *testing.T) {
	endToEnd(t)
	chrome := needChrome(t)
	h := startRunnerHub(t)
	b := newBrowser(t, chrome)
	b.signIn(h)
	var one, two struct{ ID string }
	h.api.must("POST", "/api/projects/"+h.project.ID+"/todos", map[string]any{"title": "Task one", "prompt": "One"}, http.StatusCreated, &one)
	h.api.must("POST", "/api/projects/"+h.project.ID+"/todos", map[string]any{"title": "Task two", "prompt": "Two"}, http.StatusCreated, &two)

	// __chat.sent has every message sent, with the socket it went out on;
	// say(d) answers the last turn sent, on its socket.
	runJS(t, b, `(() => {
		const Real = window.WebSocket;
		const e2e = window.__chat = { sent: [], hold: null };
		class Fake {
			readyState = 0;
			constructor() { setTimeout(() => { this.readyState = 1; this.opened?.forEach((f) => f()); }, 20); }
			addEventListener(kind, f) { if (kind === "open") (this.opened ??= []).push(f); }
			send(m) { e2e.sent.push({ ...JSON.parse(m), ws: this }); }
			close() { this.readyState = 3; setTimeout(() => this.onclose?.({ code: 1000, reason: "" })); }
		}
		window.WebSocket = function (url, ...rest) { return String(url).includes("/ws/chat") ? new Fake() : new Real(url, ...rest); };
		e2e.turns = () => e2e.sent.filter((m) => m.type === "send");
		e2e.last = () => e2e.turns().at(-1);
		e2e.asked = (n, todo, text) => e2e.turns().length === n && e2e.last().todo === todo && e2e.last().messages.at(-1).content === text;
		e2e.say = (d) => { const m = e2e.last(); m.ws.onmessage({ data: JSON.stringify({ turn: m.turn, ...d }) }); return true; };
		const fetch = window.fetch;
		window.fetch = async (url, opts) => {
			if (opts?.method === "POST" && String(url).includes("/api/uploads")) await new Promise((go) => { e2e.hold = go; });
			return fetch(url, opts);
		};
		return true;
	})()`)
	const box = `#d-chat-form textarea`
	const value = `document.querySelector("#d-chat-form textarea").value`
	toast := func(texts ...string) string {
		out := `[...document.querySelectorAll("#toasts .toast")].some((t) => true`
		for _, s := range texts {
			out += ` && t.textContent.includes(` + jsq(s) + `)`
		}
		return out + `)`
	}
	asked := func(n int, id, text string) string {
		return `window.__chat.asked(` + strconv.Itoa(n) + `, ` + jsq(id) + `, ` + jsq(text) + `)`
	}
	write := func(text string) {
		t.Helper()
		b.do("focus the box", chromedp.Focus(chromedp.CSS(box)))
		runJS(t, b, `(() => { const q = document.querySelector("#d-chat-form textarea"); q.value = `+jsq(text)+`; q.dispatchEvent(new Event("input")); return true; })()`)
	}
	send := func(text string) {
		t.Helper()
		write(text)
		b.do("send it", chromedp.SendKeys(chromedp.CSS(box), "\r"))
	}

	// A suggestion shows for the turn just answered, and not in the next task's chat.
	b.openTask(one.ID)
	send("First question")
	b.waitJS("the turn sent", asked(1, one.ID, "First question"))
	runJS(t, b, `window.__chat.say({ kind: "text", text: "An answer" }) && window.__chat.say({ kind: "done" }) && window.__chat.say({ kind: "suggestion", text: "Yes, do it" })`)
	b.waitJS("the suggestion", `document.querySelector("#d-chat-form textarea").placeholder === "Yes, do it"`)
	b.openTask(two.ID)
	// Checked at once: the chat's load would clear it a moment later.
	runJS(t, b, `(() => {
		window.__chat.say({ kind: "suggestion", text: "Too late" });
		if (document.querySelector("#d-chat-form textarea").placeholder === "Too late") throw new Error("the first task's suggestion shows in the second's chat");
		return true;
	})()`)

	// A reply that fails after its task was left: its question is back in
	// that task's box, and the denied request was told.
	b.openTask(one.ID)
	send("Second question")
	b.waitJS("the turn sent", asked(2, one.ID, "Second question"))
	b.openTask(two.ID)
	write("Two's draft")
	runJS(t, b, `window.__chat.say({ kind: "permission", id: "p1", tool: "Bash", input: { command: "ls" } })`)
	b.waitJS("told of the denied request", toast("Request denied: Task one", "Bash")+` && window.__chat.sent.at(-1).decision === "deny"`)
	runJS(t, b, `window.__chat.say({ kind: "text", text: "Half an" }) && window.__chat.say({ kind: "error", text: "claude crashed" })`)
	b.waitJS("told of the failure", toast("Not answered: Task one", "Claude crashed."))
	b.waitJS("the other draft untouched", value+` === "Two's draft"`)
	b.clickTextUntil("#toasts .toast-action", "Open", value+` === "Second question"`)

	// Requests on screen when the task is left are denied and told of, but
	// not one already answered.
	send("Second question again")
	b.waitJS("the turn sent", asked(3, one.ID, "Second question again"))
	runJS(t, b, `(() => {
		document.querySelectorAll("#toasts .toast").forEach((x) => x.remove());
		return ["w1", "w2"].every((id) => window.__chat.say({ kind: "permission", id, tool: "Write", input: { file_path: "a.txt" } }));
	})()`)
	b.waitJS("the requests on screen", `document.querySelectorAll("#d-chat-log .perm .allow").length === 2`)
	runJS(t, b, `document.querySelector('#d-chat-log .perm[data-id="w1"] .allow').click(), true`)
	b.openTask(two.ID)
	b.waitJS("told of the denied request", toast("Request denied: Task one", "Write"))
	b.waitJS("one allowed, the other denied", `window.__chat.sent.filter((m) => m.type === "permission" && m.id.startsWith("w")).map((m) => m.id + m.decision).join() === "w1allow,w2deny"`)
	runJS(t, b, `window.__chat.say({ kind: "text", text: "Fine" }) && window.__chat.say({ kind: "done" })`)
	b.openTask(one.ID)
	b.waitJS("an empty box", value+` === ""`)

	// A queued message goes to its own task though the pane was closed.
	send("Third question")
	b.waitJS("the turn sent", asked(4, one.ID, "Third question"))
	send("Queued")
	b.waitJS("queued", `!!document.querySelector("#d-chat-form .queued")`)
	b.until("close the task", `document.querySelector("#detail").hidden`, chromedp.Click(chromedp.ID("d-close")))
	runJS(t, b, `window.__chat.say({ kind: "text", text: "Answer" }) && window.__chat.say({ kind: "done" })`)
	b.waitJS("the queued message sent to its task", asked(5, one.ID, "Queued"))
	runJS(t, b, `window.__chat.say({ kind: "text", text: "Answer" }) && window.__chat.say({ kind: "done" })`)

	// Sent while a file uploads, then another task opened: nothing is sent,
	// and each task has its own message.
	b.openTask(one.ID)
	b.waitJS("an empty box", value+` === ""`)
	runJS(t, b, `(() => {
		const data = new DataTransfer();
		data.items.add(new File(["notes"], "notes.txt", { type: "text/plain" }));
		document.querySelector("#d-chat-form textarea").dispatchEvent(new ClipboardEvent("paste", { clipboardData: data, cancelable: true }));
		return true;
	})()`)
	b.waitJS("uploading", `!!window.__chat.hold && !!document.querySelector("#d-chat-form .uploading")`)
	send("With a file")
	b.openTask(two.ID)
	b.waitJS("two's draft", value+` === "Two's draft"`)
	runJS(t, b, `window.__chat.hold(), true`)
	b.waitJS("told it wasn't sent", toast("Not sent: Task one"))
	b.waitJS("nothing sent", `window.__chat.turns().length === 5 && `+value+` === "Two's draft"`)
	b.openTask(one.ID)
	b.waitJS("the message and its file", value+` === "With a file" && document.querySelector("#d-chat-form .attach").textContent.includes("notes.txt")`)

	// An edit of a sent message is kept with its task's draft.
	b.do("send it again", chromedp.SendKeys(chromedp.CSS(box), "\r"))
	b.waitJS("sent, with its file", asked(6, one.ID, "With a file")+` && window.__chat.last().messages.at(-1).attachments.length === 1`)
	runJS(t, b, `window.__chat.say({ kind: "text", text: "Answer" }) && window.__chat.say({ kind: "done" })`)
	b.waitJS("the pencil", `!!document.querySelector("#d-chat-log .msg-edit")`)
	write("My draft")
	runJS(t, b, `document.querySelector("#d-chat-log .msg-edit").click(), true`)
	b.waitJS("editing", `document.querySelector("#d-chat-form").classList.contains("editing") && `+value+` === "With a file"`)
	write("With a better file")
	b.openTask(two.ID)
	b.waitJS("two's draft", value+` === "Two's draft"`)
	b.openTask(one.ID)
	b.waitJS("the draft and the edit", value+` === "My draft\n\nWith a better file" && document.querySelector("#d-chat-form .attach").textContent.includes("notes.txt")`)
}
