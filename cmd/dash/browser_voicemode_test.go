package main

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"testing"
	"time"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"
)

// fakeHandsFree is a SpeechRecognition that ends as a browser's does (abort
// fires "aborted", then end), and can fail; e2eSay(key, text) says text once
// (polled by waitJS), when voice mode listens and Dash is quiet. Each call
// ends what Dash says (fakeSynth's e2eEnd), as if it had finished.
const fakeHandsFree = `(() => {
	window.e2eRecs = [];
	window.SpeechRecognition = class {
		constructor() { window.e2eRecs.push(this); this.state = "new"; }
		start() { this.state = "listening"; }
		stop() { this.abort(); }
		abort() { if (this.state !== "listening") return; this.state = "aborted"; setTimeout(() => { this.onerror?.({ error: "aborted" }); this.onend?.(); }); }
		say(text) { const r = [{ transcript: text }]; r.isFinal = true; this.onresult?.({ resultIndex: 0, results: [r] }); }
		fail(error) { this.state = "ended"; this.onerror?.({ error }); this.onend?.(); }
	};
	window.e2eRec = () => window.e2eRecs.at(-1);
	const done = new Set();
	window.e2eSay = (key, text) => {
		e2eEnd();
		if (done.has(key)) return true;
		if (e2eRec()?.state !== "listening" || document.querySelector("#voice-mode").dataset.state === "speaking") return false;
		done.add(key);
		e2eRec().say(text);
		return true;
	};
})()`

// Voice mode (docs/dictation.md#voice-mode): started from the ⋮ menu, it
// listens until left. "new task", the words, "done" read the task back, and
// only "yes" queues it; pause ignores everything but resume; the browser
// ending a listen on an error starts another; a microphone that isn't
// allowed is shown and said; Esc and "exit voice mode" leave and stop
// listening. What is no command is asked in the project chat at once, can be
// cancelled, and its answer is read; behind another reply it is queued, and
// cancelling it leaves that reply alone. It fits a phone.
func TestBrowserVoiceMode(t *testing.T) {
	endToEnd(t)
	chrome := needChrome(t)
	h := startRunnerHub(t)
	api, pid := h.api, h.project.ID
	b := newBrowser(t, chrome)
	b.do("fake speech", chromedp.Func(func(ctx context.Context, tg *chromedp.Target) error {
		for _, src := range []string{fakeSynth, fakeHandsFree} {
			if _, err := cdp.Call(ctx, tg, page.AddScriptToEvaluateOnNewDocument, page.AddScriptToEvaluateOnNewDocumentParams{Source: src}); err != nil {
				return err
			}
		}
		return nil
	}))
	b.signIn(h)
	const vm = `document.querySelector("#voice-mode")`
	st := func(s string) string { return vm + `.dataset.state === "` + s + `"` }
	text := func(sel string) string { return `document.querySelector("` + sel + `").textContent` }

	// No setting needed: the ⋮ menu has it, and Dash speaks in it.
	b.topMenu("voicemode-open", vm+`.open`)
	b.waitJS("it greets and listens", `e2eHeard("Voice mode on") && e2eRec()?.state === "listening" && `+text("#vm-where")+`.includes("app")`)
	b.waitJS("new task", `e2eSay("a", "New task.") && `+st("dictating")+` && `+text("#vm-hints")+`.includes("“done”")`)
	b.waitJS("dictate", `e2eSay("b", "fix the login redirect") && `+text("#vm-heard")+` === "fix the login redirect"`)
	b.waitJS("done reads it back, then waits for yes", `e2eSay("c", "done") && `+text("#vm-said")+` === "Queue a new task: fix the login redirect. Say yes to confirm." &&
		e2eHeard("Say yes to confirm") && `+st("confirming")+` && `+text("#vm-state")+` === "Say yes or no"`)
	b.waitJS("not yes: nothing happens", `e2eSay("d", "maybe later") && `+st("confirming")+` && `+text("#vm-note")+` === "Say yes or no."`)
	b.waitJS("yes", `e2eSay("e", "Yes.") && e2eHeard("Queued.")`)
	waitTodo(t, api, pid, "fix the login redirect")

	// Paused, only resume is heard.
	b.waitJS("pause", `e2eSay("f", "pause") && (e2eEnd(), `+st("paused")+`) && document.querySelector("#vm-pause").textContent === "Resume"`)
	b.waitJS("ignored while paused", `e2eSay("g", "new task") && `+st("paused"))
	b.until("resume with the button", `(e2eEnd(), `+st("listening")+`)`, chromedp.Click(chromedp.ID("vm-pause")))

	// What is no command is a question: asked in the project chat at once,
	// shown as Asking…, and "cancel" drops it while the answer streams.
	hold := h.calls + ".chat-hold"
	if err := os.WriteFile(hold, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Remove(hold) })
	const chatUser = `[...document.querySelectorAll("#chat-pane .chat-panel:not([hidden]) .msg.user")].at(-1)?.textContent || ""`
	// Cancelled once the answer streams: before its first words reach the
	// page, the page takes the question back while the hub keeps it with
	// those words, and the next question is then refused as stale.
	b.waitJS("a question is asked at once", `e2eSay("q1", "what tasks are queued here") && `+st("asking")+` && `+text("#vm-state")+` === "Asking…" &&
		`+text("#vm-note")+`.includes("Asking") && `+chatUser+`.includes("what tasks are queued here") &&
		!!document.querySelector("#chat-pane .msg.assistant.pending")?.textContent.includes("Hello from the runner")`)
	shot(b, "voice-mode-asking-wide")
	b.waitJS("cancel drops it", `e2eSay("q2", "cancel") && e2eHeard("Question cancelled.") && (e2eEnd(), `+st("listening")+`) &&
		!document.querySelector("#chat-pane .msg.assistant.pending")`)
	if err := os.Remove(hold); err != nil {
		t.Fatal(err)
	}
	b.waitJS("the answer is read", `e2eSay("q3", "what is running right now") && e2eHeard("Hello from the runner")`)
	b.waitJS("asking ends with the answer", `(e2eEnd(), `+st("listening")+`)`)
	b.waitJS("a stray word isn't asked", `e2eSay("q4", "hello") && `+text("#vm-note")+`.includes("not a command") && `+st("listening"))

	// Asked while another message's reply streams, the question is queued.
	// "cancel" takes it out of the queue and leaves that reply running; when
	// that reply is stopped, Dash says the question wasn't asked, and the
	// question is in the message box. e2eSaid is emptied before each step:
	// Dash has said "Question cancelled." above.
	if err := os.WriteFile(hold, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	const panel = `#chat-pane .chat-panel:not([hidden])`
	const queued = `[...document.querySelectorAll("` + panel + ` .chat-queue .queued-body")].map((n) => n.textContent).join("|")`
	running := `document.querySelectorAll("` + panel + ` .msg.assistant.pending").length === 1 && ` + chatUser + `.includes("Hi from the keyboard")`
	b.run("send a typed message", `const box = document.querySelector("`+panel+` textarea"); box.value = "Hi from the keyboard"; box.form.requestSubmit(); e2eSaid.length = 0; true`)
	b.waitJS("its reply streams", running+` && document.querySelector("`+panel+` .msg.assistant.pending").textContent.includes("Hello from the runner")`)
	b.waitJS("a question behind it is queued", `e2eSay("w1", "what tasks are waiting here") && e2eHeard("A reply is still running") && `+st("asking")+` && `+queued+` === "what tasks are waiting here" && `+running)
	b.run("forget what was said", `e2eSaid.length = 0; true`)
	b.waitJS("cancel takes it out of the queue", `e2eSay("w2", "cancel") && e2eHeard("Question cancelled.") && (e2eEnd(), `+st("listening")+`) && `+queued+` === ""`)
	b.waitJS("the reply before it runs on", running+` && !!document.querySelector("`+panel+` form button.stop")`)
	b.run("forget what was said", `e2eSaid.length = 0; true`)
	b.waitJS("queued again", `e2eSay("w3", "what tasks are waiting now") && e2eHeard("A reply is still running") && `+st("asking")+` && `+queued+` === "what tasks are waiting now" && `+running)
	// Voice mode covers the page: the script presses Stop. It presses until the
	// reply stops: a press within STOP_GRACE (chatparts.js) of the button turning
	// into Stop is ignored as a double-click on Send, and a fast machine gets
	// here sooner than that. Once stopped, the button is Send, which isn't pressed.
	b.waitJS("stop the reply before it", `(document.querySelector("`+panel+` form button.stop")?.click(), !document.querySelector("`+panel+` .msg.assistant.pending"))`)
	b.waitJS("Dash says it wasn't asked, and listens", `e2eHeard("the question wasn't asked") && (e2eEnd(), `+st("listening")+`) && `+queued+` === "" &&
		!document.querySelector("`+panel+` .msg.assistant.pending") && `+chatUser+`.includes("Hi from the keyboard") &&
		document.querySelector("`+panel+` textarea").value === "what tasks are waiting now"`)
	if err := os.Remove(hold); err != nil {
		t.Fatal(err)
	}

	// A network error: it listens again (after a backoff), without a word.
	b.waitJS("a network error", `(window.e2eFailed ||= (e2eEnd(), e2eRec().fail("network"), e2eRecs.length)) && e2eRecs.length > e2eFailed && e2eRec().state === "listening" && `+vm+`.open && document.querySelector("#vm-error").hidden`)
	// The microphone not allowed: shown and said, and no more listening.
	// Each poll ends what Dash says: the task queued above can reach review
	// at any time, and its "Ready for review" would hold the error back.
	b.waitJS("not allowed", `(e2eEnd(), window.e2eDenied ||= (e2eRec().fail("not-allowed"), e2eRecs.length)) && !document.querySelector("#vm-error").hidden &&
		`+text("#vm-error")+`.includes("microphone") && e2eHeard("Allow it in the browser") && `+st("off"))
	b.until("Esc leaves", `!`+vm+`.open && e2eSaid.length > 0 && !window.speechSynthesis.speaking`, chromedp.KeyEvent(kb.Escape))
	b.waitJS("nothing listens after", `e2eRecs.length === e2eDenied && e2eRecs.every((r) => r.state !== "listening")`)

	// On a phone: the item and the view fit; "exit voice mode" leaves.
	b.do("a phone's screen", chromedp.EmulateViewport(390, 844, chromedp.EmulatePortrait, chromedp.EmulateMobile, chromedp.EmulateTouch))
	b.topMenu("voicemode-open", vm+`.open`)
	fits := `(() => { const l = document.querySelector("#vm-leave").getBoundingClientRect(), d = ` + vm + `.getBoundingClientRect();
		return l.right <= innerWidth && d.width === innerWidth && document.documentElement.scrollWidth <= innerWidth; })()`
	b.waitJS("the view fits", fits)
	// A task's toast goes to the bottom edge, clear of the state and what Dash said.
	// This toast, not the first: the task queued above can reach review at any
	// time, and its own toast then sits above this one for a few seconds. It
	// stays up while we wait, so it is still there once that one has gone.
	b.run("a toast", `import("/app/dialogs.js").then((m) => { window.e2eToast = m.toast("Ready for review", { tone: "review", head: "A task", ms: 120000 }); }); true`)
	b.waitJS("the toast at the bottom", `(() => { const t = window.e2eToast; if (!t || t.parentNode !== document.querySelector("#voice-mode > #toasts")) return false;
		const r = t.getBoundingClientRect(); return r.top >= document.querySelector("#vm-said").getBoundingClientRect().bottom && r.bottom <= innerHeight && r.bottom >= innerHeight - 40; })()`)
	b.run("the toast away", `e2eToast.dismiss(); true`)
	// Asking fits too.
	if err := os.WriteFile(hold, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	b.waitJS("asking on a phone", `e2eSay("p1", "what tasks are queued on my phone") && `+st("asking")+` && `+fits)
	shot(b, "voice-mode-asking-phone")
	if err := os.Remove(hold); err != nil {
		t.Fatal(err)
	}
	b.waitJS("exit voice mode", `e2eSay("h", "exit voice mode") && !`+vm+`.open && e2eRec().state !== "listening"`)
}

// "queue" in voice mode queues the draft that was read back, not the one
// open by the time "yes" is heard, and queues nothing once that draft is
// queued or deleted.
func TestBrowserVoiceQueueRef(t *testing.T) {
	endToEnd(t)
	chrome := needChrome(t)
	h := startRunnerHub(t)
	api := h.api
	var first, second todo
	for title, td := range map[string]*todo{"Draft A": &first, "Draft B": &second} {
		api.must("POST", "/api/projects/"+h.project.ID+"/todos", map[string]any{"title": title, "prompt": "Work on " + title}, http.StatusCreated, td)
	}
	b := newBrowser(t, chrome)
	b.signIn(h)
	b.waitCard(first.ID, "draft")
	b.waitCard(second.ID, "draft")

	type reply struct {
		OK               bool
		Text, Ref, Error string
	}
	// voice calls a function of voice.js in the page and returns its answer.
	voice := func(call string) reply {
		t.Helper()
		ctx, cancel := context.WithTimeout(b.ctx, slow(30*time.Second))
		defer cancel()
		r, err := chromedp.Run(ctx, chromedp.Evaluate[reply](`import("/app/voice.js").then((m) => m.`+call+`)`, chromedp.EvalAwaitPromise))
		if err != nil {
			b.fail(call, err)
		}
		return r
	}
	queue := func(ref string) reply {
		t.Helper()
		return voice(fmt.Sprintf(`runVoiceCommand("queue", %q)`, ref))
	}
	wantDraft := func(td todo, want bool) {
		t.Helper()
		var now todo
		api.must("GET", "/api/todos/"+td.ID, nil, http.StatusOK, &now)
		if (now.Status == "draft") != want {
			t.Fatalf("%s is %q, want a draft: %v", td.Title, now.Status, want)
		}
	}

	b.openTask(first.ID)
	read := voice(`describeCommand("queue")`)
	if read.Ref != first.ID || read.Text != "Queue the draft: Draft A" || read.Error != "" {
		t.Fatalf("read back %+v, want Draft A (%s)", read, first.ID)
	}

	// Another draft is open when "yes" is heard.
	b.openTask(second.ID)
	if r := voice(`describeCommand("queue")`); r.Ref != second.ID {
		t.Fatalf("with Draft B open, read back %+v, want %s", r, second.ID)
	}
	if r := queue(read.Ref); !r.OK || r.Text != "Queued “Draft A”" {
		t.Fatalf("queue Draft A: %+v", r)
	}
	wantDraft(first, false)
	wantDraft(second, true)

	// The same draft again: it is no longer one.
	b.waitJS("Draft A left Drafts", fmt.Sprintf(`!document.querySelector('#board .col[data-lane="draft"] .todo[data-id=%q]')`, first.ID))
	if r := queue(read.Ref); r.OK || r.Text != "Draft A is no longer a draft. Nothing was queued." {
		t.Fatalf("queue Draft A again: %+v", r)
	}
	wantDraft(second, true)

	// A draft deleted since it was read back.
	api.must("DELETE", "/api/todos/"+second.ID, nil, http.StatusNoContent, nil)
	b.waitJS("Draft B gone", fmt.Sprintf(`!document.querySelector(%q)`, cardSel(second.ID)))
	if r := queue(second.ID); r.OK || r.Text != "That draft is gone. Nothing was queued." {
		t.Fatalf("queue the deleted Draft B: %+v", r)
	}
}
