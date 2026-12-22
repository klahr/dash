package main

import (
	"net/http"
	"testing"

	"github.com/chromedp/chromedp"
)

// A comment on a diff whose request fails after the diff was drawn again:
// while it is being sent its box isn't put back (so it can't be sent twice),
// and once it fails the box is back under its line with its text, to send
// again.
func TestBrowserCommentSendFails(t *testing.T) {
	endToEnd(t)
	chrome := needChrome(t)
	h := startRunnerHub(t)
	api, pid := h.api, h.project.ID
	b := newBrowser(t, chrome)
	b.signIn(h)

	var td struct{ ID string }
	api.must("POST", "/api/projects/"+pid+"/todos", map[string]any{"title": "Comment on me", "prompt": "Add a done file", "enqueue": true}, http.StatusCreated, &td)
	waitStatus(t, api, "/api/todos/"+td.ID, "review", nil)
	b.waitCard(td.ID, "review")
	b.openTask(td.ID)
	b.hideTips()
	const (
		file = `#d-diff details.diff-file[data-path="done-by-runner.txt"]`
		row  = `#d-diff .diff-lines > div[data-ln][data-file="done-by-runner.txt"]`
		box  = `#d-diff .comment-box`
		text = "Say it louder"
	)
	b.until("show the changes", `!!document.querySelector(`+jsq(file)+`)`,
		chromedp.Click(chromedp.CSS(`.pane-tabs button[data-pane=diff]`)))
	b.until("open the file", `document.querySelector(`+jsq(file)+`).open`,
		chromedp.Click(chromedp.CSS(file+` > summary .path`)))

	// Hold the comment's request until the test answers it with a 502.
	runJS(t, b, `(() => {
		const real = window.fetch;
		const e2e = window.__comment = { sent: 0, fail: null, restore: () => { window.fetch = real; } };
		window.fetch = (url, opts = {}) => {
			if (opts.method !== "POST" || !String(url).endsWith(`+jsq("/api/todos/"+td.ID+"/comments")+`)) return real(url, opts);
			e2e.sent++;
			return new Promise((answer) => {
				e2e.fail = () => answer(new Response(JSON.stringify({ error: "the hub is away" }), { status: 502, headers: { "Content-Type": "application/json" } }));
			});
		};
		return true;
	})()`)

	b.until("comment on a line", `!!document.querySelector(`+jsq(box+" textarea")+`)`, chromedp.Click(chromedp.CSS(row+` .code`)))
	b.typeInto("write the comment", box+` textarea`, text)
	// Where the box is: the line right above it.
	const under = `(() => {
		const d = document.querySelector("#d-diff .comment-box")?.previousElementSibling?.dataset;
		return d?.ln ? [d.file, d.side, d.ln].join() : "";
	})()`
	runJS(t, b, `window.__comment.line = `+under+`, true`)
	b.waitJS("the box under a line", `window.__comment.line !== ""`)
	b.until("send it", `window.__comment.sent === 1`, chromedp.Click(chromedp.CSS(box+` button.primary`)))

	// The task changes meanwhile, so its diff is drawn again: the row marked
	// here is replaced.
	runJS(t, b, `document.querySelector(`+jsq(row)+`).dataset.e2eOld = "1", true`)
	api.must("PATCH", "/api/todos/"+td.ID, map[string]any{"tags": []string{"redrawn"}}, http.StatusOK, nil)
	b.waitJS("the diff drawn again", `!!document.querySelector(`+jsq(row)+`) && !document.querySelector("#d-diff [data-e2e-old]")`)
	b.waitJS("no comment box while it is being sent", `!document.querySelector(`+jsq(box)+`) && !document.querySelector("#d-diff .comment")`)

	runJS(t, b, `window.__comment.fail(), true`)
	b.waitJS("one box back under its line, with its text", `document.querySelectorAll(`+jsq(box)+`).length === 1 &&
		document.querySelector(`+jsq(box+" textarea")+`).value === `+jsq(text)+` && `+under+` === window.__comment.line`)
	b.waitJS("the error shown", `[...document.querySelectorAll(".toast")].some((e) => e.textContent.includes("The hub is away"))`)

	// Send it again, to the hub this time.
	runJS(t, b, `window.__comment.restore(), true`)
	b.until("send it again", `document.querySelector("#d-diff .diff-lines .comment")?.textContent.includes(`+jsq(text)+`) && !document.querySelector(`+jsq(box)+`)`,
		chromedp.Click(chromedp.CSS(box+` button.primary:not(:disabled)`)))
	var stored struct {
		Comments []struct{ File, Text string }
	}
	api.must("GET", "/api/todos/"+td.ID, nil, http.StatusOK, &stored)
	if len(stored.Comments) != 1 || stored.Comments[0].File != "done-by-runner.txt" || stored.Comments[0].Text != text {
		t.Fatalf("the comments stored with the task: %+v", stored.Comments)
	}
}
