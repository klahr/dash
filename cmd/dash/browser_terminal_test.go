package main

import (
	"context"
	"net/http"
	"testing"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/input"
	"github.com/chromedp/chromedp"
)

// typeTerm types line and Enter into the xterm.js terminal in sel.
func (b *browser) typeTerm(sel, line string) {
	b.t.Helper()
	// SendKeys' synthetic key and char events would each reach xterm.js as
	// input (typing every letter twice): insert the text, then press Enter.
	b.do("type "+line+" in "+sel,
		chromedp.Focus(chromedp.CSS(sel+` textarea.xterm-helper-textarea`)),
		chromedp.Func(func(ctx context.Context, t *chromedp.Target) error {
			if _, err := cdp.Call(ctx, t, input.InsertText, input.InsertTextParams{Text: line}); err != nil {
				return err
			}
			for _, typ := range []input.DispatchKeyEventType{input.DispatchKeyEventTypeRawKeyDown, input.DispatchKeyEventTypeKeyUp} {
				if _, err := cdp.Call(ctx, t, input.DispatchKeyEvent, input.DispatchKeyEventParams{
					Type: typ, Key: "Enter", Code: "Enter", WindowsVirtualKeyCode: 13, NativeVirtualKeyCode: 13}); err != nil {
					return err
				}
			}
			return nil
		}))
}

// termHas is a JavaScript expression: the terminal in sel shows a line equal to text.
func termHas(sel, text string) string {
	return `[...document.querySelectorAll("` + sel + ` .xterm-rows > div")].some((r) => r.textContent.trim() === "` + text + `")`
}

// watchSockets keeps the terminals' sockets in window.socks; while window.cut
// is set, new ones fail to open. A socket's got says whether output came.
const watchSockets = `(() => {
	const Real = WebSocket;
	window.socks = [];
	window.cut = false;
	window.WebSocket = class extends Real {
		constructor(url) {
			const term = /\/ws\/(proc|todos|projects)\//.test(url);
			super(term && window.cut ? new URL("/ws/none", url).href : url);
			if (term) { window.socks.push(this); this.addEventListener("message", () => { this.got = true; }); }
		}
	};
	window.drop = () => { window.cut = true; window.socks.at(-1).close(); };
	return true;
})()`

// A shell that has exited stays on the Shell page with Open a new shell below
// it, on a phone too; coming back to the page opens another by itself.
func TestBrowserShellEnded(t *testing.T) {
	endToEnd(t)
	chrome := needChrome(t)
	h := startRunnerHub(t)
	b := newBrowser(t, chrome)
	b.signIn(h)
	b.waitJS("the board", `document.querySelector("#project-name")?.textContent === "app"`)
	b.run("watch the sockets", watchSockets)
	// The terminal may still draw the last shell, and drops what is typed until
	// its socket opens: wait for the new one's output.
	shells := func(n string) string {
		return `window.socks.length === ` + n + ` && window.socks.at(-1).got && document.querySelector("#shell-ended").hidden && [...document.querySelectorAll("#term .xterm-rows > div")].some((r) => r.textContent.trim() !== "")`
	}
	ended := `(() => {
		const e = document.querySelector("#shell-ended"), r = document.querySelector("#shell-new").getBoundingClientRect();
		return !e.hidden && r.width > 0 && r.right <= innerWidth && r.bottom <= innerHeight && !document.querySelector("#term-wrap").hidden;
	})()`

	b.run("open the Shell page", `document.querySelector("#view-files .page-tabs [data-tab=run]").click(); true`)
	b.waitJS("a shell", shells("1"))
	b.waitJS("no button while it runs", `document.querySelector("#shell-ended").hidden`)
	b.typeTerm("#term", "exit")
	b.waitJS("Open a new shell", ended)
	b.until("open a new shell", shells("2"), onlyIf(ended, chromedp.Click(chromedp.ID("shell-new"))))
	b.typeTerm("#term", "echo se''cond")
	b.waitJS("the new shell works", termHas("#term", "second"))

	// ! opens another while one runs, and shows it.
	b.typeTerm("#term", "clear")
	b.run("open another", `document.activeElement.blur(); document.body.dispatchEvent(new KeyboardEvent("keydown", { key: "!", bubbles: true })); true`)
	b.waitJS("a third shell", shells("3"))
	b.typeTerm("#term", "exit")
	b.waitJS("the third ended", ended)

	// Away and back: the shell still running shows.
	b.run("to the board", `document.querySelector("[data-view=board]").click(); true`)
	b.waitJS("the board shows", `document.querySelector("#view-board.active")`)
	b.run("back to the shell", `document.querySelector("#view-files .page-tabs [data-tab=run]").click(); true`)
	b.waitJS("a running shell", shells("4"))
	b.typeTerm("#term", "exit")
	b.waitJS("it ended", ended)

	// A phone; then away and back with none running: a new one opens.
	b.do("a phone's screen", chromedp.EmulateViewport(390, 844, chromedp.EmulatePortrait, chromedp.EmulateMobile, chromedp.EmulateTouch))
	b.waitJS("the button on screen", ended)
	b.run("to the board", `document.querySelector("[data-view=board]").click(); true`)
	b.waitJS("the board shows", `document.querySelector("#view-board.active")`)
	b.run("back to the shell", `document.querySelector("#view-files .page-tabs [data-tab=run]").click(); true`)
	b.waitJS("a new shell", shells("5"))
	b.typeTerm("#term", "echo fif''th")
	b.waitJS("it works", termHas("#term", "fifth"))
}

// A terminal preview, a web preview's log and the Try terminal say so when
// their connection drops, and connect again by themselves, also after an
// attempt that failed. Try gives up only when the server refuses.
func TestBrowserPreviewReconnects(t *testing.T) {
	endToEnd(t)
	chrome := needChrome(t)
	h := startRunnerHub(t)
	api := h.api
	b := newBrowser(t, chrome)
	b.signIn(h)

	const peer = "/peer/laptop"
	preview := func(name string, settings map[string]any) (pid, tid string) {
		var p, task struct{ ID string }
		api.must("POST", peer+"/api/projects", map[string]any{"name": name}, http.StatusCreated, &p)
		api.must("PATCH", peer+"/api/projects/"+p.ID, settings, http.StatusOK, nil)
		api.must("POST", peer+"/api/projects/"+p.ID+"/todos", map[string]any{"title": name + " change", "prompt": "Change it", "enqueue": true}, http.StatusCreated, &task)
		return p.ID, task.ID
	}
	_, cliTask := preview("cli", map[string]any{"preview_kind": "terminal"})
	_, webTask := preview("web", map[string]any{"run_command": "echo log-line; sleep 300"})
	waitStatus(t, api, peer+"/api/todos/"+cliTask, "review", nil)
	waitStatus(t, api, peer+"/api/todos/"+webTask, "review", nil)
	b.run("watch the sockets", watchSockets)
	open := func(name, task string) {
		b.clickTextUntil(`#side-project-list li:not(.side-all) .side-project`, name, `document.querySelector("#project-name")?.textContent === "`+name+`"`)
		b.waitCard(task, "review")
		b.openTask(task)
		// The bar moves as the review tips and the diff come in: a click can miss.
		b.clickTextUntil("#d-actions button", "Preview", `!document.querySelector("#d-preview").hidden`)
	}
	// dropped cuts the socket, waits until lost shows and an attempt failed, and lets the next through.
	dropped := func(what, lost string) {
		b.run(what+": drop the connection", `window.n = window.socks.length; window.drop(); true`)
		b.waitJS(what+": says so", lost)
		b.waitJS(what+": tries again", `window.socks.length > window.n && window.socks.at(-1).readyState === 3`)
		b.run(what+": let it through", `window.cut = false; true`)
		b.waitJS(what+": connected again", `window.socks.at(-1).readyState === 1`)
	}
	lostIn := func(sel string) string { return termHas(sel, "Disconnected, reconnecting…") }

	open("cli", cliTask)
	b.waitJS("the shell's prompt", `[...document.querySelectorAll("#pv-term .xterm-rows > div")].some((r) => r.textContent.trim() !== "")`)
	dropped("the terminal preview", lostIn("#pv-term"))
	b.typeTerm("#pv-term", "echo ba''ck")
	b.waitJS("it takes input again", termHas("#pv-term", "back"))

	open("web", webTask)
	logText := `document.querySelector("#pv-log-text").textContent`
	b.waitJS("the server's log", logText+`.includes("log-line")`)
	dropped("the server log", logText+`.includes("Disconnected, reconnecting…") && `+logText+`.includes("log-line")`)
	b.waitJS("the log replayed once", logText+`.split("log-line").length === 2 && !`+logText+`.includes("Disconnected")`)

	// Try, on the hub's own project.
	api.must("PATCH", "/api/projects/"+h.project.ID, map[string]any{"preview_kind": "terminal"}, http.StatusOK, nil)
	b.do("open Try", chromedp.Navigate(h.base+"/p/"+h.project.ID+"/try"))
	b.waitJS("the Try terminal", `[...document.querySelectorAll("#try-term .xterm-rows > div")].some((r) => r.textContent.trim() !== "")`)
	b.run("watch the sockets", watchSockets)
	// Its socket was open before they were watched: start again for one that is.
	b.until("start it again", `window.socks.length > 0 && window.socks.at(-1).readyState === 1`, onlyIf(`!window.socks.length && !document.querySelector("#try-restart").disabled`, chromedp.Click(chromedp.ID("try-restart"))))
	b.waitJS("its prompt", `[...document.querySelectorAll("#try-term .xterm-rows > div")].some((r) => r.textContent.trim() !== "")`)
	dropped("Try", lostIn("#try-term"))
	b.typeTerm("#try-term", "echo ba''ck")
	b.waitJS("Try takes input again", termHas("#try-term", "back"))
	b.waitJS("no Try again", `document.querySelector("#try-status").hidden`)

	// The server refuses: it says so, with Try again, which attaches.
	b.run("refuse", `(() => {
		const real = window.fetch;
		window.fetch = (u, o) => (String(u).startsWith("/ws/") ? Promise.resolve(new Response('{"error":"no"}', { status: 403, headers: { "Content-Type": "application/json" } })) : real(u, o));
		window.unrefuse = () => { window.fetch = real; window.cut = false; };
		window.drop();
		return true;
	})()`)
	again := `[...document.querySelectorAll("#try-status button")].find((e) => e.textContent.includes("Try again"))`
	b.waitJS("Try again", `!!`+again)
	b.run("try again", `window.unrefuse(); `+again+`.click(); true`)
	b.waitJS("attached", `document.querySelector("#try-status").hidden && window.socks.at(-1).readyState === 1`)
}
