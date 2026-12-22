package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/emulation"
	"github.com/chromedp/cdproto/input"
	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"

	"github.com/klahr/dash/internal/model"
	"github.com/klahr/dash/internal/testload"
)

// The web client's main flows, clicked through in headless Chrome against
// a real hub whose work runs on a real runner with testdata/fakeclaude for
// Claude Code: sign in, create a task and watch it run, comment on its diff
// and send it back for rework, approve it and see it merged into origin,
// drag a draft into the queue, and allow a command a task asks permission
// for.
//
// It needs Chrome or Chromium: $DASH_TEST_CHROME, or one chromedp finds on
// $PATH. Without one, or with one that can't start for a missing system
// library (newBrowser), it is skipped, unless $DASH_TEST_BROWSER=require (as
// in CI), when it fails instead.
func TestBrowserMainFlows(t *testing.T) {
	endToEnd(t)
	chrome := needChrome(t)
	h := startRunnerHub(t)
	api, pid := h.api, h.project.ID
	b := newBrowser(t, chrome)
	b.signIn(h)

	// The status popover lists the runner with its tasks running of its
	// slots, and opens its page in the Runners sheet.
	b.openStatus(`/^(Idle|Busy) \d+\/\d+$/.test(document.querySelector("#status-list .status-runner .status-runner-count")?.textContent || "")`)
	b.until("open the runner's page", `document.querySelector("#runners-sheet").open && !!document.querySelector("#runners-main .current .runner-title")`,
		chromedp.Click(chromedp.CSS(`#status-list .status-runner:not(.status-runner-more)`)))
	b.until("close the Runners sheet", `!document.querySelector("#runners-sheet").open`, chromedp.KeyEvent(kb.Escape))

	// Create a task from the quick sheet, queued right away.
	// The sheet's clicks retry until they take: under load a click can land
	// while the page is still settling and miss. Each has its effect at once
	// (the sheet opens, the sheet closes as the task is sent), so a click is
	// only repeated when the one before it didn't land.
	b.until("open the new task sheet", `document.querySelector("#quick-sheet").open`, chromedp.Click(chromedp.ID("new-todo")))
	b.do("wait for the sheet", chromedp.WaitVisible(chromedp.CSS(`#quick-sheet[open] #quick-rows .quick-row`)))
	b.waitJS("the task's row focused", `document.activeElement?.matches("#quick-rows .quick-row")`)
	b.typeInto("write the task", `#quick-rows .quick-row`, "Add a done file")
	// It ends as the full form does: Queue, or Save draft as the primary button.
	b.waitJS("Queue and Save draft", `[...document.querySelectorAll("#quick-form .sheet-actions .btn")].map((e) => e.textContent.trim()).join() === "Queue,Save draft" &&
		document.querySelector("#quick-form .sheet-actions .btn.primary").value === "draft"`)
	// The sheet closes as the task is sent; a failed send opens it again with
	// the text kept, so a repeated click sends the task again.
	b.until("queue the task and the sheet to close", `!document.querySelector("#quick-sheet").open`,
		chromedp.Click(chromedp.CSS(`#quick-form button[value=queue]:not(:disabled)`)))
	first := waitTodo(t, api, pid, "Add a done file")

	// See it run: it lands in Review, and its timeline shows the agent's work.
	b.waitCard(first, "review")
	b.openTask(first)
	b.waitJS("the agent's output in the timeline", `document.querySelector("#d-chat-log")?.textContent.includes("Working on: Add a done file")`)

	// Review: comment on a line of the diff, and send the comment for rework.
	b.do("show the changes", chromedp.Click(chromedp.CSS(`.pane-tabs button[data-pane=diff]`)))
	b.waitJS("the diff", `document.querySelector("#d-diff")?.textContent.includes("done-by-runner.txt")`)
	b.clickText(`#d-diff details.diff-file > summary`, "done-by-runner.txt")
	// From the keyboard: each line's comment button opens the box on Enter.
	b.do("comment on a line",
		chromedp.Focus(chromedp.CSS(`#d-diff .diff-lines > div[data-ln][data-file="done-by-runner.txt"] button.ln-comment`)),
		chromedp.KeyEvent("\r"),
		chromedp.WaitVisible(chromedp.CSS(`#d-diff .comment-box textarea`)),
	)
	b.waitJS("the comment box focused", `document.activeElement?.matches("#d-diff .comment-box textarea")`)
	b.do("write the comment",
		chromedp.SendKeys(chromedp.CSS(`#d-diff .comment-box textarea`), "Say it louder"),
		chromedp.Click(chromedp.CSS(`#d-diff .comment-box button.primary`)),
	)
	// The comment is stored with the task (so it outlives a reload), and shows under its line.
	b.waitJS("the comment under its line", `document.querySelector("#d-diff .diff-lines .comment")?.textContent.includes("Say it louder")`)
	var stored struct {
		Comments []struct{ File, Text string }
	}
	api.must("GET", "/api/todos/"+first, nil, http.StatusOK, &stored)
	if len(stored.Comments) != 1 || stored.Comments[0].File != "done-by-runner.txt" || stored.Comments[0].Text != "Say it louder" {
		t.Fatalf("the comment stored with the task: %+v", stored.Comments)
	}
	b.waitJS("the comments bar", `document.querySelector("#d-diff .comments-bar")?.textContent.includes("1 comment to send")`)
	b.clickText("#d-actions button", "Send rework (1)…")
	b.do("add a note",
		chromedp.WaitVisible(chromedp.ID("ask-input")),
		chromedp.SendKeys(chromedp.ID("ask-input"), "And add a rework file"),
	)
	b.waitJS("the note written", `document.querySelector("#ask-input").value === "And add a rework file"`)
	b.until("send it back", `!document.querySelector("#ask-sheet").open`, chromedp.Click(chromedp.ID("ask-ok")))
	waitStatus(t, api, "/api/todos/"+first, "review", func(td todo) bool { return td.Status == "review" && td.Runs > 1 })
	if _, diff := api.try("GET", "/api/todos/"+first+"/diff", nil); !strings.Contains(diff, "rework-by-runner.txt") ||
		!strings.Contains(diff, "Say it louder") || !strings.Contains(diff, "done-by-runner.txt, line ") || !strings.Contains(diff, "And add a rework file") {
		t.Fatalf("the rework didn't get the comment and the note:\n%s", diff)
	}
	b.waitJS("the reworked diff", `document.querySelector("#d-diff")?.textContent.includes("rework-by-runner.txt")`)

	// Back in Review after the rework, Changes shows only what changed since
	// the last review (the runner kept the commit reviewed), and the comment
	// sent with the rework, marked as sent; its line isn't in this diff.
	sinceFiles := `[...document.querySelectorAll("#d-diff details.diff-file .path")].map((e) => e.textContent).join()`
	b.waitJS("the changes since the last review", `document.querySelector("#d-diff .since-label")?.textContent === "Changes since your last review (round 2)" && `+
		sinceFiles+` === "rework-by-runner.txt"`)
	b.waitJS("the sent comment", `[...document.querySelectorAll("#d-diff .since-sent .comment.sent")].some((c) => c.textContent.includes("Sent") && c.textContent.includes("Say it louder"))`)
	// On a phone the bar wraps instead of scrolling sideways.
	b.do("a phone's screen", chromedp.EmulateViewport(390, 844))
	b.waitJS("the bar fits a phone", `(() => { const bar = document.querySelector("#d-diff .since-bar"); return !!bar && bar.offsetWidth > 0 && bar.scrollWidth <= bar.clientWidth + 1; })()`)
	b.do("a wide screen again", chromedp.EmulateViewport(1600, 1000))
	// The switch shows the full diff against main, and the choice is kept
	// for the task (the rest of this flow sees the full diff).
	b.until("show all changes", `document.querySelector("#d-diff .since-label")?.textContent === "All changes against main" && `+
		sinceFiles+`.includes("done-by-runner.txt")`,
		chromedp.Click(chromedp.CSS(`#d-diff .since-switch input`)))
	b.waitJS("the choice kept", `JSON.parse(localStorage.getItem("dash.diffFull") || "{}")[`+fmt.Sprintf("%q", first)+`] === 1 && document.querySelector("#d-diff .since-switch input").checked`)

	// Rework from the task chat: the switch above its box sends to the agent
	// instead of the side chat, and the send button's label follows it.
	b.do("show the timeline", chromedp.Click(chromedp.CSS(`.pane-tabs button[data-pane=timeline]`)))
	sendText := `document.querySelector("#d-chat-form .send-text")?.textContent`
	b.waitJS("the chat set to Ask Claude", sendText+` === "Ask" && document.querySelector('#d-chat-mode [data-mode=chat]').getAttribute("aria-checked") === "true"`)
	b.until("switch to Rework", sendText+` === "Rework" && document.querySelector('#d-chat-mode [data-mode=rework]').getAttribute("aria-checked") === "true"`,
		chromedp.Click(chromedp.CSS(`#d-chat-mode button[data-mode=rework]:not(:disabled)`)))
	b.do("write the rework", chromedp.SendKeys(chromedp.CSS(`#d-chat-form textarea`), "Rework from the chat"))
	b.waitJS("the rework written", `document.querySelector("#d-chat-form textarea").value === "Rework from the chat"`)
	b.do("send it with Enter", chromedp.SendKeys(chromedp.CSS(`#d-chat-form textarea`), "\r"))
	waitStatus(t, api, "/api/todos/"+first, "review", func(td todo) bool { return td.Status == "review" && td.Runs > 2 })
	if _, diff := api.try("GET", "/api/todos/"+first+"/diff", nil); !strings.Contains(diff, "Rework from the chat") {
		t.Fatalf("the rework didn't get the chat's text:\n%s", diff)
	}
	b.waitJS("the box emptied", `document.querySelector("#d-chat-form textarea").value === ""`)
	b.do("show the changes again", chromedp.Click(chromedp.CSS(`.pane-tabs button[data-pane=diff]`)))
	b.waitJS("the diff again", `document.querySelector("#d-diff")?.textContent.includes("done-by-runner.txt")`)

	// Edit a file of the change before approving: committed on the task's
	// branch on the runner, and merged with the rest.
	b.until("open the file to edit", `document.querySelector("#diff-edit-sheet").open`,
		chromedp.Click(chromedp.CSS(`#d-diff details.diff-file > summary button.diff-edit[aria-label="Edit done-by-runner.txt"]`)))
	b.do("edit it",
		chromedp.WaitVisible(chromedp.CSS(`#diff-edit-sheet .cm-content`)),
		chromedp.Click(chromedp.CSS(`#diff-edit-sheet .cm-content`)),
		chromedp.KeyEvent("Edited in review\r"),
	)
	b.waitJS("the edit typed", `document.querySelector("#diff-edit-text").value.includes("Edited in review")`)
	b.until("save the edit", `!document.querySelector("#diff-edit-sheet").open`, chromedp.Click(chromedp.CSS(`#diff-edit-save:not(:disabled)`)))
	b.waitJS("the edit in the diff", `document.querySelector("#d-diff")?.textContent.includes("Edited in review")`)

	// Approve and merge: the change reaches origin's main. The saved edit
	// refreshes the task, which may draw its buttons again under the click.
	b.clickTextUntil("#d-actions button", "Approve", `[...document.querySelectorAll(".toast")].some((e) => e.textContent.includes("Approved"))`)
	waitStatus(t, api, "/api/todos/"+first, "merged", nil)
	b.waitCard(first, "done")
	files := run(t, "", h.gitEnv, "git", "--git-dir", h.origin, "ls-tree", "--name-only", "main")
	if !strings.Contains(files, "done-by-runner.txt") || !strings.Contains(files, "rework-by-runner.txt") {
		t.Fatalf("origin's main after the merge: %s", files)
	}
	if got := run(t, "", h.gitEnv, "git", "--git-dir", h.origin, "show", "main:done-by-runner.txt"); !strings.Contains(got, "Edited in review") {
		t.Fatalf("the edit made in review didn't land: %q", got)
	}
	// Approving closes the task's pane by itself.
	b.waitJS("the task pane closed on approval", `document.querySelector("#detail").hidden`)

	// Drag and drop: a draft dragged to Queued runs.
	var second struct{ ID string }
	api.must("POST", "/api/projects/"+pid+"/todos", map[string]any{"title": "Dragged", "prompt": "Run when dragged"},
		http.StatusCreated, &second)
	b.waitCard(second.ID, "draft")
	b.drag(second.ID, "draft", "queued")
	waitStatus(t, api, "/api/todos/"+second.ID, "review", nil)
	b.waitCard(second.ID, "review")

	// Permission approval: a task asks to run a command; allow it on the
	// board. In a project of the runner's own (the platform admin sees the
	// runner's projects, through the hub): the hub's projects can't show
	// their runners' permission requests yet.
	const peer = "/peer/laptop"
	var local struct{ ID string }
	api.must("POST", peer+"/api/projects", map[string]any{"name": "local"}, http.StatusCreated, &local)
	b.clickTextUntil(`#side-project-list li:not(.side-all) .side-project`, "local", `document.querySelector("#project-name")?.textContent === "local"`)
	var third struct{ ID string }
	api.must("POST", peer+"/api/projects/"+local.ID+"/todos", map[string]any{"title": "Needs a command", "prompt": "ask permission to run a command", "enqueue": true},
		http.StatusCreated, &third)
	b.waitJS("the permission request", `[...document.querySelectorAll("#perm-banner .perm")].some((p) => p.textContent.includes("echo fake-permission-check"))`)
	// y answers only a request on screen: not from another page, nor from
	// Needs you with nothing open (the runner's request isn't listed there).
	blur := `document.activeElement?.blur(), document.querySelectorAll(".toast").forEach((t) => t.remove()), true`
	for _, view := range []string{"history", "needs"} {
		b.until("open "+view, `document.querySelector("#view-`+view+`.active")`, chromedp.Click(chromedp.CSS(`.nav [data-view=`+view+`]`)))
		b.waitJS("focus off the nav", blur)
		b.do("press y on "+view, chromedp.KeyEvent("y"))
		b.waitJS("nothing to answer on "+view, `[...document.querySelectorAll(".toast")].some((t) => t.textContent.includes("No permission request in view"))`)
	}
	b.until("back to the board", `document.querySelector("#view-board.active")`, chromedp.Click(chromedp.CSS(`.nav [data-view=board]`)))
	b.waitJS("the request still waiting", `!!document.querySelector("#perm-banner .perm")`)
	b.waitJS("focus off the nav again", blur)
	b.do("allow the command with y", chromedp.KeyEvent("y"))
	waitStatus(t, api, peer+"/api/todos/"+third.ID, "review", nil)
	b.waitCard(third.ID, "review")
	b.waitJS("the permission request to go", `!document.querySelector("#perm-banner .perm")`)
	if _, diff := api.try("GET", peer+"/api/todos/"+third.ID+"/diff", nil); !strings.Contains(diff, "permission.txt") || !strings.Contains(diff, "+allow") {
		t.Fatalf("the run wasn't allowed its command:\n%s", diff)
	}
}

// Split a large task: from the full task form, Claude (on the user's
// runner) proposes tasks; one is edited, another added, and saving makes
// them drafts, the second waiting for the first.
func TestBrowserSplitTask(t *testing.T) {
	chrome := needChrome(t)
	h := startRunnerHub(t)
	api, pid := h.api, h.project.ID
	b := newBrowser(t, chrome)
	b.signIn(h)

	b.until("open the new task sheet", `document.querySelector("#quick-sheet").open`, chromedp.Click(chromedp.ID("new-todo")))
	b.typeInto("write the task", `#quick-sheet[open] #quick-rows .quick-row`, "Add accounts")
	b.moreOptions("open the full form")
	b.waitJS("the instructions carried over", `document.querySelector("#todo-form").prompt.value === "Add accounts"`)
	b.until("split it", `document.querySelector("#split-sheet").open`, chromedp.Click(chromedp.CSS(`#todo-split:not(:disabled)`)))
	b.waitJS("Claude's two tasks", `document.querySelectorAll("#split-parts .split-part").length === 2 &&
		[...document.querySelectorAll("#split-parts .split-part:nth-child(2) .split-dep[aria-pressed=true]")].map((e) => e.textContent).join() === "1"`)
	b.do("edit the first title", chromedp.SendKeys(chromedp.CSS(`#split-parts .split-part:first-child .split-title`), " first"))
	b.waitJS("the title edited", `document.querySelector("#split-parts .split-title").value === "Add the users table first"`)
	// The sheet may still be sliding in, and a click that misses the
	// moving button adds nothing: click until the third task is there.
	b.until("add a task", `document.querySelectorAll("#split-parts .split-part").length === 3`, chromedp.Click(chromedp.ID("split-add")))
	b.do("write it", chromedp.SendKeys(chromedp.CSS(`#split-parts .split-part:nth-child(3) .split-prompt`), "Document accounts"))
	b.waitJS("three tasks", `document.querySelectorAll("#split-parts .split-part").length === 3 && document.querySelector("#split-form button[value=draft]").textContent.trim() === "Save draft"`)
	b.until("save them", `!document.querySelector("#todo-sheet").open`, chromedp.Click(chromedp.CSS(`#split-form button[value=draft]`)))
	b.waitJS("the toast", `[...document.querySelectorAll("#toasts .toast")].some((e) => e.textContent.includes("Saved 3 drafts"))`)

	var todos []struct {
		ID, Title, Prompt, Status string
		DependsOn                 []string `json:"depends_on"`
	}
	api.must("GET", "/api/projects/"+pid+"/todos", nil, http.StatusOK, &todos)
	byPrompt := map[string]int{}
	for i, td := range todos {
		byPrompt[td.Prompt] = i
		if td.Status != "draft" {
			t.Errorf("task %q is %s, want a draft", td.Prompt, td.Status)
		}
	}
	first, ok1 := byPrompt["Create the users table."]
	second, ok2 := byPrompt["Build the signup form on the users table."]
	_, ok3 := byPrompt["Document accounts"]
	if len(todos) != 3 || !ok1 || !ok2 || !ok3 {
		t.Fatalf("tasks after the split: %+v", todos)
	}
	if todos[first].Title != "Add the users table first" || !slices.Equal(todos[second].DependsOn, []string{todos[first].ID}) {
		t.Errorf("tasks after the split: %+v", todos)
	}
}

// A personal webhook, in Account → Notifications: add one, send it a test and
// read its delivery history. The summary can go to it at once.
func TestBrowserPersonalWebhook(t *testing.T) {
	chrome := needChrome(t)
	got := make(chan string, 10)
	recv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got <- r.Header.Get("Dash-Event")
	}))
	t.Cleanup(recv.Close)
	h := startRunnerHub(t)
	b := newBrowser(t, chrome)
	b.signIn(h)

	b.until("open the account menu", `document.querySelector("#foot-menu").open`, chromedp.Click(chromedp.CSS(`#foot-menu > summary`)))
	b.until("open Account at General", `document.querySelector("#account-sheet").open && document.querySelector("#account-sheet-section-general").classList.contains("current")`, chromedp.Click(chromedp.ID("account-open")))
	b.until("pick Notifications", `document.querySelector("#account-sheet-section-notifications").classList.contains("current")`, chromedp.Click(chromedp.ID("account-sheet-rail-notifications")))
	b.waitJS("no My webhooks or Browser notifications any more", `!document.querySelector("#account-sheet .rail-item[data-rail=webhooks], #account-sheet .rail-item[data-rail=notify]")`)
	b.waitJS("the push switch for this browser", `document.querySelector("#notify-form [name=notify][form=prefs-form]")`)
	b.waitJS("the empty list", `document.querySelector("#me-webhooks").textContent.includes("No webhooks yet")`)
	b.until("add one", `document.querySelector("#webhook-sheet").open`, chromedp.Click(chromedp.ID("me-webhook-add")))
	b.waitJS("the personal form", `document.querySelector("#webhook-title").textContent === "Add personal webhook"`)
	b.do("pick JSON", chromedp.Click(chromedp.CSS(`#webhook-form input[name=format][value=json]`)))
	b.waitJS("the hint of a new JSON webhook", `document.querySelector("#webhook-format-hint").textContent.startsWith("Dash shows the signing secret once")`)
	b.typeInto("type the URL", `#webhook-form input[name=url]`, recv.URL+"/mine")
	b.typeInto("type the name", `#webhook-form input[name=name]`, "My receiver")
	b.until("save it", `!document.querySelector("#webhook-sheet").open`, chromedp.Click(chromedp.CSS(`#webhook-form button[value=save]`)))
	b.waitJS("the webhook and its secret", `document.querySelector("#me-webhooks").textContent.includes("My receiver") && !document.querySelector("#me-webhook-secret").hidden`)
	b.waitJS("the summary can go to it", `document.querySelector("#notify-dests").textContent.includes("My receiver")`)

	b.do("send a test", chromedp.Click(chromedp.CSS(`#me-webhooks .webhook-actions button`)))
	select {
	case ev := <-got:
		if ev != "webhook.test" {
			t.Fatalf("received %q", ev)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("no test delivery")
	}
	b.waitJS("its status", `document.querySelector("#me-webhooks .item-sub")?.textContent.includes("Test delivered")`)
	b.waitJS("the History button", markText("#me-webhooks .webhook-actions button", "History"))
	b.do("open its history", chromedp.Click(chromedp.CSS(`[data-e2e-click]`)))
	b.waitJS("the test delivery in it", `[...document.querySelectorAll("#me-webhooks .webhook-history li")].some((e) => e.textContent.includes("Test") && e.textContent.includes("HTTP 200"))`)

	// Only adding a webhook shows its signing secret: editing one points to Rotate secret….
	openEdit := func() {
		t.Helper()
		b.waitJS("the Edit button", markText("#me-webhooks .webhook-actions button", "Edit…"))
		b.until("edit it", `document.querySelector("#webhook-sheet").open`, chromedp.Click(chromedp.CSS(`[data-e2e-click]`)))
	}
	openEdit()
	b.waitJS("the hint of a JSON webhook", `document.querySelector("#webhook-format-hint").textContent.startsWith("Saving keeps the signing secret.")`)
	b.do("pick ntfy", chromedp.Click(chromedp.CSS(`#webhook-form input[name=format][value=ntfy]`)))
	b.until("save it as ntfy", `!document.querySelector("#webhook-sheet").open`, chromedp.Click(chromedp.CSS(`#webhook-form button[value=save]`)))
	b.waitJS("it is ntfy now", `document.querySelector("#me-webhooks .runner-name").textContent.includes("ntfy")`)
	openEdit()
	b.do("switch back to JSON", chromedp.Click(chromedp.CSS(`#webhook-form input[name=format][value=json]`)))
	b.waitJS("the hint after a switch to JSON", `document.querySelector("#webhook-format-hint").textContent.startsWith("To get the signing secret, save, then choose Rotate secret…")`)

	// It isn't the project's.
	var hooks struct {
		Webhooks []json.RawMessage `json:"webhooks"`
	}
	h.api.must("GET", "/api/projects/"+h.project.ID+"/webhooks", nil, http.StatusOK, &hooks)
	if len(hooks.Webhooks) != 0 {
		t.Fatalf("the project's webhooks: %s", hooks.Webhooks)
	}
}

// Account → Notifications, wide and on a phone: without SMTP the email
// summary is greyed out; a daily summary to a personal webhook saves, in the
// browser's time zone, and Send the summary now delivers it there.
func TestBrowserNotificationSettings(t *testing.T) {
	chrome := needChrome(t)
	got := make(chan string, 10)
	recv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got <- r.Header.Get("Dash-Event")
	}))
	t.Cleanup(recv.Close)
	h := startRunnerHub(t)
	var hook struct {
		Webhook struct{ ID string } `json:"webhook"`
	}
	h.api.must("POST", "/api/me/webhooks", map[string]any{"url": recv.URL, "format": "json", "name": "My receiver", "events": []string{}}, http.StatusCreated, &hook)
	shot := func(b *browser, name string) {
		if dir := os.Getenv("DASH_TEST_SHOTS"); dir != "" {
			buf, err := chromedp.Run(b.ctx, chromedp.FullScreenshot(90))
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, name+".jpg"), buf, 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	open := func(b *browser, phone bool) {
		if phone {
			// On a phone the account menu is in the drawer, off screen until Menu opens it.
			b.openDrawer("")
		}
		b.until("open the account menu", `document.querySelector("#foot-menu").open || document.querySelector("#account-sheet").open`,
			chromedp.Click(chromedp.CSS(`#foot-menu > summary`)))
		b.until("open Account", `document.querySelector("#account-sheet").open`, chromedp.Click(chromedp.ID("account-open")))
		b.until("pick Notifications", `document.querySelector("#account-sheet-section-notifications").classList.contains("current")`,
			chromedp.Click(chromedp.ID("account-sheet-rail-notifications")))
		b.waitJS("the settings", `document.querySelector("#notify-dests").textContent.includes("My receiver")`)
	}

	b := newBrowser(t, chrome)
	b.signIn(h)
	open(b, false)
	b.waitJS("email greyed out", `document.querySelector("#notify-form").email.disabled && !document.querySelector("#notify-email-note").hidden`)
	b.waitJS("the webhooks in the same section", `document.querySelector("#account-sheet-section-notifications #me-webhooks").textContent.includes("My receiver")`)
	if _, err := chromedp.Run(b.ctx, chromedp.Evaluate[bool](`(() => {
		const f = document.querySelector("#notify-form");
		f.summary.value = "daily";
		f.time.value = "07:45";
		f.dispatchEvent(new Event("change"));
		f.querySelector('input[name=dest]').click();
		f.querySelector('input[name=push][value="issue.new"]').click();
		return true;
	})()`)); err != nil {
		b.fail("choose a daily summary to the webhook", err)
	}
	shot(b, "notifications-wide")
	// No Save button: each change saves as it is made.
	b.waitJS("the next summary shown", `document.querySelector("#notify-state").textContent.includes("Next summary")`)
	var view struct {
		Settings struct {
			Summary, Time string
			TimeZone      string   `json:"time_zone"`
			Webhooks      []string `json:"webhooks"`
			Push          []string `json:"push"`
		} `json:"settings"`
	}
	h.api.must("GET", "/api/me/notifications", nil, http.StatusOK, &view)
	if s := view.Settings; s.Summary != "daily" || s.Time != "07:45" || s.TimeZone == "" || len(s.Webhooks) != 1 || s.Webhooks[0] != hook.Webhook.ID ||
		!slices.Contains(s.Push, "issue.new") {
		t.Fatalf("saved %+v", s)
	}
	b.do("send a summary now", chromedp.Click(chromedp.ID("notify-test")))
	select {
	case ev := <-got:
		if ev != "summary" {
			t.Fatalf("received %q", ev)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("no summary delivered")
	}
	b.waitJS("how it went", `[...document.querySelectorAll(".toast")].some((t) => t.textContent.includes("Summary sent"))`)

	// On a phone: the rail is a strip across the top, the section fits.
	phone := newBrowser(t, chrome)
	phone.signIn(h)
	phone.do("a phone's screen", chromedp.EmulateViewport(390, 844, chromedp.EmulatePortrait, chromedp.EmulateMobile, chromedp.EmulateTouch))
	open(phone, true)
	phone.waitJS("no sideways scrolling", `document.querySelector("#account-sheet-section-notifications").scrollWidth <= document.querySelector("#account-sheet-section-notifications").clientWidth + 1`)
	phone.waitJS("the saved summary", `document.querySelector("#notify-form").summary.value === "daily"`)
	shot(phone, "notifications-phone")
}

// The History view's commit pane, on a project whose clone is on a runner:
// select a commit, open a changed file's diff, move with j/k and the arrow
// keys, follow a parent link and close the pane with Esc.
func TestBrowserHistoryCommitPane(t *testing.T) {
	endToEnd(t)
	chrome := needChrome(t)
	h := startRunnerHub(t)
	api, pid := h.api, h.project.ID

	// A second commit on origin, pulled into the runner's clone.
	work := filepath.Join(t.TempDir(), "work")
	run(t, "", h.gitEnv, "git", "clone", "-q", h.origin, work)
	if err := os.WriteFile(filepath.Join(work, "notes.txt"), []byte("hello history\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run(t, work, h.gitEnv, "git", "add", ".")
	run(t, work, h.gitEnv, "git", "commit", "-q", "-m", "Add notes\n\nA body line.")
	run(t, work, h.gitEnv, "git", "push", "-q", "origin", "main")
	waitFor(t, nil, "the runner's clone to pull the commit", func() bool {
		api.try("POST", "/api/projects/"+pid+"/remote/pull", nil)
		code, body := api.try("GET", "/api/projects/"+pid+"/graph", nil)
		var g struct{ Commits []struct{ Subject string } }
		return code == http.StatusOK && json.Unmarshal([]byte(body), &g) == nil && len(g.Commits) == 2
	})

	b := newBrowser(t, chrome)
	b.signIn(h)
	b.until("open History", `document.querySelector("#view-history.active")`,
		chromedp.Click(chromedp.CSS(`.nav [data-view=history]`)))
	b.waitJS("both commits", `document.querySelectorAll("#graph li").length === 2`)

	title := func(s string) string {
		return fmt.Sprintf(`!document.querySelector("#commit-detail").hidden && document.querySelector("#cd-title").textContent === %q`, s)
	}
	selected := func(i int) string {
		return fmt.Sprintf(`document.querySelectorAll("#graph li")[%d].classList.contains("selected") && document.querySelectorAll("#graph li.selected").length === 1`, i)
	}
	b.until("select the newest commit", title("Add notes"), chromedp.Click(chromedp.CSS(`#graph li:first-child .graph-commit`)))
	b.waitJS("its row selected", selected(0))
	b.waitJS("its message and files", `document.querySelector("#cd-message").textContent === "A body line." && document.querySelector("#cd-files").textContent.includes("notes.txt")`)
	b.waitJS("the actions in the head", `[...document.querySelectorAll("#cd-actions button")].map((e) => e.textContent).join("|").includes("Copy SHA")`)
	// On a desktop the files are listed beside the diff, the first one selected.
	b.waitJS("the first file selected", `document.querySelector("#cd-files [role=option][aria-selected=true]")?.dataset.path === "notes.txt"`)
	b.waitJS("the file's diff", `document.querySelector("#cd-diff .diff-lines")?.textContent.includes("+hello history")`)
	// n steps through the files (just the one here) instead of opening the new-task sheet.
	b.do("press n", chromedp.KeyEvent("n"))
	b.waitJS("still the file, no sheet", `!document.querySelector("dialog[open]") && document.querySelector("#cd-files [aria-selected=true]")?.dataset.path === "notes.txt"`)

	// j moves to the older commit (focus is on the row), k and ArrowDown back and forth.
	b.do("press j", chromedp.KeyEvent("j"))
	b.waitJS("the older commit shown", title("first")+` && document.querySelector("#cd-files").textContent.includes("README.md")`)
	b.waitJS("its first file's diff", `document.querySelector("#cd-diff").dataset.path === "README.md" && document.querySelector("#cd-diff .diff-lines div")`)
	b.waitJS("its row selected", selected(1))
	b.do("press k", chromedp.KeyEvent("k"))
	b.waitJS("the newer commit again", title("Add notes")+` && document.querySelector("#cd-files").textContent.includes("notes.txt")`)
	b.do("press ArrowDown", chromedp.KeyEvent(kb.ArrowDown))
	b.waitJS("the older commit again", title("first"))
	b.do("press ArrowUp", chromedp.KeyEvent(kb.ArrowUp))
	b.waitJS("back to the newest", title("Add notes")+` && document.querySelector("#cd-facts").textContent.includes("Parent")`)

	// The parent link selects the parent.
	b.do("follow the parent", chromedp.Click(chromedp.CSS(`#cd-facts .commit-parent`)))
	b.waitJS("the parent shown", title("first")+" && "+selected(1))

	// The selection survives a refresh of the graph.
	b.do("refresh the graph", chromedp.Click(chromedp.CSS(`.nav [data-view=history]`)))
	b.waitJS("still selected", selected(1))

	// Esc closes the pane and clears the selection.
	// (Focus off the History nav button, whose list takes Esc for itself.)
	if _, err := chromedp.Run(b.ctx, chromedp.Evaluate[bool](`document.activeElement?.blur(), true`)); err != nil {
		t.Fatal(err)
	}
	b.do("press Esc", chromedp.KeyEvent(kb.Escape))
	b.waitJS("the pane closed", `document.querySelector("#commit-detail").hidden && !document.querySelector("#graph li.selected")`)

	// Refresh fetches origin now: a commit pushed from elsewhere shows at once.
	if err := os.WriteFile(filepath.Join(work, "more.txt"), []byte("more\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run(t, work, h.gitEnv, "git", "add", ".")
	run(t, work, h.gitEnv, "git", "commit", "-q", "-m", "Pushed from elsewhere")
	run(t, work, h.gitEnv, "git", "push", "-q", "origin", "main")
	b.waitJS("the Refresh button", `!document.querySelector("#graph-refresh").hidden && document.querySelector("#graph-refresh").getClientRects().length`)
	b.do("click Refresh", chromedp.Click(chromedp.ID("graph-refresh")))
	b.waitJS("the new commit", `document.querySelectorAll("#graph li").length === 3 && document.querySelector("#graph li:first-child .graph-subject").textContent === "Pushed from elsewhere"`)
	b.waitJS("the toast", `[...document.querySelectorAll(".toast")].some((e) => e.textContent.includes("1 new commit from origin"))`)
	b.waitJS("the button ready again", `!document.querySelector("#graph-refresh").disabled`)
	// r does the same, and on a phone the button is still there.
	b.do("press r", chromedp.KeyEvent("r"))
	b.waitJS("up to date", `[...document.querySelectorAll(".toast")].some((e) => e.textContent.includes("Up to date"))`)
	b.do("a phone's screen", chromedp.EmulateViewport(390, 844, chromedp.EmulatePortrait, chromedp.EmulateMobile, chromedp.EmulateTouch))
	b.waitJS("Refresh on a phone", `(() => { const r = document.querySelector("#graph-refresh").getBoundingClientRect(); return r.width > 0 && r.right <= innerWidth; })()`)
}

// Needs you: tasks waiting for review are listed oldest first with a count
// on the nav entry; j and Enter open one beside the list, Approve merges it
// and the pane moves on to the next row, Esc closes it. On a phone the pane
// is full screen and Back closes it.
func TestBrowserNeedsYou(t *testing.T) {
	endToEnd(t)
	chrome := needChrome(t)
	h := startRunnerHub(t)
	api, pid := h.api, h.project.ID
	var ids []string
	for _, title := range []string{"First to review", "Second to review"} {
		var td struct{ ID string }
		api.must("POST", "/api/projects/"+pid+"/todos", map[string]any{"title": title, "prompt": "Add a file for " + title, "enqueue": true},
			http.StatusCreated, &td)
		ids = append(ids, td.ID)
	}
	for _, id := range ids {
		waitStatus(t, api, "/api/todos/"+id, "review", nil)
	}
	// The list's order is the server's: oldest first.
	var needs []struct {
		Kind string
		Todo struct{ ID, Title string }
	}
	api.must("GET", "/api/needs", nil, http.StatusOK, &needs)
	if len(needs) != 2 || needs[0].Kind != "review" || needs[1].Kind != "review" {
		t.Fatalf("GET /api/needs: %+v", needs)
	}

	api.must("POST", "/api/projects", map[string]any{"name": "shop", "remote_url": "https://example.com/shop.git", "runs_on": []string{"any"}}, http.StatusCreated, nil)

	b := newBrowser(t, chrome)
	b.signIn(h)
	b.waitJS("the count on the nav entry", `document.querySelector("#needs-badge")?.textContent === "2" && !document.querySelector("#needs-badge").hidden`)
	// The tab's title has the same count, whichever project is open.
	for _, name := range []string{"shop", "app"} {
		b.clickTextUntil(`#side-project-list li:not(.side-all) .side-project`, name, fmt.Sprintf(`document.querySelector("#project-name")?.textContent === %q`, name))
		b.waitJS("the count in the title on "+name, fmt.Sprintf(`document.title === %q`, "(2) "+name+" | Dash"))
	}
	b.until("open Needs you", `document.querySelector("#view-needs.active")`, chromedp.Click(chromedp.CSS(`.nav [data-view=needs]`)))
	// The switch to the page is animated (a view transition), and clicks
	// land on nothing until it is over.
	b.waitJS("the switch over", `!document.getAnimations().some((a) => a.effect?.pseudoElement?.startsWith("::view-transition"))`)
	rows := `[...document.querySelectorAll("#needs-list li")]`
	b.waitJS("both rows, oldest first", fmt.Sprintf(`%s.map((li) => li.querySelector(".need-title").textContent).join("|") === %q && %s.every((li) => li.querySelector(".need-kind").textContent === "Review")`,
		rows, needs[0].Todo.Title+"|"+needs[1].Todo.Title, rows))
	b.waitJS("the project and the wait on each row", rows+`.every((li) => li.textContent.includes("app") && li.querySelector(".need-age").textContent)`)

	// j selects the first row, Enter opens it in the pane beside the list.
	// (Focus off the nav button, whose list takes j and k for itself.)
	if _, err := chromedp.Run(b.ctx, chromedp.Evaluate[bool](`document.activeElement?.blur(), true`)); err != nil {
		t.Fatal(err)
	}
	title := func(s string) string {
		return fmt.Sprintf(`!document.querySelector("#need-detail").hidden && document.querySelector("#nd-title").textContent === %q`, s)
	}
	// A permission request listed first: y opens the row selected, to be read
	// before it is answered, and does nothing on an open item that isn't a
	// request.
	list := func(what, change string) {
		b.waitJS(what, `(import("/app/needs.js").then(async (m) => {
			const { state } = await import("/app/state.js"), l = state.needs.list;
			`+change+`
			m.renderNeeds();
		}), true)`)
	}
	list("add a request", `if (!l.some((n) => n.perm)) l.unshift({ kind: "permission", since: new Date().toISOString(), project_id: l[0].project_id,
		perm: { id: "e2e-perm", tool: "Bash", input: { command: "echo e2e-needs" } } });`)
	b.waitJS("the request listed", rows+`.length === 3`)
	b.do("select the request", chromedp.KeyEvent("j"))
	b.waitJS("the request selected", rows+`[0]?.classList.contains("selected") && document.querySelector("#need-detail").hidden`)
	b.do("press y on the selected row", chromedp.KeyEvent("y"))
	b.waitJS("the request opened, not answered", `!document.querySelector("#need-detail").hidden && document.querySelector("#nd-perm").textContent.includes("echo e2e-needs") &&
		[...document.querySelectorAll(".toast")].some((t) => t.textContent.includes("Read the request"))`)
	b.do("open the review", chromedp.KeyEvent("j"))
	b.waitJS("the review open", title(needs[0].Todo.Title))
	b.do("press y on the review", chromedp.KeyEvent("y"))
	b.waitJS("no request in the open item", `[...document.querySelectorAll(".toast")].some((t) => t.textContent.includes("No permission request in view"))`)
	list("close it and take the request out", `m.closeNeed(); state.needs.list = l.filter((n) => !n.perm); state.needs.sel = null;`)
	b.waitJS("the reviews only", rows+`.length === 2 && document.querySelector("#need-detail").hidden && !document.querySelector("#needs-list .selected")`)

	b.do("press j", chromedp.KeyEvent("j"))
	b.waitJS("the first row selected", rows+`[0]?.classList.contains("selected")`)
	b.do("press Enter", chromedp.KeyEvent("\r"))
	b.waitJS("the first item open", title(needs[0].Todo.Title))
	b.waitJS("the list beside the pane", `document.querySelector("#needs-list").getBoundingClientRect().right <= document.querySelector("#need-detail").getBoundingClientRect().left + 1`)
	b.waitJS("its changes", `document.querySelector("#nd-diff")?.textContent.includes("done-by-runner.txt")`)
	b.waitJS("the task pane's buttons", `[...document.querySelectorAll("#nd-actions button")].map((e) => e.textContent).join("|").includes("Approve")`)
	b.waitJS("the URL names it", fmt.Sprintf(`location.pathname === %q`, "/needs/"+needs[0].Todo.ID))

	// Approve: it merges, and the pane moves on to the next row.
	b.clickTextUntil("#nd-actions button", "Approve", `[...document.querySelectorAll(".toast")].some((e) => e.textContent.includes("Approved"))`)
	waitStatus(t, api, "/api/todos/"+needs[0].Todo.ID, "merged", nil)
	b.waitJS("the next item open", title(needs[1].Todo.Title))
	b.waitJS("one row left, counted", rows+`.length === 1 && document.querySelector("#needs-badge").textContent === "1" && document.title.startsWith("(1) ")`)

	// Esc closes the pane.
	if _, err := chromedp.Run(b.ctx, chromedp.Evaluate[bool](`document.activeElement?.blur(), true`)); err != nil {
		t.Fatal(err)
	}
	b.do("press Esc", chromedp.KeyEvent(kb.Escape))
	b.waitJS("the pane closed", `document.querySelector("#need-detail").hidden && location.pathname === "/needs"`)

	// On a phone the pane is full screen, and Back closes it.
	b.do("a phone's screen", chromedp.EmulateViewport(390, 844, chromedp.EmulatePortrait, chromedp.EmulateMobile, chromedp.EmulateTouch))
	b.waitJS("Needs you in the bottom nav", `(() => { const r = document.querySelector('.nav [data-view=needs]').getBoundingClientRect(); return r.width > 0 && r.right <= innerWidth; })()`)
	b.until("open the row", title(needs[1].Todo.Title), chromedp.Click(chromedp.CSS(`#needs-list li .need-open`)))
	b.waitJS("full screen", `(() => { const r = document.querySelector("#need-detail").getBoundingClientRect(); return r.left <= 0 && r.width >= innerWidth - 1; })()`)
	b.waitJS("its buttons on screen", `(() => { const r = [...document.querySelectorAll("#nd-actions button")].find((e) => e.textContent.includes("Approve"))?.getBoundingClientRect(); return !!r && r.width > 0 && r.right <= innerWidth; })()`)
	b.waitJS("a Back button", `document.querySelector("#nd-close").getAttribute("aria-label") === "Back"`)
	b.do("go back", chromedp.Click(chromedp.ID("nd-close")))
	b.waitJS("the list again", `document.querySelector("#need-detail").hidden && document.querySelector("#view-needs.active")`)
}

// A CLI project's terminal preview: open it on a task in review, type in
// it, and send the task back with the terminal's transcript as the rework
// notes. In a project of the runner's own, whose runner opens terminals for
// the hub: the preview runs there, reached through the hub.
func TestBrowserTerminalPreview(t *testing.T) {
	endToEnd(t)
	chrome := needChrome(t)
	h := startRunnerHub(t)
	api := h.api
	b := newBrowser(t, chrome)
	b.signIn(h)

	const peer = "/peer/laptop"
	var cli struct{ ID string }
	api.must("POST", peer+"/api/projects", map[string]any{"name": "cli"}, http.StatusCreated, &cli)
	api.must("PATCH", peer+"/api/projects/"+cli.ID, map[string]any{"preview_kind": "terminal"}, http.StatusOK, nil)
	var task struct{ ID string }
	api.must("POST", peer+"/api/projects/"+cli.ID+"/todos", map[string]any{"title": "CLI change", "prompt": "Change the CLI", "enqueue": true},
		http.StatusCreated, &task)
	waitStatus(t, api, peer+"/api/todos/"+task.ID, "review", nil)

	b.clickTextUntil(`#side-project-list li:not(.side-all) .side-project`, "cli", `document.querySelector("#project-name")?.textContent === "cli"`)
	b.waitCard(task.ID, "review")
	b.openTask(task.ID)

	// The Preview button opens a terminal instead of a page; Draw is gone.
	b.clickText("#d-actions button", "Preview")
	b.waitJS("the terminal preview", `!document.querySelector("#pv-term").hidden && !!document.querySelector("#pv-term .xterm") && document.querySelector("#d-preview").dataset.state === "live"`)
	b.waitJS("no Draw button", `getComputedStyle(document.querySelector("#pv-draw-btn")).display === "none" && document.querySelector("#pv-iframe").hidden`)
	b.waitJS("the Live badge", `document.querySelector("#pv-state").textContent.includes("Live")`)
	b.waitJS("Previews (1) in the status", `document.querySelector("#status-list .status-row[data-key=previews]")?.textContent.includes("Previews (1)")`)

	// Type a command: its output shows in the terminal.
	rows := `[...document.querySelectorAll("#pv-term .xterm-rows > div")].map((r) => r.textContent.trimEnd())`
	b.waitJS("the shell's prompt", rows+`.some((r) => r.trim() !== "")`)
	b.typeTerm("#pv-term", "echo hi")
	b.waitJS("hi in the terminal", rows+`.some((r) => r.trim() === "hi")`)

	// Send back with transcript: the terminal's text goes into the rework notes.
	b.do("send back with transcript", chromedp.Click(chromedp.ID("pv-transcript")))
	b.waitJS("the transcript in the notes", `document.querySelector("#ask-sheet").open && /echo hi/.test(document.querySelector("#ask-input").value) && /^hi$/m.test(document.querySelector("#ask-input").value)`)
	b.until("send it back", `!document.querySelector("#ask-sheet").open`, chromedp.Click(chromedp.ID("ask-ok")))
	waitStatus(t, api, peer+"/api/todos/"+task.ID, "review", func(td todo) bool { return td.Runs > 1 })
	if _, diff := api.try("GET", peer+"/api/todos/"+task.ID+"/diff", nil); !strings.Contains(diff, "echo hi") {
		t.Fatalf("the rework didn't get the transcript:\n%s", diff)
	}
}

// Starred projects come first in the sidebar, under Starred; the rest fold
// away under Other projects, the current one staying in sight. Stars are the
// user's, on the server, so they survive a reload; the fold is this browser's.
func TestBrowserStarredProjects(t *testing.T) {
	endToEnd(t)
	chrome := needChrome(t)
	h := startRunnerHub(t)
	api := h.api
	b := newBrowser(t, chrome)
	b.signIn(h)
	const peer = "/peer/laptop"
	var web struct{ ID string }
	api.must("POST", peer+"/api/projects", map[string]any{"name": "lib"}, http.StatusCreated, nil)
	api.must("POST", peer+"/api/projects", map[string]any{"name": "web"}, http.StatusCreated, &web)
	b.do("reload", chromedp.Reload())
	names := `[...document.querySelectorAll("#side-project-list li:not(.side-all) .side-project-name")].map((n) => n.textContent).join(",")`
	b.waitJS("every project, no sections", `document.querySelectorAll("#side-project-list li:not(.side-all) .side-project").length === 3 && !document.querySelector("#side-others-fold") && !document.querySelector(".side-starred-head")`)
	b.clickTextUntil(`#side-project-list li:not(.side-all) .side-project`, "app", `document.querySelector("#project-name")?.textContent === "app"`)

	// Star web from its row: it comes first, the rest fold away, app (the
	// current project) stays in sight under it.
	b.clickIn("#side-project-list li", "web", ".side-star")
	folded := `document.querySelector("#side-others-fold")?.getAttribute("aria-expanded") === "false" && ` +
		`document.querySelector("#side-others-fold").textContent.includes("Other projects (2)") && ` + names + ` === "web,app"`
	b.waitJS("web starred, the rest folded", folded+` && document.querySelector('.side-star[aria-pressed="true"]')?.getAttribute("aria-label") === "Star web"`)
	// The page stars at once and saves after, so wait for the server to have it.
	stars := func() []string {
		var s struct{ Projects []string }
		api.must("GET", "/api/me/starred-projects", nil, http.StatusOK, &s)
		return s.Projects
	}
	waitFor(t, h.hub, "web starred on the server", func() bool { return slices.Equal(stars(), []string{"laptop/" + web.ID}) })
	b.do("reload", chromedp.Reload())
	b.waitJS("still starred after a reload", folded)

	// Open the fold: the others show in their groups; it stays open in this browser.
	b.until("open Other projects", `document.querySelector("#side-others-fold")?.getAttribute("aria-expanded") === "true"`, chromedp.Click(chromedp.ID("side-others-fold")))
	b.waitJS("every project shown once", names+` === "web,app,lib" && document.activeElement?.id === "side-others-fold"`)
	b.do("reload", chromedp.Reload())
	b.waitJS("still open after a reload", `document.querySelector("#side-others-fold")?.getAttribute("aria-expanded") === "true" && `+names+` === "web,app,lib"`)

	// Unstar it from the project menu: the list is as it was.
	b.clickTextUntil(`#side-project-list li:not(.side-all) .side-project`, "web", `document.querySelector("#project-name")?.textContent === "web"`)
	b.until("open the project menu", `document.querySelector("#project-menu").open`, chromedp.Click(chromedp.CSS("#project-menu summary")))
	b.waitJS("Unstar project in the menu", `document.querySelector("#pm-star")?.textContent === "Unstar project"`)
	b.do("unstar web", chromedp.Click(chromedp.ID("pm-star")))
	b.waitJS("no sections again", `!document.querySelector("#side-others-fold") && document.querySelectorAll("#side-project-list li:not(.side-all) .side-project").length === 3`)
	waitFor(t, h.hub, "no stars on the server", func() bool { return len(stars()) == 0 })
}

// The chat pane's tabs: the selected project's (named after it) and General, plus the chats added with
// + in each project (each project its own), plus another project's chat
// while its reply streams or is unread.
func TestBrowserChatTabs(t *testing.T) {
	endToEnd(t)
	chrome := needChrome(t)
	h := startRunnerHub(t)
	api := h.api
	b := newBrowser(t, chrome)
	// Stale tabs from an older version (a shared list) and junk don't break the pane.
	b.do("open the hub", chromedp.Navigate(h.base+"/"))
	b.run("store old tabs", `localStorage.setItem("dash.chatTabs", '["laptop/x"]');
		localStorage.setItem("dash.chatPane", '{"open":false,"tab":"laptop/x","tabs":["laptop/x"],"projectTabs":{"a":"nope","b":[1,null,"b"],"c":["laptop/x"]}}'); true`)
	b.signIn(h)
	const peer = "/peer/laptop"
	for _, name := range []string{"lib", "web"} {
		api.must("POST", peer+"/api/projects", map[string]any{"name": name}, http.StatusCreated, nil)
	}
	b.reload()
	b.waitJS("every project", `document.querySelectorAll("#side-project-list li:not(.side-all) .side-project").length === 3`)
	b.clickTextUntil(`#side-project-list li:not(.side-all) .side-project`, "app", `document.querySelector("#project-name")?.textContent === "app"`)

	tabs := func(want string) {
		b.t.Helper()
		b.waitJS("the tabs "+want, `[...document.querySelectorAll("#chat-tabs .chat-tab-name")].map((n) => n.textContent).join(",") === `+fmt.Sprintf("%q", want))
	}
	options := `[...document.querySelectorAll("#chat-tab-options button .project-name")].map((n) => n.textContent).join(",")`
	b.topMenu("pc-open", `!document.querySelector("#chat-pane").hidden`)
	tabs("app,General")
	b.waitJS("the old tabs no longer stored", `!/"tabs"|nope/.test(localStorage.getItem("dash.chatPane") ?? "")`)

	// + lists the other projects, filters them, and adds the pick as a tab.
	b.until("open the + picker", `!document.querySelector("#chat-tab-picker").hidden`, chromedp.Click(chromedp.ID("chat-tab-add")))
	b.waitJS("the picker with lib and web", `!document.querySelector("#chat-tab-picker").hidden && `+options+` === "lib,web" && document.activeElement?.id === "chat-tab-search"`)
	b.do("search for we", chromedp.SendKeys(chromedp.ID("chat-tab-search"), "we"))
	b.waitJS("only web", options+` === "web"`)
	b.do("pick it", chromedp.SendKeys(chromedp.ID("chat-tab-search"), "\r"))
	b.waitJS("the picker closed", `document.querySelector("#chat-tab-picker").hidden`)
	tabs("app,General,web")
	b.waitJS("web's chat shown", `document.querySelector('#chat-tabs [aria-selected="true"] .chat-tab-name')?.textContent === "web"`)
	b.until("open the + picker again", `!document.querySelector("#chat-tab-picker").hidden`, chromedp.Click(chromedp.ID("chat-tab-add")))
	b.waitJS("only lib left", options+` === "lib"`)
	b.do("close it with Escape", chromedp.SendKeys(chromedp.ID("chat-tab-search"), "\x1b"))
	b.waitJS("the picker closed", `document.querySelector("#chat-tab-picker").hidden`)

	// Another project has its own tabs.
	b.clickTextUntil(`#side-project-list li:not(.side-all) .side-project`, "lib", `document.querySelector("#project-name")?.textContent === "lib"`)
	tabs("lib,General")
	b.until("open the + picker in lib", `!document.querySelector("#chat-tab-picker").hidden`, chromedp.Click(chromedp.ID("chat-tab-add")))
	b.waitJS("app and web", options+` === "app,web"`)
	b.clickText("#chat-tab-options button", "app")
	tabs("lib,General,app")
	b.clickTextUntil(`#side-project-list li:not(.side-all) .side-project`, "app", `document.querySelector("#project-name")?.textContent === "app"`)
	tabs("app,General,web")

	// They survive a reload.
	b.reload()
	b.waitJS("app selected", `document.querySelector("#project-name")?.textContent === "app"`)
	tabs("app,General,web")

	// A reply streaming in a chat you leave keeps its tab until you've seen it.
	hold := h.calls + ".chat-hold"
	if err := os.WriteFile(hold, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Remove(hold) })
	// App's own chat was last picked as lib's "app" tab, so app's own tab already
	// looks selected here: wait for the click itself, or a missed one leaves
	// that tab picked, and it follows us to web below (where it'd be on screen,
	// so never unread).
	b.clickTextUntil("#chat-tabs .chat-tab-current .chat-pane-tab-btn", "app", `JSON.parse(localStorage.getItem("dash.chatPane"))?.tab === "project"`)
	panel := `#chat-pane .chat-panel[data-chat]:not([hidden])`
	b.do("ask app's chat", chromedp.SendKeys(chromedp.CSS(panel+` textarea`), "Hi\r"))
	b.waitJS("the reply streaming", `document.querySelector("`+panel+`")?.textContent.includes("Hello from the runner")`)
	b.clickTextUntil(`#side-project-list li:not(.side-all) .side-project`, "web", `document.querySelector("#project-name")?.textContent === "web"`)
	tabs("web,General,app")
	if err := os.Remove(hold); err != nil {
		t.Fatal(err)
	}
	b.waitJS("app's tab unread", `[...document.querySelectorAll("#chat-tabs .chat-pane-tab-btn.unread .chat-tab-name")].map((n) => n.textContent).join() === "app"`)
	b.reload()
	b.waitJS("web selected", `document.querySelector("#project-name")?.textContent === "web"`)
	tabs("web,General,app") // unread survives a reload
	b.clickTextUntil("#chat-tabs .chat-pane-tab-btn", "app", `document.querySelector('#chat-tabs [aria-selected="true"] .chat-tab-name')?.textContent === "app"`)
	b.waitJS("app's tab read", `!document.querySelector("#chat-tabs .chat-pane-tab-btn.unread")`)
	tabs("web,General,app") // still there while you read it
	// Each render of the pane replaces the tabs, and with them the node a click
	// waits for: click the new one then.
	b.clickTextUntil("#chat-tabs .chat-pane-tab-btn", "General", `document.querySelector('#chat-tabs [aria-selected="true"] .chat-tab-name')?.textContent === "General"`)
	tabs("web,General")

	// Closing a tab.
	b.clickTextUntil(`#side-project-list li:not(.side-all) .side-project`, "app", `document.querySelector("#project-name")?.textContent === "app"`)
	tabs("app,General,web")
	b.until("close web's tab", `![...document.querySelectorAll("#chat-tabs .chat-tab-name")].some((n) => n.textContent === "web")`,
		chromedp.Click(chromedp.CSS(`#chat-tabs .chat-tab-close`)))
	tabs("app,General")
	b.reload()
	b.waitJS("app selected", `document.querySelector("#project-name")?.textContent === "app"`)
	tabs("app,General")
}

// A user's project chat is the same in each of their browsers: here one wide
// and one phone-sized, signed in as the same user. While a reply streams on
// one, the other says Claude is answering there; it shows the reply once it
// is done, and a message sent from either shows on both. Clearing it on one
// clears it on the other.
func TestBrowserProjectChatOnTwoDevices(t *testing.T) {
	chrome := needChrome(t)
	h := startRunnerHub(t)
	wide, phone := newBrowser(t, chrome), newBrowser(t, chrome)
	wide.signIn(h)
	phone.signIn(h)
	phone.do("a phone's screen", chromedp.EmulateViewport(390, 844, chromedp.EmulatePortrait, chromedp.EmulateMobile, chromedp.EmulateTouch))
	wide.topMenu("pc-open", `!document.querySelector("#chat-pane").hidden`)
	phone.until("open the chat", `!document.querySelector("#chat-pane").hidden`, chromedp.Click(chromedp.ID("nav-chat")))
	const panel = `#chat-pane .chat-panel[data-chat]:not([hidden])`
	has := func(texts ...string) string {
		var out []string
		for _, s := range texts {
			out = append(out, fmt.Sprintf(`document.querySelector(%q)?.textContent.includes(%q)`, panel, s))
		}
		return strings.Join(out, " && ")
	}
	replies := fmt.Sprintf(`document.querySelectorAll(%q).length`, panel+" .msg.assistant:not(.pending)")
	remote := fmt.Sprintf(`document.querySelector(%q)`, panel+" .chat-remote")
	for _, b := range []*browser{wide, phone} {
		b.waitJS("the project's chat, empty", `!!document.querySelector("`+panel+` .chat-empty:not([hidden])")`)
	}

	hold := h.calls + ".chat-hold"
	if err := os.WriteFile(hold, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Remove(hold) })
	wide.do("ask on the laptop", chromedp.SendKeys(chromedp.CSS(panel+` textarea`), "Hi from the laptop\r"))
	wide.waitJS("the reply streaming", has("Hello from the runner"))
	wide.waitJS("no busy note where it runs", remote+`.hidden`)
	phone.waitJS("the phone says Claude is answering", `!`+remote+`.hidden`)
	if err := os.Remove(hold); err != nil {
		t.Fatal(err)
	}
	phone.waitJS("the reply on the phone", has("Hi from the laptop", "Hello from the runner")+` && `+replies+` === 1 && `+remote+`.hidden`)

	// The phone asks next (a touch keyboard's Enter adds a line: Send sends);
	// the laptop follows.
	phone.do("write on the phone", chromedp.SendKeys(chromedp.CSS(panel+` textarea`), "And from the phone"))
	phone.waitJS("written", `document.querySelector("`+panel+` textarea").value === "And from the phone"`)
	phone.until("send from the phone", has("And from the phone"), chromedp.Click(chromedp.CSS(panel+` form button.primary`)))
	phone.waitJS("the phone's reply", replies+` === 2`)
	wide.waitJS("the phone's turn on the laptop", has("Hi from the laptop", "And from the phone")+` && `+replies+` === 2`)

	// A new chat on the laptop (/clear): on the phone too. The old one is a past chat.
	wide.do("new chat on the laptop", chromedp.SendKeys(chromedp.CSS(panel+` textarea`), "/clear\r"))
	wide.waitJS("cleared", `!(`+has("Hi from the laptop")+`)`)
	phone.waitJS("cleared on the phone", `!(`+has("Hi from the laptop")+`) && !!document.querySelector("`+panel+` .chat-empty:not([hidden])")`)
	wide.waitJS("the past chats' clock", `!document.querySelector("#pc-past").hidden`)

	// A tool call shows after a reload, as it did while the reply streamed.
	tool := fmt.Sprintf(`[...document.querySelectorAll(%q)].some((d) => d.textContent.includes("create_todo"))`, panel+" .msg.assistant details.tool")
	wide.do("ask for a draft", chromedp.SendKeys(chromedp.CSS(panel+` textarea`), "draft task: Fix login\r"))
	wide.waitJS("the tool call while it streams", tool+` && `+replies+` === 1`)
	wide.do("reload the laptop", chromedp.Reload())
	wide.waitJS("the tool call after the reload", tool+` && `+replies+` === 1`)

	// The past chat opens again; the one open goes aside in its place.
	wide.do("open the past chats", chromedp.Click(chromedp.CSS(`#pc-past`)))
	wide.waitJS("the list", `document.querySelectorAll("#chat-past .chat-past-open").length === 1 && document.querySelector("#chat-past").textContent.includes("Hi from the laptop")`)
	wide.do("open the first chat", chromedp.Click(chromedp.CSS(`#chat-past .chat-past-open`)))
	wide.waitJS("the first chat back", has("Hi from the laptop", "And from the phone")+` && document.querySelector("#chat-past").hidden`)
	phone.waitJS("the first chat back on the phone", has("Hi from the laptop", "And from the phone"))

	// Deleting a past chat (the draft one) can be undone.
	phone.do("open the past chats on the phone", chromedp.Click(chromedp.CSS(`#pc-past`)))
	phone.waitJS("the phone's list", `document.querySelector("#chat-past").textContent.includes("draft task: Fix login")`)
	phone.do("delete it", chromedp.Click(chromedp.CSS(`#chat-past .chat-past-del`)))
	phone.waitJS("deleted", `document.querySelector("#pc-past").hidden && [...document.querySelectorAll(".toast-action")].some((b) => b.textContent === "Undo")`)
	phone.do("undo", chromedp.Click(chromedp.CSS(`.toast-action`)))
	phone.waitJS("back", `!document.querySelector("#pc-past").hidden`)

	// The phone's Chat tab opens on the chat shown last, not the project's.
	selected := `document.querySelector('#chat-tabs [aria-selected="true"] .chat-tab-name')?.textContent`
	phone.clickTextUntil("#chat-tabs .chat-pane-tab-btn", "General", selected+` === "General"`)
	phone.until("go to the Board", `document.querySelector("#chat-pane").hidden`, chromedp.Click(chromedp.CSS(`.nav [data-view=board]`)))
	phone.until("back to the chat", `!document.querySelector("#chat-pane").hidden`, chromedp.Click(chromedp.ID("nav-chat")))
	phone.waitJS("General still shown", selected+` === "General"`)
}

// In a project's chat, the last message sent can be edited and sent again,
// and the last answer retried: each replaces the last turn, here and in the
// saved chat. Esc keeps the turn as it was. The composer has its own attach
// button, and ↓ shows while the conversation is scrolled up from its end.
func TestBrowserChatEditRetry(t *testing.T) {
	chrome := needChrome(t)
	h := startRunnerHub(t)
	b := newBrowser(t, chrome)
	b.signIn(h)
	b.topMenu("pc-open", `!document.querySelector("#chat-pane").hidden`)
	const panel = `#chat-pane .chat-panel[data-chat]:not([hidden])`
	q := func(sel string) string { return fmt.Sprintf(`document.querySelector(%q)`, panel+" "+sel) }
	count := func(sel string) string { return fmt.Sprintf(`document.querySelectorAll(%q).length`, panel+" "+sel) }
	saved := func() string {
		var msgs []struct{ Content string }
		h.api.must("GET", "/api/projects/"+h.project.ID+"/chat", nil, http.StatusOK, &msgs)
		var out []string
		for _, m := range msgs {
			out = append(out, m.Content)
		}
		return strings.Join(out, " | ")
	}
	b.waitJS("the project's chat, empty", `!!`+q(".chat-empty:not([hidden])"))
	b.waitJS("the attach button", `!!`+q("form .attach-icon")+`?.offsetParent`)

	b.do("ask", chromedp.SendKeys(chromedp.CSS(panel+` textarea`), "Hi\r"))
	b.waitJS("the answer, with Edit and Retry", count(".msg.assistant:not(.pending)")+` === 1 && `+count(".msg.user .msg-edit")+` === 1 && `+count(".msg-retry")+` === 1`)

	// Retry: the answer is asked for again, in its place.
	b.do("retry", chromedp.Click(chromedp.CSS(panel+` .msg-retry`)))
	b.waitJS("answered again", count(".msg.assistant:not(.pending)")+` === 1 && `+count(".msg.user")+` === 1 && `+count(".msg-retry")+` === 1`)
	waitFor(t, h.hub, "the retried turn saved", func() bool { return strings.HasPrefix(saved(), "Hi | ") && strings.Count(saved(), " | ") == 1 })

	// Edit, then Esc: nothing changes.
	b.do("write a draft", chromedp.SendKeys(chromedp.CSS(panel+` textarea`), "draft"))
	b.do("edit", chromedp.Click(chromedp.CSS(panel+` .msg-edit`)))
	b.waitJS("the message in the composer", q("textarea")+`.value === "Hi" && `+q("form")+`.classList.contains("editing") && !!`+q(".msg.user.editing"))
	b.do("Esc", chromedp.SendKeys(chromedp.CSS(panel+` textarea`), "\x1b"))
	b.waitJS("the draft back", q("textarea")+`.value === "draft" && !`+q("form")+`.classList.contains("editing") && !`+q(".msg.user.editing"))

	// Edit and send: it replaces the turn.
	b.do("edit again", chromedp.Click(chromedp.CSS(panel+` .msg-edit`)))
	b.waitJS("in the composer", q("textarea")+`.value === "Hi"`)
	b.do("change it and send", chromedp.SendKeys(chromedp.CSS(panel+` textarea`), " there\r"))
	b.waitJS("the edited turn", count(".msg.user")+` === 1 && `+q(".msg.user")+`.textContent.includes("Hi there") && `+count(".msg.assistant:not(.pending)")+` === 1 && `+count(".msg-edit")+` === 1`)
	waitFor(t, h.hub, "the edited turn saved", func() bool { return strings.HasPrefix(saved(), "Hi there | ") && strings.Count(saved(), " | ") == 1 })

	// ↓ while scrolled up; it goes to the end and hides.
	// Scrolled up on each try: the glide to the last reply may still be under way.
	b.waitJS("↓ shows", `(() => { const log = `+q(".chat-log")+`; if (!log.querySelector(".tall")) log.prepend(Object.assign(document.createElement("div"), { className: "tall", style: "height: 3000px" })); log.scrollTop = 0; return !`+q(".jump-end")+`.hidden; })()`)
	b.do("jump", chromedp.Click(chromedp.CSS(panel+` .jump-end`)))
	b.waitJS("at the end, ↓ hidden", q(".jump-end")+`.hidden`)
}

// needChrome is the Chrome to test with, or skips the test (see
// TestBrowserMainFlows). It waits for one of browserSlots first, which the
// test holds to its end, after its browser and processes are gone.
//
// scripts/check.sh runs the browser tests in a step of their own on macOS:
// its main run sets $DASH_TEST_BROWSER=off, which skips them here, and its
// browser step sets $DASH_TEST_BROWSER_UNTIL (Unix seconds), after which no
// more of them start, so that a slow machine leaves some out rather than
// ending in go test's timeout. leftOut tells the script which.
func needChrome(t *testing.T) string {
	t.Helper()
	if os.Getenv("DASH_TEST_BROWSER") == "off" {
		t.Skip("DASH_TEST_BROWSER=off")
	}
	chrome := findChrome()
	if chrome == "" {
		if os.Getenv("DASH_TEST_BROWSER") == "require" {
			t.Fatal("no Chrome or Chromium found: set DASH_TEST_CHROME")
		}
		leftOut(t)
		if p := firstProgram(macChromes); p != "" {
			t.Skipf("a full run leaves the browser tests out on a Mac: pick them with -run Browser, or set DASH_TEST_CHROME=%q", p)
		}
		t.Skip("needs Chrome or Chromium (set DASH_TEST_CHROME)")
	}
	browserSlots <- struct{}{}
	t.Cleanup(func() { <-browserSlots })
	if until, err := strconv.ParseInt(os.Getenv("DASH_TEST_BROWSER_UNTIL"), 10, 64); err == nil && time.Now().Unix() >= until {
		leftOut(t)
		t.Skip("no time left for this browser test (DASH_TEST_BROWSER_UNTIL)")
	}
	return chrome
}

// leftOut adds the test's name to the file $DASH_TEST_BROWSER_LEFT, if set:
// go test doesn't print skipped tests, and scripts/check.sh says how many
// browser tests it left out.
func leftOut(t *testing.T) {
	t.Helper()
	p := os.Getenv("DASH_TEST_BROWSER_LEFT")
	if p == "" {
		return
	}
	f, err := os.OpenFile(p, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.WriteString(t.Name() + "\n")
	if err := errors.Join(err, f.Close()); err != nil {
		t.Fatal(err)
	}
}

// browserSlots limits how many browser tests run at once. Each runs Chrome,
// a hub and a runner, and endToEnd runs them in parallel, by default as many
// as there are CPUs: on a machine that runs other packages' tests (or other
// checkouts' tests) beside them, Chrome then starves and the steps' deadlines
// pass. $DASH_TEST_BROWSERS sets the limit; by default it is half the CPUs, and
// a quarter on macOS: on a 12-CPU Mac, 6 at once took the load to 185, failed
// a few tests and needed 12 minutes, where 3 stayed near 15 and needed 7.
var browserSlots = make(chan struct{}, browserLimit())

func browserLimit() int {
	if n, err := strconv.Atoi(os.Getenv("DASH_TEST_BROWSERS")); err == nil && n > 0 {
		return n
	}
	if runtime.GOOS == "darwin" {
		return max(2, runtime.GOMAXPROCS(0)/4)
	}
	return max(2, runtime.GOMAXPROCS(0)/2)
}

// slow stretches a step's deadline d on a loaded machine (testload.Slow). A
// step that takes a second alone can take a minute with several checkouts'
// tests at a load of 90 on 16 CPUs. A wait asks again as it goes, as the
// load changes.
func slow(d time.Duration) time.Duration { return testload.Slow(d) }

// signIn signs in to the hub and waits for the board with its project.
func (b *browser) signIn(h *runnerHub) {
	b.t.Helper()
	b.do("open the hub", chromedp.Navigate(h.base+"/"))
	b.do("wait for the sign-in form", chromedp.WaitVisible(chromedp.CSS(`#login input[name=username]`)))
	b.typeInto("type the username", `#login input[name=username]`, h.username)
	b.typeInto("type the password", `#login input[name=password]`, h.password)
	b.do("sign in", chromedp.Click(chromedp.CSS(`#login button.btn.primary`)))
	// The board: its columns, or, with no tasks yet, the first-task screen.
	b.waitJS("the board with the project", `document.querySelector("#project-name")?.textContent === "app" && !!document.querySelector('#board .col[data-lane="review"], #board-empty:not([hidden]) .first-task')`)
}

// findChrome is $DASH_TEST_CHROME, or a Chrome or Chromium on $PATH or, when
// browser tests are asked for (browserAsked), in a Mac's /Applications (its
// installer puts nothing on $PATH).
func findChrome() string {
	if p := os.Getenv("DASH_TEST_CHROME"); p != "" {
		return p
	}
	names := []string{"google-chrome", "google-chrome-stable", "chromium", "chromium-browser", "chrome", "headless_shell", "headless-shell"}
	if browserAsked() {
		names = append(names, macChromes...)
	}
	return firstProgram(names)
}

var macChromes = []string{
	"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
	"/Applications/Chromium.app/Contents/MacOS/Chromium",
}

// browserAsked reports whether this run picks its tests (-run) or requires
// the browser tests. A full run on a Mac that happens to have Chrome leaves
// them out: they take 7 minutes on an idle 12-CPU Mac, and beside the other
// packages' tests they pass go test's time limit. scripts/check.sh runs them
// by themselves, after the rest.
func browserAsked() bool {
	f := flag.Lookup("test.run")
	return f != nil && f.Value.String() != "" || os.Getenv("DASH_TEST_BROWSER") == "require"
}

func firstProgram(names []string) string {
	for _, name := range names {
		if p, err := exec.LookPath(name); err == nil {
			return p
		}
	}
	return ""
}

// browser is a headless Chrome tab that fails its test on the first step
// that doesn't work, with a screenshot and the page's text in the log.
type browser struct {
	t   *testing.T
	ctx context.Context
}

// newBrowser starts Chrome with a new profile. The profile is chromedp's own
// temporary directory, not one in t.TempDir: Chrome's child processes can
// outlive it for a moment and write there again, which fails t.TempDir's
// single RemoveAll ("directory not empty"). For its own directory, chromedp
// kills those processes first and retries the removal.
//
// extra adds to Chrome's options (a host resolver rule, say).
func newBrowser(t *testing.T, chrome string, extra ...chromedp.ExecAllocatorOption) *browser {
	t.Helper()
	ctx, cancel := chromedp.NewContext(context.Background(), chromedp.WithAllocatorOptions(append([]chromedp.ExecAllocatorOption{
		chromedp.ExecPath(chrome),
		// Wide enough for the desktop board, every lane side by side.
		chromedp.WindowSize(1600, 1000),
		chromedp.Flag("no-sandbox", true), // CI containers
		// A desktop with a mouse: (hover: hover) and (pointer: fine). Chrome
		// asks the system, and a CI machine has no mouse, so it would say
		// (hover: none) and the Board would act as on a phone (hidden pick
		// boxes, delete icons always showing). Hover 2 is "hover", pointer 4
		// is "fine". This holds only until the first EmulateViewport: it
		// turns touch emulation on or off, and either way Chrome then gives
		// the page the machine's own pointer again ((hover: none) on CI).
		chromedp.Flag("blink-settings", "primaryHoverType=2,availableHoverTypes=2,primaryPointerType=4,availablePointerTypes=4"),
	}, extra...)...))
	t.Cleanup(cancel)
	b := &browser{t: t, ctx: ctx}
	// The first Run starts the browser for the life of ctx (no timeout here).
	if err := chromedp.Do(ctx, chromedp.Navigate("about:blank")); err != nil {
		// Installed but not runnable here (a system library it needs is
		// missing, say libpango): as good as no Chrome, unless one is required.
		if strings.Contains(err.Error(), "error while loading shared libraries") && os.Getenv("DASH_TEST_BROWSER") != "require" {
			t.Skipf("needs a Chrome or Chromium that can start: %s: %v", chrome, err)
		}
		t.Fatalf("start %s: %v", chrome, err)
	}
	// The client sizes its views with dvh units (Chrome 108): in an older
	// browser they're invalid, and the tests fail on the layout instead.
	ua, err := chromedp.Run(ctx, chromedp.Evaluate[string](`CSS.supports("height", "100dvh") ? "" : navigator.userAgent`))
	if err != nil {
		t.Fatalf("check %s: %v", chrome, err)
	}
	if ua != "" {
		t.Fatalf("%s is too old (%s): the browser tests need Chrome or Chromium 108 or later", chrome, ua)
	}
	return b
}

// reload reloads the page once the page's timers queued so far have run:
// the router writes a change to the URL in one (app/router.js: flush), and
// the URL, not the saved project, is what a reload opens. A reload right
// after a click (DevTools commands go before the page's timers) would
// open the page as it was before the click.
func (b *browser) reload() {
	b.t.Helper()
	ctx, cancel := context.WithTimeout(b.ctx, slow(30*time.Second))
	defer cancel()
	if _, err := chromedp.Run(ctx, chromedp.Evaluate[bool](`new Promise((done) => setTimeout(() => done(true)))`, chromedp.EvalAwaitPromise)); err != nil {
		b.fail("let the page's timers run", err)
	}
	b.do("reload", chromedp.Reload())
}

func (b *browser) do(what string, steps ...chromedp.Action[chromedp.Void]) {
	b.t.Helper()
	ctx, cancel := context.WithTimeout(b.ctx, slow(30*time.Second))
	defer cancel()
	if err := chromedp.Do(ctx, steps...); err != nil {
		b.fail(what, err)
	}
}

// try runs a step that a re-render may defeat (its node replaced between
// the query and the input), for a caller that checks the outcome and tries
// again, giving up on it after wait (stretched on a loaded machine).
func (b *browser) try(what string, wait time.Duration, step chromedp.Action[chromedp.Void]) error {
	ctx, cancel := context.WithTimeout(b.ctx, slow(wait))
	defer cancel()
	err := chromedp.Do(ctx, step)
	if err != nil {
		b.t.Logf("%s: retrying after: %v", what, err)
	}
	return err
}

// until runs step until a JavaScript expression is true: for a click a
// re-render may swallow, where a second one does no harm. It gives up after
// 20 tries or a minute (more on a loaded machine), as waitJS does: a click
// waits for its node to show,
// so on a page where it won't (another view, a sheet over it) each try
// takes its whole 10s.
func (b *browser) until(what, expr string, step chromedp.Action[chromedp.Void]) {
	b.t.Helper()
	start := time.Now()
	var last error
	for i := 0; i < 20 && time.Since(start) < slow(time.Minute); i++ {
		if err := b.try(what, 10*time.Second, step); err != nil {
			last = err
		}
		for range 20 {
			if b.check(expr) {
				return
			}
			time.Sleep(50 * time.Millisecond)
		}
	}
	err := fmt.Errorf("still false after %s: %s", time.Since(start).Round(time.Second), expr)
	if last != nil {
		err = fmt.Errorf("%w (the last failed try: %v)", err, last)
	}
	b.fail(what, err)
}

// truthy evaluates whether a JavaScript expression is true, or, for a promise
// (a fetch, say), whether what it resolves to is.
func truthy(expr string) chromedp.Action[bool] {
	return chromedp.Evaluate[bool](`(async () => !!(await (`+expr+`)))()`, chromedp.EvalAwaitPromise)
}

// A promise counts as what it resolves to, not as true for being an object:
// a check on a fetch would pass whatever the answer.
func TestBrowserTruthy(t *testing.T) {
	endToEnd(t)
	b := newBrowser(t, needChrome(t))
	for expr, want := range map[string]bool{
		`1`: true, `""`: false,
		`Promise.resolve(1)`: true, `Promise.resolve(false)`: false, `Promise.reject(new Error("no"))`: false,
	} {
		if got := b.check(expr); got != want {
			t.Errorf("check(%s) = %v, want %v", expr, got, want)
		}
	}
}

// check reports whether a JavaScript expression is true now. It gives the
// page a few seconds (more on a loaded machine) to answer: an evaluation
// with no deadline that Chrome never answers (one lost under load, or sent
// while a page loads) would hang the test until go test's own timeout, with
// no word of what it waited for. A check that times out is false, and the
// caller's next check asks again.
func (b *browser) check(expr string) bool {
	ctx, cancel := context.WithTimeout(b.ctx, slow(5*time.Second))
	defer cancel()
	ok, err := chromedp.Run(ctx, truthy(expr))
	return err == nil && ok
}

// toggle clicks a button that flips something (Run and Terminate) until a
// JavaScript expression is true, as until does, but gives each click a
// minute (more on a loaded machine) to show before it clicks again: until
// clicks again after a second, and on a toggle whose first click took but
// hasn't shown yet, that second click flips it back (Terminate right after
// Run, or a new run after Terminate).
func (b *browser) toggle(what, expr string, step chromedp.Action[chromedp.Void]) {
	b.t.Helper()
	start := time.Now()
	var last error
	for range 3 {
		if err := b.try(what, 10*time.Second, step); err != nil {
			last = err
		}
		for t0 := time.Now(); time.Since(t0) < slow(time.Minute); time.Sleep(100 * time.Millisecond) {
			if b.check(expr) {
				return
			}
		}
	}
	err := fmt.Errorf("still false after %s: %s", time.Since(start).Round(time.Second), expr)
	if last != nil {
		err = fmt.Errorf("%w (the last failed try: %v)", err, last)
	}
	b.fail(what, err)
}

// clickSettled clicks the element sel once it, and what it is in, has finished
// moving. A sheet slides up as it opens (.sheet's transition in style.css),
// and so does a toast (.toast's animation): Click takes the element's place,
// then the mouse goes there, and on a loaded machine the element has moved in
// between, so the click lands beside it: on the button below it (Save draft),
// or outside the sheet, on its backdrop, which closes it. If it moves between
// the press and the release, there is no click at all.
//
// It doesn't wait for infinite or paused animations: they never finish.
func clickSettled(sel string) chromedp.Action[chromedp.Void] {
	return chromedp.Func(func(ctx context.Context, t *chromedp.Target) error {
		settle := fmt.Sprintf(`(async () => {
			const moving = [];
			for (let e = document.querySelector(%q); e; e = e.parentElement) {
				moving.push(...e.getAnimations().filter((a) => a.playState === "running" && a.effect?.getComputedTiming().endTime !== Infinity));
			}
			await Promise.allSettled(moving.map((a) => a.finished));
			return true;
		})()`, sel)
		if _, err := chromedp.Evaluate[bool](settle, chromedp.EvalAwaitPromise)(ctx, t); err != nil {
			return err
		}
		_, err := chromedp.Click(chromedp.CSS(sel))(ctx, t)
		return err
	})
}

// moreOptions opens the full task form with the quick sheet's More options…
// (the quick sheet open, its text typed). Each try waits for the quick sheet
// to settle first (see clickSettled), and a try that finds it closed (a
// click that landed on its backdrop) opens it again: its text is kept as a
// draft, and comes back with it.
func (b *browser) moreOptions(what string) {
	b.t.Helper()
	b.until(what, `document.querySelector("#todo-sheet").open`, chromedp.Func(func(ctx context.Context, t *chromedp.Target) error {
		open, err := chromedp.Evaluate[bool](`document.querySelector("#quick-sheet").open`)(ctx, t)
		if err != nil {
			return err
		}
		if !open {
			if _, err := chromedp.Click(chromedp.ID("new-todo"))(ctx, t); err != nil {
				return err
			}
		}
		_, err = clickSettled("#quick-more")(ctx, t)
		return err
	}))
}

// typeInto types text into an empty input or textarea until the field holds
// it. Under load the keys of a SendKeys can go elsewhere: a sheet or dialog
// that moves the focus once it opens (to its first field or its primary
// button) takes them, and the field stays empty, so a click that submits it
// then sends nothing. Each try empties the field first, so a slow try and
// the next one don't add up. For text that ends in Enter, or adds to what a
// field holds, use SendKeys.
func (b *browser) typeInto(what, sel, text string) {
	b.t.Helper()
	b.until(what, fmt.Sprintf(`document.querySelector(%q)?.value === %q`, sel, text), chromedp.Func(func(ctx context.Context, t *chromedp.Target) error {
		empty := fmt.Sprintf(`((e) => { if (e) e.value = ""; return true; })(document.querySelector(%q))`, sel)
		if _, err := chromedp.Evaluate[bool](empty)(ctx, t); err != nil {
			return err
		}
		_, err := chromedp.SendKeys(chromedp.CSS(sel), text)(ctx, t)
		return err
	}))
}

// waitJS waits for a JavaScript expression (or the promise it gives, see
// truthy) to be true, across page loads, for a minute (more on a loaded
// machine: see slow).
func (b *browser) waitJS(what, expr string) {
	b.t.Helper()
	var last error
	start := time.Now()
	for ; time.Since(start) < slow(time.Minute); time.Sleep(100 * time.Millisecond) {
		ctx, cancel := context.WithTimeout(b.ctx, slow(5*time.Second))
		ok, err := chromedp.Run(ctx, truthy(expr))
		cancel()
		if err == nil && ok {
			return
		}
		last = err
	}
	err := fmt.Errorf("timed out after %s: %s", time.Since(start).Round(time.Second), expr)
	if last != nil {
		err = fmt.Errorf("%w (the last check: %v)", err, last)
	}
	b.fail("wait for "+what, err)
}

// waitCard waits for a task's card in a lane of the board.
func (b *browser) waitCard(id, lane string) {
	b.t.Helper()
	b.waitJS(fmt.Sprintf("task %s in %s", id, lane), fmt.Sprintf(`!!document.querySelector('#board .col[data-lane=%q] .todo[data-id=%q]')`, lane, id))
}

// openTask clicks a task's card until its detail opens: a click while the
// board is still settling after the sheet closed can miss.
func (b *browser) openTask(id string) {
	b.t.Helper()
	open := fmt.Sprintf(`!document.querySelector("#detail").hidden && document.querySelector("#board .todo.selected")?.dataset.id === %q`, id)
	b.until("open task "+id, open, clickCard(id))
}

// hideTips dismisses the first-review tips (app/hints.js) for good, as Hide
// all tips does, for a test about something else: they move the diff and the
// action bar. Call it with a task open.
func (b *browser) hideTips() {
	b.t.Helper()
	// Hide all tips, or Got it on the last one; a tip that waits for another
	// view stays dismissed too, as Hide all tips dismisses every one.
	b.until("hide the review tips", `!document.querySelector("#detail .tip")`, chromedp.Func(func(ctx context.Context, t *chromedp.Target) error {
		_, err := chromedp.Evaluate[bool](`(document.querySelector("#detail .tip .tip-skip") || document.querySelector("#detail .tip .tip-actions button"))?.click(), true`)(ctx, t)
		return err
	}))
}

// clickCard clicks the start of a card's title. Not its centre, as a click on
// the title node does: on a narrow card a draft's Queue chip, at the top right
// over the title's end and shown only on hover, may lie over the centre, and
// the click would queue the draft instead of opening it.
func clickCard(id string) chromedp.Action[chromedp.Void] {
	return chromedp.Func(func(ctx context.Context, t *chromedp.Target) error {
		pt, err := chromedp.Evaluate[[]float64](fmt.Sprintf(`(() => {
			const e = document.querySelector(%q);
			if (!e || !e.offsetWidth) throw new Error("no card title");
			e.scrollIntoView({ block: "center" });
			const r = document.createRange();
			r.selectNodeContents(e);
			const l = r.getClientRects()[0];
			return [l.left + Math.min(8, l.width / 2), l.top + l.height / 2];
		})()`, cardSel(id)+" .todo-title"))(ctx, t)
		if err != nil {
			return err
		}
		_, err = chromedp.MouseClickXY(pt[0], pt[1])(ctx, t)
		return err
	})
}

// drag drags a task's card from one lane to another until it leaves the
// first: like a click, a drag while the board re-renders can miss.
func (b *browser) drag(id, from, to string) {
	b.t.Helper()
	left := fmt.Sprintf(`!document.querySelector('#board .col[data-lane=%q] .todo[data-id=%q]')`, from, id)
	b.until("drag task "+id+" to "+to, left, chromedp.DragAndDrop(chromedp.CSS(cardSel(id)+" .todo-title"),
		chromedp.CSS(fmt.Sprintf(`#board .col[data-lane=%q] .col-head`, to))))
}

// clickText clicks the first element matching sel whose text has text, once
// it has stopped moving (see clickSettled).
// It marks the element only once: for one a re-render may replace, use
// clickTextUntil or clickIn.
func (b *browser) clickText(sel, text string) {
	b.t.Helper()
	b.waitJS(fmt.Sprintf("%q in %s", text, sel), markText(sel, text))
	b.do("click "+text, clickSettled(`[data-e2e-click]`))
}

// clickTextUntil clicks the first element matching sel whose text has text
// until a JavaScript expression is true: for a list a re-render may replace
// (the sidebar's projects, reloaded as the hub links one), taking the
// marked node, and the click, with it.
//
// When the click took the element away (a menu item: the menu closes), there
// is nothing to click again, and what it started may take a while under load
// (an await before the result shows): it then waits up to a minute (more on
// a loaded machine) for expr.
// A retry waits for the element or for expr, and stops at expr.
func (b *browser) clickTextUntil(sel, text, expr string) {
	b.t.Helper()
	present := fmt.Sprintf(`[...document.querySelectorAll(%q)].some((e) => e.textContent.includes(%q) && !e.disabled)`, sel, text)
	for try := range 20 {
		if try == 0 {
			b.waitJS(fmt.Sprintf("%q in %s", text, sel), markText(sel, text))
		} else {
			b.waitJS(fmt.Sprintf("%q in %s, or done", text, sel), `!!(`+expr+`) || `+markText(sel, text))
			if b.check(expr) {
				return
			}
		}
		// The node was just marked: if the click can't find it, a re-render
		// replaced it, and waiting won't bring it back; mark the new one.
		b.try("click "+text, 3*time.Second, chromedp.Click(chromedp.CSS(`[data-e2e-click]`)))
		for start, i := time.Now(), 0; time.Since(start) < slow(time.Minute); i++ {
			if b.check(expr) {
				return
			}
			// Still there: the click may not have taken, so click again.
			if i >= 20 && b.check(present) {
				break
			}
			time.Sleep(50 * time.Millisecond)
		}
	}
	b.fail("click "+text, fmt.Errorf("%s stayed false", expr))
}

// clickIn clicks inner inside the first element matching sel whose text has
// text, for a list a re-render may replace and a click that mustn't be
// repeated: it
// clicks again only when the marked node went before the click found it.
func (b *browser) clickIn(sel, text, inner string) {
	b.t.Helper()
	var err error
	for range 20 {
		b.waitJS(fmt.Sprintf("%q in %s", text, sel), markText(sel, text))
		if err = b.try("click "+inner+" in "+text, 3*time.Second, chromedp.Click(chromedp.CSS(`[data-e2e-click] `+inner))); err == nil {
			return
		}
	}
	b.fail("click "+inner+" in "+text, err)
}

// markText marks the first element matching sel whose text has text with
// data-e2e-click, reporting whether there is one.
func markText(sel, text string) string {
	return fmt.Sprintf(`(() => {
		document.querySelectorAll("[data-e2e-click]").forEach((e) => e.removeAttribute("data-e2e-click"));
		const el = [...document.querySelectorAll(%q)].find((e) => e.textContent.includes(%q) && !e.disabled);
		if (el) el.setAttribute("data-e2e-click", "");
		return !!el;
	})()`, sel, text)
}

func (b *browser) fail(what string, err error) {
	b.t.Helper()
	ctx, cancel := context.WithTimeout(b.ctx, 10*time.Second)
	defer cancel()
	if png, err := chromedp.Run(ctx, chromedp.FullScreenshot(90)); err == nil {
		shot := filepath.Join(os.TempDir(), "dash-browser-test.png")
		if os.WriteFile(shot, png, 0o644) == nil {
			b.t.Logf("screenshot: %s", shot)
		}
	}
	// What a step may have hit instead: the view, a sheet over it, the focus.
	if state, err := chromedp.Run(ctx, chromedp.Evaluate[string](`(() => {
		const desc = (e) => e ? e.tagName.toLowerCase() + (e.id ? "#" + e.id : "") + (typeof e.className === "string" && e.className ? "." + e.className.trim().split(/\s+/).join(".") : "") : "none";
		const a = document.activeElement;
		return "view: " + desc(document.querySelector(".view.active")) +
			", open dialogs: " + ([...document.querySelectorAll("dialog[open]")].map(desc).join(" ") || "none") +
			", focus: " + desc(a) + ("value" in (a || {}) && typeof a.value === "string" ? " " + JSON.stringify(a.value) : "");
	})()`)); err == nil {
		b.t.Logf("the page: %s", state)
	}
	if text, err := chromedp.Run(ctx, chromedp.Evaluate[string](`document.body?.innerText ?? ""`)); err == nil {
		b.t.Logf("the page's text:\n%s", text)
	}
	b.t.Fatalf("%s: %v", what, err)
}

// openStatus opens the top bar's status popover, until it is open and expr
// (if any) is true. A click while it is open lands on its backdrop and
// closes it, so a try that finds expr false opens it afresh on the next.
func (b *browser) openStatus(expr string) {
	b.t.Helper()
	open := `document.querySelector("#status-pop").open`
	if expr != "" {
		open += " && " + expr
	}
	b.until("open the status", open, chromedp.Click(chromedp.ID("status-btn")))
	b.waitJS("the status popover settled", `!document.querySelector("#status-pop").getAnimations().length`)
}

// openDrawer opens the phone's drawer with Menu, until it is open and expr
// (if any) is true, and waits for it to finish sliding in: a click into it
// while it moves can land on the scrim behind it and close it.
//
// Just after EmulateViewport the page may not have had its "(min-width:
// 1024px)" change event yet, and that event closes the drawer
// (setMenu(false)): a drawer opened before it closes again, and the clicks
// into it land on nothing. So it waits for the page to render a frame
// first, and checks the drawer is still open once it has slid in.
func (b *browser) openDrawer(expr string) {
	b.t.Helper()
	open := `document.querySelector(".app").classList.contains("menu-open")`
	if expr != "" {
		open += " && " + expr
	}
	b.frames()
	b.until("open the drawer", open, chromedp.Click(chromedp.ID("menu-open")))
	b.frames()
	b.waitJS("the drawer slid in", `!document.querySelector("#menu").getAnimations().length && `+open)
}

// frames waits for the page to render two frames: media query change
// events, resizes and transitions due are dispatched by then.
func (b *browser) frames() {
	b.t.Helper()
	ctx, cancel := context.WithTimeout(b.ctx, slow(5*time.Second))
	defer cancel()
	if _, err := chromedp.Run(ctx, chromedp.Evaluate[bool](`new Promise((r) => requestAnimationFrame(() => requestAnimationFrame(() => r(true))))`,
		chromedp.EvalAwaitPromise)); err != nil {
		b.t.Logf("wait for two frames: %v", err)
	}
}

// topMenu opens the top bar's ⋮ menu and clicks its item with the id item
// (pc-open: Chat, voice-open: Voice commands, pm-…: the project's items)
// until a JavaScript expression is true; when it already is, it clicks nothing.
// The menu closes on a click, so each try opens it again.
func (b *browser) topMenu(item, expr string) {
	b.t.Helper()
	isTrue := b.check
	const open = `document.querySelector("#project-menu").open`
	for range 10 {
		for range 20 {
			if isTrue(expr) {
				return
			}
			time.Sleep(50 * time.Millisecond)
		}
		if !isTrue(open) {
			b.until("open the ⋮ menu", open, chromedp.Click(chromedp.CSS(`#project-menu > summary`)))
		}
		b.try("choose #"+item+" in the ⋮ menu", 10*time.Second, chromedp.Click(chromedp.ID(item)))
	}
	b.fail("choose #"+item+" in the ⋮ menu", fmt.Errorf("still false: %s", expr))
}

func cardSel(id string) string { return fmt.Sprintf(`#board .todo[data-id=%q]`, id) }

type todo struct {
	ID, Title, Prompt, Status, Error string
	Runs                             int
}

// waitTodo waits for the project's task with this prompt and returns its id.
func waitTodo(t *testing.T, api *client, pid, prompt string) string {
	t.Helper()
	var id string
	waitFor(t, nil, "the task "+prompt, func() bool {
		var todos []todo
		api.must("GET", "/api/projects/"+pid+"/todos", nil, http.StatusOK, &todos)
		for _, td := range todos {
			if strings.TrimSpace(td.Prompt) == prompt {
				id = td.ID
			}
		}
		return id != ""
	})
	return id
}

// waitStatus waits for the task at path (/api/todos/<id>, maybe under a
// /peer/ prefix) to reach a status (and ok, if given), failing at once if
// it fails.
func waitStatus(t *testing.T, api *client, path, status string, ok func(todo) bool) {
	t.Helper()
	var td todo
	for start := time.Now(); ; time.Sleep(100 * time.Millisecond) {
		td = todo{}
		api.must("GET", path, nil, http.StatusOK, &td)
		if td.Status == status && (ok == nil || ok(td)) {
			return
		}
		if td.Status == "failed" && status != "failed" || time.Since(start) > slow(time.Minute) {
			_, log := api.try("GET", path+"/log", nil)
			raw, _ := json.Marshal(td)
			t.Fatalf("%s isn't %s: %s\n%s", path, status, raw, log)
		}
	}
}

// A project's board moved to an external tracker (a fake one, in the hub)
// in its settings: after the token, the board is picked from a dropdown
// loaded from the tracker, its columns are mapped by name, and saving starts
// the sync, which exports nothing and imports the board's queued card.
func TestBrowserTrackerBoard(t *testing.T) {
	chrome := needChrome(t)
	seed, err := json.Marshal(map[string]any{"name": "tracker", "boards": []map[string]any{
		{"name": "Roadmap", "token": "tok-SOMEONE-ELSE", "columns": []string{"Ideas"}},
		{"name": "Sprint", "token": "tok-ADA-1", "columns": []string{"Backlog", "Ready", "In progress", "Code review", "Shipped"},
			"cards": []map[string]string{{"title": "From the tracker", "column": "Ready"}}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("DASH_TEST_TRACKER", string(seed))
	h := startRunnerHub(t)
	b := newBrowser(t, chrome)
	b.signIn(h)

	b.until("open the project menu", `document.querySelector("#project-menu").open`, chromedp.Click(chromedp.CSS(`#project-menu > summary`)))
	b.until("open the settings", `document.querySelector("#settings-sheet").open`, chromedp.Click(chromedp.ID("pm-settings")))
	b.waitJS("the board backends", `[...document.querySelectorAll("#board-backend option")].some((o) => o.value === "tracker")`)
	set := func(what, sel, value string) {
		t.Helper()
		js := fmt.Sprintf(`(() => { const el = document.querySelector(%q); el.value = %q; el.dispatchEvent(new Event("change", { bubbles: true })); return el.value === %q; })()`, sel, value, value)
		if ok, err := chromedp.Run(b.ctx, chromedp.Evaluate[bool](js)); err != nil || !ok {
			b.fail(what, fmt.Errorf("set %s = %q: %v", sel, value, err))
		}
	}
	set("pick the tracker", "#board-backend", "tracker")
	b.waitJS("the tracker's form", `!!document.querySelector('#board-fields [data-board-field="board"]')`)
	set("type the token", `#board-fields [data-board-field="token"]`, "tok-ADA-1")
	b.waitJS("the boards the token may use", `[...document.querySelectorAll('[data-board-field="board"] option')].map((o) => o.textContent).join() === "Pick the board,Sprint"`)
	set("pick the board", `#board-fields [data-board-field="board"]`, "Sprint")
	b.waitJS("the columns mapped by name", `document.querySelector('[data-board-status="queued"]').value === "Ready" && document.querySelector('[data-board-status="review"]').value === "Code review" && document.querySelector('[data-board-status="merged"]').value === "Shipped"`)
	b.waitJS("asked about the open tasks first", `document.querySelector("#board-export-row .field-error")?.textContent.includes("open tasks")`)
	// No Save board button: choosing what happens to the open tasks completes the settings, which then save.
	if ok, err := chromedp.Run(b.ctx, chromedp.Evaluate[bool](`(() => { const r = document.querySelector('input[name=board_export_choice][value=no]'); r.click(); return r.checked; })()`)); err != nil || !ok {
		b.fail("leave the tasks in Dash", err)
	}
	b.waitJS("it syncs", `document.querySelector("#board-status").textContent.includes("Synced with Fake tracker")`)

	var st struct {
		Config model.TrackerConfig `json:"config"`
	}
	h.api.must("GET", "/api/projects/"+h.project.ID+"/tracker", nil, http.StatusOK, &st)
	var cfg map[string]string
	_ = json.Unmarshal(st.Config.Config, &cfg)
	if st.Config.Backend != "tracker" || cfg["board"] != "Sprint" || st.Config.StatusMap[model.StatusQueued] != "Ready" || !st.Config.HasCredentials {
		t.Fatalf("saved: %+v %s", st.Config, st.Config.Config)
	}
	if strings.Contains(string(st.Config.Config), "tok-ADA-1") {
		t.Fatal("the token is in the settings")
	}
	// The board takes only its token: the card came through with it.
	b.waitJS("the imported card's task", `[...document.querySelectorAll("#board .todo")].some((e) => e.textContent.includes("From the tracker"))`)
}

// Project settings have no Save button: each field saves as it changes, says
// "Saved" in the header, and a bad value shows its error under the field
// without being saved.
func TestBrowserSettingsSaveEachField(t *testing.T) {
	chrome := needChrome(t)
	h := startRunnerHub(t)
	b := newBrowser(t, chrome)
	b.signIn(h)
	b.until("open the project menu", `document.querySelector("#project-menu").open`, chromedp.Click(chromedp.CSS(`#project-menu > summary`)))
	b.until("open the settings", `document.querySelector("#settings-sheet").open`, chromedp.Click(chromedp.ID("pm-settings")))
	b.waitJS("no Save button", `!document.querySelector("#settings-sheet .sheet-actions")`)
	set := func(what, name, value string) {
		t.Helper()
		js := fmt.Sprintf(`(() => { const el = document.querySelector("#settings-form").elements[%q]; el.value = %q; el.dispatchEvent(new Event("change", { bubbles: true })); return true; })()`, name, value)
		if _, err := chromedp.Run(b.ctx, chromedp.Evaluate[bool](js)); err != nil {
			b.fail(what, err)
		}
	}
	project := func() (p struct {
		Name        string `json:"name"`
		TestCommand string `json:"test_command"`
		Color       string `json:"color"`
	}) {
		h.api.must("GET", "/api/projects/"+h.project.ID, nil, http.StatusOK, &p)
		return p
	}
	before := project().Name

	set("type a test command", "test_command", "make check")
	b.waitJS("saved", `document.querySelector("#settings-sheet .save-note")?.textContent === "Saved"`)
	if p := project(); p.TestCommand != "make check" {
		t.Fatalf("test command not saved: %+v", p)
	}

	set("empty the name", "name", "")
	b.waitJS("the error under the name", `document.querySelector("#settings-form [name=name]").closest(".field").nextElementSibling?.classList.contains("field-error")`)
	if p := project(); p.Name != before {
		t.Fatalf("an empty name was saved: %+v", p)
	}
	set("name it again", "name", "Renamed")
	b.waitJS("the error gone", `!document.querySelector("#settings-form .field-error")`)
	b.waitJS("the new name in the header", `document.body.textContent.includes("Renamed")`)
	if p := project(); p.Name != "Renamed" {
		t.Fatalf("name not saved: %+v", p)
	}

	// General is the name, color and icon; the commands have a section of their own.
	b.waitJS("General and Commands", `document.querySelector("#settings-sheet-section-general [name=color_pick]") &&
		document.querySelector("#settings-sheet-section-commands [name=test_command]") && !document.querySelector("#settings-sheet-section-general [name=test_command]")`)
	// The color is one picker with None.
	b.until("show General", `document.querySelector("#settings-sheet-section-general").classList.contains("current")`,
		chromedp.Click(chromedp.ID("settings-sheet-rail-general")))
	b.waitJS("no color yet", `document.querySelector("#settings-form [name=color_pick][value='']").checked`)
	b.do("pick red", chromedp.Click(chromedp.CSS(`#settings-swatches input[value="#ef6b6b"]`)))
	waitFor(t, nil, "the color saved", func() bool { return project().Color == "#ef6b6b" })
	b.do("pick None", chromedp.Click(chromedp.CSS(`#settings-swatches .swatch-none`)))
	waitFor(t, nil, "the color cleared", func() bool { return project().Color == "" })

	// The release tag format is a deploy setting: it is in Deploy, not in Approval & push.
	b.waitJS("the tag format in Deploy", `document.querySelector("#settings-sheet-section-deploy [name=tag_format]") &&
		!document.querySelector("#settings-sheet-section-approval [name=tag_format]")`)
	b.until("show Deploy", `document.querySelector("#settings-sheet-section-deploy").classList.contains("current")`,
		chromedp.Click(chromedp.ID("settings-sheet-rail-deploy")))
	set("set the tag format", "tag_format", "vX.Y.Z")
	waitFor(t, nil, "the tag format saved", func() bool {
		var p struct {
			TagFormat string `json:"tag_format"`
		}
		h.api.must("GET", "/api/projects/"+h.project.ID, nil, http.StatusOK, &p)
		return p.TagFormat == "vX.Y.Z"
	})
}

// The Organization sheet: Sign-in is one section, the wall view is here,
// Billing has a group of its own, and the project menu pauses the project
// apart from the queue.
func TestBrowserOrgSheet(t *testing.T) {
	chrome := needChrome(t)
	h := startRunnerHub(t)
	b := newBrowser(t, chrome)
	b.signIn(h)
	b.until("open the account menu", `document.querySelector("#foot-menu").open`, chromedp.Click(chromedp.CSS(`#foot-menu > summary`)))
	b.until("open Organization", `document.querySelector("#org-sheet").open`, chromedp.Click(chromedp.ID("org-open")))
	b.waitJS("its rail", `(() => {
		const items = [...document.querySelectorAll("#org-sheet .rail-item")].map((x) => x.dataset.rail);
		const heads = [...document.querySelectorAll("#org-sheet .rail-head")].map((x) => x.textContent);
		return ["members", "signin", "wall", "billing"].every((k) => items.includes(k)) && !["access", "sso", "usage", "tokens", "planners"].some((k) => items.includes(k)) &&
			heads.includes("Billing") && !heads.includes("Account");
	})()`)
	b.until("show Wall view", `document.querySelector("#org-sheet-section-wall").classList.contains("current")`,
		chromedp.Click(chromedp.ID("org-sheet-rail-wall")))
	b.waitJS("the wall link", `document.querySelector("#wall-link")?.textContent.includes("/wall")`)
	// Its owner sees the org's usage, with a CSV of it, in Billing & usage.
	b.until("show Billing & usage", `document.querySelector("#org-sheet-section-billing").classList.contains("current")`,
		chromedp.Click(chromedp.ID("org-sheet-rail-billing")))
	b.waitJS("the usage", `document.querySelector("#org-usage-body")?.textContent.includes("No Claude runs") &&
		document.querySelector("#org-usage-csv").href.includes("format=csv")`)
	// Clicked until closed: a click lost while the sheet settles leaves it
	// open (modal), and it takes every click after.
	b.until("close Organization", `!document.querySelector("#org-sheet").open`,
		chromedp.Click(chromedp.CSS(`#org-sheet .sheet-head button`)))
	b.waitJS("Account has no wall view or Claude status", `!document.querySelector("#account-sheet .rail-item[data-rail=wall], #account-sheet .rail-item[data-rail=claudestatus]")`)
	b.waitJS("the project menu's pause says it is this project's", `document.querySelector("#pm-pause").textContent.includes("this project")`)
	b.waitJS("no Pause queue in Claude usage", `!document.querySelector("#usage-sheet #queue-toggle")`)
}

// On a phone the board shows one lane at a time, and a sideways swipe moves
// to the next or previous shown lane, as the tabs do. Not from the screen's
// edge, not mostly vertical, not in something that scrolls sideways, not
// past the first or last lane, and not once a long-press dragged a card.
func TestBrowserSwipeLanes(t *testing.T) {
	chrome := needChrome(t)
	h := startRunnerHub(t)
	api, pid := h.api, h.project.ID
	b := newBrowser(t, chrome)
	b.signIn(h)
	b.do("a phone's screen", chromedp.EmulateViewport(390, 844, chromedp.EmulatePortrait, chromedp.EmulateMobile, chromedp.EmulateTouch))
	// A task first: a project with none shows the first-task screen, not the lanes.
	var draft struct{ ID string }
	api.must("POST", "/api/projects/"+pid+"/todos", map[string]any{"title": "Hold me", "prompt": "Stay a draft"}, http.StatusCreated, &draft)
	b.waitCard(draft.ID, "draft")
	b.waitJS("the one-lane layout", `!matchMedia("(min-width: 1024px)").matches && document.querySelectorAll("#board .col").length && [...document.querySelectorAll("#board .col")].filter((c) => c.offsetWidth).length === 1`)
	// Chrome on Linux also takes a sideways swipe the page doesn't scroll as
	// Back or Forward: a swipe left went Forward to Project settings closed a
	// moment before (opening it over the board), a swipe right Back to a blank
	// page. The page turns that off where it switches lanes.
	b.waitJS("no history swipes", `getComputedStyle(document.documentElement).overscrollBehaviorX === "none"`)

	// Count the slide-ins of a lane, and note how far the page got wider than
	// the screen while one ran: a phone grows its layout viewport to fit, which
	// pushes the fixed bottom nav off-screen.
	if _, err := chromedp.Run(b.ctx, chromedp.Evaluate[bool](`(() => {
		window.e2eSlides = 0;
		window.e2eOverflow = 0;
		const animate = Element.prototype.animate;
		Element.prototype.animate = function (...a) {
			if (!this.matches(".col")) return animate.apply(this, a);
			window.e2eSlides++;
			const r = animate.apply(this, a);
			r.pause();
			r.currentTime = 0;
			window.e2eOverflow = Math.max(window.e2eOverflow, document.documentElement.scrollWidth - document.documentElement.clientWidth);
			r.play();
			return r;
		};
		return true;
	})()`)); err != nil {
		b.fail("count the slide-ins", err)
	}

	lane := func(want string) {
		t.Helper()
		b.waitJS("the "+want+" lane", fmt.Sprintf(`document.querySelector("#board .col.active")?.dataset.lane === %q && document.querySelector(".lane-tab[aria-selected=true]")?.dataset.lane === %q`, want, want))
	}
	// swipe drags one finger from (x0, y0) to (x1, y1), holding it down
	// first for hold.
	swipe := func(what string, x0, y0, x1, y1 float64, hold time.Duration) {
		t.Helper()
		b.do(what, chromedp.Func(func(ctx context.Context, tg *chromedp.Target) error {
			touch := func(typ input.DispatchTouchEventType, x, y float64) error {
				p := input.DispatchTouchEventParams{Type: typ, TouchPoints: []*input.TouchPoint{}}
				if typ != input.DispatchTouchEventTypeTouchEnd {
					p.TouchPoints = []*input.TouchPoint{{X: x, Y: y}}
				}
				_, err := cdp.Call(ctx, tg, input.DispatchTouchEvent, p)
				return err
			}
			if err := touch(input.DispatchTouchEventTypeTouchStart, x0, y0); err != nil {
				return err
			}
			time.Sleep(hold)
			for i := 1; i <= 6; i++ {
				f := float64(i) / 6
				if err := touch(input.DispatchTouchEventTypeTouchMove, x0+(x1-x0)*f, y0+(y1-y0)*f); err != nil {
					return err
				}
				time.Sleep(16 * time.Millisecond)
			}
			return touch(input.DispatchTouchEventTypeTouchEnd, 0, 0)
		}))
	}
	still := func(what, want string) {
		t.Helper()
		time.Sleep(300 * time.Millisecond)
		lane(want)
	}

	b.until("show the drafts", `document.querySelector("#board .col.active")?.dataset.lane === "draft"`, chromedp.Click(chromedp.CSS(`.lane-tab[data-lane=draft]`)))
	still("swipe right on the first lane", "draft")
	swipe("swipe right on the first lane", 120, 500, 300, 510, 0)
	still("swipe right on the first lane", "draft")

	swipe("swipe left", 300, 500, 120, 510, 0)
	lane("queued")
	b.waitJS("a slide-in", `window.e2eSlides === 1`)
	b.waitJS("a slide-in within the screen's width", `window.e2eOverflow === 0`)
	swipe("swipe right", 120, 500, 300, 520, 0)
	lane("draft")

	swipe("a short swipe", 300, 500, 260, 500, 0)
	still("a short swipe", "draft")
	swipe("a mostly vertical swipe", 300, 400, 220, 600, 0)
	still("a mostly vertical swipe", "draft")
	swipe("a swipe from the screen's edge", 385, 500, 150, 500, 0)
	still("a swipe from the screen's edge", "draft")

	// In something that scrolls sideways (a code block, a row of chips). A
	// re-render (a runner's update, any time) replaces the lane and the
	// scroller with it, so it is put back at once, before the next touch.
	if _, err := chromedp.Run(b.ctx, chromedp.Evaluate[bool](`(() => {
		const s = document.createElement("div");
		s.id = "e2e-scroller";
		s.style.cssText = "overflow-x: auto; position: fixed; left: 0; right: 0; top: 300px; height: 80px; z-index: 50";
		s.innerHTML = '<div style="width: 2000px; height: 80px"></div>';
		const add = () => s.isConnected || document.querySelector("#board .col.active .col-body").append(s);
		add();
		window.e2eScroller = new MutationObserver(add);
		window.e2eScroller.observe(document.querySelector("#board"), { childList: true });
		return true;
	})()`)); err != nil {
		b.fail("add a sideways scroller", err)
	}
	swipe("swipe in a sideways scroller", 300, 340, 100, 340, 0)
	still("swipe in a sideways scroller", "draft")
	b.waitJS("the scroller still there", `!!document.querySelector("#e2e-scroller")`)
	if _, err := chromedp.Run(b.ctx, chromedp.Evaluate[bool](`window.e2eScroller.disconnect(), document.querySelector("#e2e-scroller").remove(), true`)); err != nil {
		b.fail("remove the sideways scroller", err)
	}

	// A long-press drags the card instead.
	b.do("scroll the card into view", chromedp.ScrollIntoView(chromedp.CSS(cardSel(draft.ID))))
	r, err := chromedp.Run(b.ctx, chromedp.Evaluate[struct{ X, Y float64 }](fmt.Sprintf(`(() => { const r = document.querySelector(%q).getBoundingClientRect(); return { x: r.left + r.width / 2, y: r.top + r.height / 2 }; })()`, cardSel(draft.ID))))
	if err != nil {
		b.fail("find the card", err)
	}
	if _, err := chromedp.Run(b.ctx, chromedp.Evaluate[bool](`(() => {
		window.e2eDragged = false;
		new MutationObserver(() => { if (document.body.classList.contains("is-dragging")) window.e2eDragged = true; })
			.observe(document.body, { attributes: true, attributeFilter: ["class"] });
		return true;
	})()`)); err != nil {
		b.fail("watch for a drag", err)
	}
	swipe("long-press and drag the card sideways", r.X+80, r.Y, r.X-100, r.Y+5, 500*time.Millisecond)
	b.waitJS("the card dragged", `window.e2eDragged`)
	still("long-press and drag the card sideways", "draft")
	b.waitJS("the drag over", `!document.body.classList.contains("is-dragging")`)

	// The last lane, and a hidden one: with auto approve, Review isn't shown.
	b.until("open the project menu", `document.querySelector("#project-menu").open`, chromedp.Click(chromedp.CSS(`#project-menu > summary`)))
	b.until("open the settings", `document.querySelector("#settings-sheet").open`, chromedp.Click(chromedp.ID("pm-settings")))
	if _, err := chromedp.Run(b.ctx, chromedp.Evaluate[bool](`(() => {
		document.querySelector("#settings-form [name=auto_approve]").click(); // saves at once
		return document.querySelector("#settings-form [name=auto_approve]").checked;
	})()`)); err != nil {
		b.fail("approve automatically", err)
	}
	b.waitJS("saved", `document.querySelector("#settings-sheet .save-note")?.textContent === "Saved"`)
	if _, err := chromedp.Run(b.ctx, chromedp.Evaluate[bool](`document.querySelector("#settings-sheet").close(), true`)); err != nil {
		b.fail("close the settings", err)
	}
	b.waitJS("Review hidden", `document.querySelector(".lane-tab[data-lane=review]")?.hidden && document.querySelector('#board .col[data-lane="review"]').hidden`)
	b.until("show Running", `document.querySelector("#board .col.active")?.dataset.lane === "in_progress"`, chromedp.Click(chromedp.CSS(`.lane-tab[data-lane=in_progress]`)))
	// Merging shows, even while nothing merges.
	b.waitJS("Merging shown", `document.querySelector(".lane-tab[data-lane=merging]")?.hidden === false`)
	swipe("swipe left past Review", 300, 500, 120, 500, 0)
	lane("merging")
	swipe("swipe left to Merged", 300, 500, 120, 500, 0)
	lane("done")
	swipe("swipe right to Merging", 120, 500, 300, 500, 0)
	lane("merging")
	swipe("swipe right past Review", 120, 500, 300, 500, 0)
	lane("in_progress")
	b.until("show Merged", `document.querySelector("#board .col.active")?.dataset.lane === "done"`, chromedp.Click(chromedp.CSS(`.lane-tab[data-lane=done]`)))
	swipe("swipe left on the last lane", 300, 500, 120, 500, 0)
	still("swipe left on the last lane", "done")

	// The tabs are a tablist: each controls its lane, only the chosen one is in
	// the Tab order, and the arrows, Home and End move between the shown ones.
	b.waitJS("tabs and their panels", `[...document.querySelectorAll("#lane-tabs .lane-tab")].every((t) => {
		const p = document.getElementById(t.getAttribute("aria-controls"));
		return p?.getAttribute("role") === "tabpanel" && p.getAttribute("aria-labelledby") === t.id &&
			t.tabIndex === (t.getAttribute("aria-selected") === "true" ? 0 : -1);
	})`)
	if _, err := chromedp.Run(b.ctx, chromedp.Evaluate[bool](`document.querySelector(".lane-tab[data-lane=done]").focus(), true`)); err != nil {
		b.fail("focus the Merged tab", err)
	}
	focused := func(want string) {
		t.Helper()
		lane(want)
		b.waitJS("focus on the "+want+" tab", fmt.Sprintf(`document.activeElement?.dataset.lane === %q && document.activeElement.tabIndex === 0`, want))
	}
	b.do("Home", chromedp.KeyEvent(kb.Home))
	focused("draft")
	b.do("ArrowLeft on the first tab", chromedp.KeyEvent(kb.ArrowLeft))
	focused("done")
	b.do("ArrowLeft to Merging", chromedp.KeyEvent(kb.ArrowLeft))
	focused("merging")
	b.do("ArrowLeft past Review", chromedp.KeyEvent(kb.ArrowLeft))
	focused("in_progress")
	b.do("End", chromedp.KeyEvent(kb.End))
	focused("done")

	// No slide-in when the user asks for less motion.
	b.do("reduce motion", chromedp.Func(func(ctx context.Context, tg *chromedp.Target) error {
		_, err := cdp.Call(ctx, tg, emulation.SetEmulatedMedia, emulation.SetEmulatedMediaParams{
			Features: []*emulation.MediaFeature{{Name: "prefers-reduced-motion", Value: "reduce"}}})
		return err
	}))
	b.waitJS("reduced motion", `matchMedia("(prefers-reduced-motion: reduce)").matches`)
	slides := `window.e2eSlides`
	before, err := chromedp.Run(b.ctx, chromedp.Evaluate[int](slides))
	if err != nil {
		b.fail("count the slide-ins", err)
	}
	swipe("swipe right with reduced motion", 120, 500, 300, 500, 0)
	lane("merging")
	b.waitJS("no slide-in", fmt.Sprintf(`window.e2eSlides === %d`, before))
}

// Create a custom scan from the Scans page: the card after the list opens
// the editor with only a title and a prompt showing, Advanced closed, and a
// scan saved without a name gets one made from its title.
func TestBrowserCustomScan(t *testing.T) {
	chrome := needChrome(t)
	h := startRunnerHub(t)
	b := newBrowser(t, chrome)
	b.signIn(h)
	shot := func(name string) {
		if dir := os.Getenv("DASH_TEST_SHOTS"); dir != "" {
			buf, err := chromedp.Run(b.ctx, chromedp.FullScreenshot(90))
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, name+".jpg"), buf, 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}

	b.topMenu("pm-scans", `document.querySelector("#scans-sheet").open`)
	b.waitJS("the create card after the list", `(() => {
		const c = document.querySelector("#scan-create");
		return !c.hidden && document.querySelector("#scan-list").children.length > 0 &&
			c.previousElementSibling.id === "scan-list" && c.querySelector("#scan-new").textContent.includes("Create custom scan") &&
			!document.querySelector(".scan-bar #scan-new");
	})()`)
	b.do("scroll to the card", chromedp.ScrollIntoView(chromedp.ID("scan-create")))
	shot("scans")
	b.until("open the editor", `document.querySelector("#scan-sheet").open`, chromedp.Click(chromedp.ID("scan-new")))
	b.waitJS("only the essentials", `!document.querySelector("#scan-advanced").open && document.activeElement === document.querySelector("#scan-form [name=title]")`)
	shot("editor")
	b.typeInto("write the scan's title", `#scan-form [name=title]`, "API error handling")
	b.typeInto("write the scan's prompt", `#scan-form [name=prompt]`, "Find handlers that leak internal errors.")
	b.until("save it", `!document.querySelector("#scan-sheet").open`, chromedp.Click(chromedp.CSS(`#scan-form button[value=save]`)))
	b.waitJS("the new scan listed", `!!document.querySelector('.scan-card[data-scan="api-error-handling"]')`)
	var res struct {
		Scans []struct {
			Name, Title, Kind, Scope, Source, Prompt string
		} `json:"scans"`
	}
	h.api.must("GET", "/api/projects/"+h.project.ID+"/scans", nil, http.StatusOK, &res)
	i := slices.IndexFunc(res.Scans, func(s struct{ Name, Title, Kind, Scope, Source, Prompt string }) bool {
		return s.Name == "api-error-handling"
	})
	if i < 0 || res.Scans[i].Title != "API error handling" || res.Scans[i].Kind != "custom" || res.Scans[i].Scope != "repo" || res.Scans[i].Source != "dash" {
		t.Fatalf("scans: %+v", res.Scans)
	}

	// Editing it opens Advanced only when something there is set. The edit
	// actions are in the card's details.
	b.clickIn(".scan-card", "API error handling", ".scan-more")
	b.clickIn(".scan-card", "API error handling", ".scan-actions .link")
	b.waitJS("the editor, Advanced closed", `document.querySelector("#scan-sheet").open && !document.querySelector("#scan-advanced").open && document.querySelector("#scan-form [name=name]").readOnly`)
	// The model is the task form's choice.
	b.waitJS("the model select", `(() => {
		const opts = (f) => [...document.querySelector(f + " select[name=model]").options].map((o) => o.value + ":" + o.textContent).join();
		return opts("#scan-form") === opts("#todo-form") && opts("#scan-form") === ":Default,opus:Opus,sonnet:Sonnet,haiku:Haiku";
	})()`)
}

// On a desktop a task is edited in its detail pane: the title in place,
// the instructions in the Markdown editor with Ctrl+Enter / Esc, priority,
// model and dependencies from the controls under the title. Esc never closes
// the pane while a field is being edited. A phone keeps the task form.
func TestBrowserInlineEdit(t *testing.T) {
	chrome := needChrome(t)
	h := startRunnerHub(t)
	api, pid := h.api, h.project.ID
	b := newBrowser(t, chrome)
	b.signIn(h)

	var base, task struct{ ID string }
	api.must("POST", "/api/projects/"+pid+"/todos", map[string]any{"title": "Base", "prompt": "Lay the ground"}, http.StatusCreated, &base)
	api.must("POST", "/api/projects/"+pid+"/todos", map[string]any{"title": "Rename me", "prompt": "Old instructions"}, http.StatusCreated, &task)
	b.waitCard(task.ID, "draft")
	b.openTask(task.ID)
	b.waitJS("the editable pane", `document.querySelector("#d-title").classList.contains("editable") && !document.querySelector("#d-meta-edit").hidden &&
		!document.querySelector("#d-prompt-wrap").open && document.querySelector("#d-prompt-first").textContent === "Old instructions" &&
		!!document.querySelector("#d-prompt .edit-prompt") &&
		![...document.querySelectorAll("#d-actions .btn")].some((e) => e.textContent.trim() === "Edit")`)
	var td struct {
		Title, Prompt, Model string
		Priority             *int
		DependsOn            []string `json:"depends_on"`
	}
	get := func() { api.must("GET", "/api/todos/"+task.ID, nil, http.StatusOK, &td) }
	paneOpen := `!document.querySelector("#detail").hidden`

	// The title: Esc cancels (the pane stays), Enter saves.
	// The heading holds a real button, so a screen reader hears a rename control.
	b.waitJS("the rename button", `document.querySelector("#d-title > button.title-edit[aria-describedby='d-title-hint']")?.textContent === "Rename me"`)
	b.until("edit the title", `!document.querySelector("#d-title-input").hidden`, chromedp.Click(chromedp.ID("d-title")))
	b.do("type and cancel", chromedp.KeyEvent("Nope"), chromedp.KeyEvent(kb.Escape))
	b.waitJS("the title back, focused", paneOpen+` && document.querySelector("#d-title-input").hidden && document.querySelector("#d-title").textContent === "Rename me" &&
		document.activeElement === document.querySelector("#d-title .title-edit")`)
	b.until("edit the title again from the keyboard", `!document.querySelector("#d-title-input").hidden`, chromedp.KeyEvent("\r"))
	b.do("type and save", chromedp.KeyEvent("Renamed\r"))
	b.waitJS("the new title", `document.querySelector("#d-title-input").hidden && document.querySelector("#d-title").textContent === "Renamed"`)
	if get(); td.Title != "Renamed" {
		t.Fatalf("title after saving: %q", td.Title)
	}

	// The instructions: Esc cancels, Ctrl+Enter saves.
	editor := `#d-prompt-edit .cm-content`
	// The prompt opens folded to its first line; Show unfolds it.
	b.until("unfold the instructions", `document.querySelector("#d-prompt-wrap").open`, chromedp.Click(chromedp.CSS(`#d-prompt-wrap > summary`)))
	b.until("edit the instructions", `!document.querySelector("#d-prompt-edit").hidden`, chromedp.Click(chromedp.CSS(`#d-prompt .edit-prompt`)))
	b.waitJS("the editor focused", `document.activeElement?.matches(`+fmt.Sprintf("%q", editor)+`)`)
	b.do("type and cancel", chromedp.KeyEvent(" discarded"), chromedp.KeyEvent(kb.Escape))
	b.waitJS("the instructions back", paneOpen+` && document.querySelector("#d-prompt-edit").hidden && document.querySelector("#d-prompt .md").textContent.trim() === "Old instructions"`)
	b.until("click the instructions", `!document.querySelector("#d-prompt-edit").hidden`, chromedp.Click(chromedp.CSS(`#d-prompt .md`)))
	b.waitJS("the editor focused", `document.activeElement?.matches(`+fmt.Sprintf("%q", editor)+`)`)
	b.do("type and save", chromedp.KeyEvent(" and new ones"), chromedp.KeyEvent("\r", chromedp.KeyModifiers(chromedp.ModifierCtrl)))
	b.waitJS("the saved instructions", paneOpen+` && document.querySelector("#d-prompt-edit").hidden && document.querySelector("#d-prompt .md").textContent.trim() === "Old instructions and new ones"`)
	if get(); td.Prompt != "Old instructions and new ones" {
		t.Fatalf("instructions after saving: %q", td.Prompt)
	}

	// Priority (None, High or Urgent), model and dependencies save as they change.
	pick := func(label, value string) {
		t.Helper()
		if _, err := chromedp.Run(b.ctx, chromedp.Evaluate[bool](fmt.Sprintf(`(() => {
			const s = document.querySelector('#d-meta-edit select[aria-label=%q]');
			s.value = %q;
			return s.dispatchEvent(new Event("change"));
		})()`, label, value))); err != nil {
			t.Fatalf("pick %s %s: %v", label, value, err)
		}
	}
	b.waitJS("the priority choices", `[...document.querySelector("#d-meta-edit select[aria-label=Priority]").options].map((o) => o.textContent).join() === "None,High,Urgent"`)
	pick("Priority", "urgent")
	waitFor(t, nil, "Urgent saved", func() bool { get(); return td.Priority != nil && *td.Priority < 0 })
	b.waitJS("Urgent shown", `document.querySelector("#d-meta-edit select[aria-label=Priority]").value === "urgent"`)
	pick("Priority", "high")
	waitFor(t, nil, "High saved", func() bool { get(); return td.Priority != nil && *td.Priority == 0 })
	pick("Model", "haiku")
	waitFor(t, nil, "the model saved", func() bool { get(); return td.Model == "haiku" })
	b.until("open the dependencies", `!document.querySelector("#d-meta-edit .dep-pop").hidden`, chromedp.Click(chromedp.CSS(`#d-meta-edit .meta-btn`)))
	b.do("tick Base", chromedp.Click(chromedp.CSS(fmt.Sprintf(`#d-meta-edit .dep-pop input[value=%q]`, base.ID))))
	waitFor(t, nil, "the dependency saved", func() bool { get(); return slices.Equal(td.DependsOn, []string{base.ID}) })
	b.do("close the list", chromedp.KeyEvent(kb.Escape))
	b.waitJS("the list closed, the pane open", paneOpen+` && !document.querySelector("#d-meta-edit .dep-pop:not([hidden])") && document.querySelector("#d-meta-edit .meta-btn").textContent === "Depends on 1 task"`)

	// ⋯ drops a menu down under itself: groups with lines between them,
	// Delete in red last. Arrows move, Esc closes it and only it.
	menuOpen := `!!document.querySelector(".pop-menu") && document.querySelector("#d-more").getAttribute("aria-expanded") === "true"`
	menuShut := `!document.querySelector(".pop-menu") && document.querySelector("#d-more").getAttribute("aria-expanded") === "false"`
	focused := func(label string) string {
		return fmt.Sprintf(`document.activeElement?.closest(".pop-menu") && document.activeElement.textContent.includes(%q)`, label)
	}
	b.until("open ⋯", menuOpen, chromedp.Click(chromedp.ID("d-more")))
	b.waitJS("the groups", `(() => {
		const m = document.querySelector(".pop-menu"), kids = [...m.children], last = m.lastElementChild;
		const seps = kids.filter((e) => e.matches("hr.menu-sep"));
		const btn = document.querySelector("#d-more").getBoundingClientRect(), r = m.getBoundingClientRect();
		return seps.length >= 1 && !kids[0].matches("hr") && !last.matches("hr") && !kids.some((e, i) => e.matches("hr") && kids[i + 1]?.matches("hr")) &&
			last.textContent.includes("Delete task…") && last.classList.contains("danger") &&
			[...m.querySelectorAll("button")].some((e) => e.textContent.includes("Clear priority")) &&
			r.top >= btn.bottom && r.right <= btn.right + 1 && btn.right - r.right <= 9; // right-aligned, kept 8px off the screen's edge
	})()`)
	b.waitJS("the first row focused", focused("Edit in the full form"))
	b.do("arrow down", chromedp.KeyEvent(kb.ArrowDown))
	b.waitJS("the next row focused", `document.activeElement?.closest(".pop-menu") && document.activeElement !== document.querySelector(".pop-menu button")`)
	b.do("to the end", chromedp.KeyEvent(kb.End))
	b.waitJS("Delete focused", focused("Delete task…"))
	b.do("arrow down past the end", chromedp.KeyEvent(kb.ArrowDown))
	b.waitJS("back to the first row", focused("Edit in the full form"))
	b.do("close it", chromedp.KeyEvent(kb.Escape))
	b.waitJS("the menu closed, the pane open, ⋯ focused", paneOpen+` && `+menuShut+` && document.activeElement?.id === "d-more"`)
	b.until("open ⋯ again", menuOpen, chromedp.Click(chromedp.ID("d-more")))
	b.do("click ⋯ again", chromedp.Click(chromedp.ID("d-more")))
	b.waitJS("the menu closed by its button", paneOpen+` && `+menuShut)
	// A chat or a log that scrolls itself leaves the menu open, its row still
	// focused; a scroll of what the button is in closes it.
	b.until("open ⋯ to scroll", menuOpen, chromedp.Click(chromedp.ID("d-more")))
	b.waitJS("the first row focused", focused("Edit in the full form"))
	b.run("scroll a log elsewhere", scrollElsewhere)
	b.waitJS("the menu still open, its row focused", `window.e2eScrolled && `+menuOpen+` && `+focused("Edit in the full form"))
	b.run("scroll what the button is in", `document.querySelector("#d-more").parentElement.dispatchEvent(new Event("scroll"))`)
	b.waitJS("the menu closed by the scroll", paneOpen+` && `+menuShut)
	b.until("open ⋯ to pick", menuOpen, chromedp.Click(chromedp.ID("d-more")))
	b.clickText(".pop-menu button", "Duplicate as a new draft")
	b.waitJS("duplicated, the menu closed", menuShut+` && [...document.querySelectorAll("#toasts .toast")].some((e) => e.textContent.includes("Duplicated as a draft"))`)

	// A phone keeps the task form.
	b.do("a phone's screen", chromedp.EmulateViewport(390, 844, chromedp.EmulatePortrait, chromedp.EmulateMobile, chromedp.EmulateTouch))
	b.waitJS("the Edit button, nothing in place", `[...document.querySelectorAll("#d-actions .btn")].some((e) => e.textContent.trim() === "Edit") &&
		!document.querySelector("#d-title").classList.contains("editable") && document.querySelector("#d-meta-edit").hidden && !document.querySelector("#d-prompt .edit-prompt")`)
	// There ⋯'s menu fits the screen, its rows tall enough for a finger.
	b.until("open ⋯ on a phone", menuOpen, chromedp.Click(chromedp.ID("d-more")))
	b.waitJS("the menu on the screen", `(() => {
		const m = document.querySelector(".pop-menu"), r = m.getBoundingClientRect();
		return r.left >= 0 && r.right <= innerWidth && r.top >= 0 && r.bottom <= innerHeight &&
			[...m.querySelectorAll("button")].every((e) => e.getBoundingClientRect().height >= 44);
	})()`)
	b.do("close it", chromedp.KeyEvent(kb.Escape))
	b.waitJS("the menu closed, the pane open", paneOpen+` && `+menuShut)
}

// scrollElsewhere is JS that adds a box to the page and scrolls it to its end,
// as a chat following its reply does. window.e2eScrolled is true once the
// page's handlers have seen that scroll.
const scrollElsewhere = `(() => {
	window.e2eScrolled = false;
	const box = document.createElement("div");
	box.style.cssText = "position:fixed;left:0;bottom:0;width:20px;height:20px;overflow:auto;pointer-events:none";
	box.append(document.createElement("div"));
	box.firstChild.style.height = "500px";
	box.addEventListener("scroll", () => setTimeout(() => { box.remove(); window.e2eScrolled = true; }), { once: true });
	document.body.append(box);
	box.scrollTop = box.scrollHeight;
	return true;
})()`

// A runner low on disk space: with thresholds that make its real disk
// "low", the status popover says so (a full one is a banner on the board), and the runner's page in Runners its
// Disk section with the warning and the thresholds to change; set back to
// the defaults, the warning goes. On a wide screen and a phone's.
func TestBrowserRunnerDiskWarning(t *testing.T) {
	endToEnd(t)
	chrome := needChrome(t)
	h := startRunnerHub(t)
	b := newBrowser(t, chrome)
	b.signIn(h)
	path := "/api/runners/" + h.runnerID
	for deadline := time.Now().Add(60 * time.Second); ; time.Sleep(200 * time.Millisecond) {
		var list struct {
			Runners []struct {
				Reported *struct {
					Disk *struct{ Volumes []json.RawMessage } `json:"disk"`
				} `json:"reported"`
			} `json:"runners"`
		}
		h.api.must("GET", "/api/runners", nil, http.StatusOK, &list)
		if len(list.Runners) == 1 && list.Runners[0].Reported != nil && list.Runners[0].Reported.Disk != nil && len(list.Runners[0].Reported.Disk.Volumes) > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the runner didn't report its disk space")
		}
	}
	h.api.must("PATCH", path, map[string]any{"disk": map[string]any{"warn_percent": 99, "warn_gb": 100000, "min_free_gb": 0.01}}, http.StatusOK, nil)
	// Nearly full: the status icon's dot and a row in its popover, not a banner.
	b.waitJS("the status dot", `document.querySelector("#status-btn").dataset.tone !== "ok" && document.querySelector("#disk-banner").hidden`)
	b.openStatus(`document.querySelector("#status-list .status-row[data-key=disk]")?.textContent.includes("free of")`)
	b.until("open the runner from the status", `document.querySelector("#runners-sheet").open && !!document.querySelector("#runners-main .current .runner-disk-warn")`,
		chromedp.Click(chromedp.CSS(`#status-list .status-row[data-key=disk] button`)))
	b.waitJS("its thresholds", `document.querySelector("#runner-detail .runner-disk-settings input[aria-label^='Warn below percent']")?.value === "99"`)
	b.waitJS("the rail marks it", `document.querySelector("#runners-nav .runner-rail-warn")?.title === "Disk nearly full"`)
	b.do("a phone's screen", chromedp.EmulateViewport(390, 844, chromedp.EmulatePortrait, chromedp.EmulateMobile, chromedp.EmulateTouch))
	b.waitJS("no sideways scrolling", `document.querySelector("#runners-main").scrollWidth <= document.querySelector("#runners-main").clientWidth + 1`)
	b.until("close the Runners sheet", `!document.querySelector("#runners-sheet").open`, chromedp.KeyEvent(kb.Escape))
	// Too full to start a task: that blocks work, so it is a banner on the board.
	h.api.must("PATCH", path, map[string]any{"disk": map[string]any{"min_free_gb": 100000}}, http.StatusOK, nil)
	b.waitJS("the banner says full", `!document.querySelector("#disk-banner").hidden && document.querySelector("#disk-banner").textContent.includes("starts no tasks") && document.querySelector("#status-btn").dataset.tone === "bad"`)

	h.api.must("PATCH", path, map[string]any{"disk": map[string]any{"warn_percent": 0.01, "warn_gb": 0.001, "min_free_gb": 0.01}}, http.StatusOK, nil)
	b.waitJS("the banner and the row gone", `document.querySelector("#disk-banner").hidden && !document.querySelector("#status-list .status-row[data-key=disk]")`)
}

// Build on: a merged task is listed under Build on in the full task form;
// the task saved with it waits on nothing and shows "Builds on #id title"
// in its detail. On a wide screen and a phone's.
func TestBrowserBuildOn(t *testing.T) {
	endToEnd(t)
	chrome := needChrome(t)
	h := startRunnerHub(t)
	api, pid := h.api, h.project.ID
	b := newBrowser(t, chrome)
	b.signIn(h)
	shot := func(name string) {
		if dir := os.Getenv("DASH_TEST_SHOTS"); dir != "" {
			buf, err := chromedp.Run(b.ctx, chromedp.FullScreenshot(90))
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, name+".jpg"), buf, 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}

	var base struct{ ID string }
	api.must("POST", "/api/projects/"+pid+"/todos", map[string]any{"title": "Lay the ground", "prompt": "add a done file", "enqueue": true}, http.StatusCreated, &base)
	waitStatus(t, api, "/api/todos/"+base.ID, "review", nil)
	api.must("POST", "/api/todos/"+base.ID+"/approve", nil, http.StatusAccepted, nil)
	waitStatus(t, api, "/api/todos/"+base.ID, "merged", nil)

	for _, size := range []struct {
		name string
		vp   chromedp.Action[chromedp.Void]
	}{
		{"wide", chromedp.EmulateViewport(1280, 900)},
		{"phone", chromedp.EmulateViewport(390, 844, chromedp.EmulatePortrait, chromedp.EmulateMobile, chromedp.EmulateTouch)},
	} {
		b.do("a "+size.name+" screen", size.vp)
		b.until("open the new task sheet", `document.querySelector("#quick-sheet").open`, chromedp.Click(chromedp.ID("new-todo")))
		b.typeInto("write the task", `#quick-sheet[open] #quick-rows .quick-row`, "Follow up "+size.name)
		b.waitJS("the task written", `document.querySelector("#quick-rows .quick-row").value === "Follow up `+size.name+`"`)
		b.moreOptions("open the full form")
		b.waitJS("Build on lists the merged task", fmt.Sprintf(`(() => {
			const f = document.querySelector("#todo-buildon-field"), s = document.querySelector("#todo-form").builds_on;
			return !f.hidden && f.getBoundingClientRect().width > 0 && s.options[0].value === "" &&
				[...s.options].some((o) => o.value === %q && o.textContent.includes("Lay the ground"));
		})()`, base.ID))
		if _, err := chromedp.Run(b.ctx, chromedp.Evaluate[bool](fmt.Sprintf(`(() => {
			const s = document.querySelector("#todo-form").builds_on;
			s.value = %q;
			s.scrollIntoView();
			return s.dispatchEvent(new Event("change"));
		})()`, base.ID))); err != nil {
			b.fail("pick the task to build on", err)
		}
		shot("buildon-form-" + size.name)
		b.until("save the draft", `!document.querySelector("#todo-sheet").open`, chromedp.Click(chromedp.CSS(`#todo-form button[value=draft]`)))
		id := waitTodo(t, api, pid, "Follow up "+size.name)
		var td struct {
			BuildsOn string `json:"builds_on"`
		}
		api.must("GET", "/api/todos/"+id, nil, http.StatusOK, &td)
		if td.BuildsOn != base.ID {
			t.Fatalf("%s: builds_on %q, want %q", size.name, td.BuildsOn, base.ID)
		}
		b.openTask(id)
		b.waitJS("Builds on in the detail", fmt.Sprintf(`[...document.querySelectorAll("#detail .deps")].some((e) =>
			e.textContent === "Builds on #%s Lay the ground" && e.getBoundingClientRect().width > 0)`, base.ID))
		shot("buildon-detail-" + size.name)
		if size.name == "wide" {
			// Edited in place: Build on among the controls under the title.
			b.waitJS("the inline Build on", fmt.Sprintf(`document.querySelector("#d-meta-edit .meta-buildon")?.value === %q`, base.ID))
			if _, err := chromedp.Run(b.ctx, chromedp.Evaluate[bool](`(() => {
				const s = document.querySelector("#d-meta-edit .meta-buildon");
				s.value = "";
				return s.dispatchEvent(new Event("change"));
			})()`)); err != nil {
				b.fail("build on nothing", err)
			}
			waitFor(t, nil, "builds_on cleared", func() bool {
				td.BuildsOn = "" // omitted when empty
				api.must("GET", "/api/todos/"+id, nil, http.StatusOK, &td)
				return td.BuildsOn == ""
			})
			b.waitJS("no Builds on line", `![...document.querySelectorAll("#detail .deps")].some((e) => e.textContent.startsWith("Builds on"))`)
		}
		b.until("close the task", `document.querySelector("#detail").hidden`, chromedp.KeyEvent(kb.Escape))
	}
}

// Write a project brief: an idea, Claude's interview (one question, answered
// with its suggestion), the brief, a new repository from a URL picked with
// "Use for the brief", and Launch, which adds the project, commits BRIEF.md
// and CLAUDE.md to it and opens the goal it started.
func TestBrowserPlanProject(t *testing.T) {
	chrome := needChrome(t)
	h := startRunnerHub(t)
	// An empty repository on the same origin for the planned project.
	plan := filepath.Join(filepath.Dir(h.origin), "plan.git")
	run(t, "", h.gitEnv, "git", "init", "-q", "--bare", "-b", "main", plan)
	run(t, plan, h.gitEnv, "git", "config", "http.receivepack", "true")
	var app struct {
		RemoteURL string `json:"remote_url"`
	}
	h.api.must("GET", "/api/projects/"+h.project.ID, nil, http.StatusOK, &app)
	remote := strings.TrimSuffix(app.RemoteURL, "app.git") + "plan.git"
	b := newBrowser(t, chrome)
	b.signIn(h)

	// Enter in the ask sheet (enterSubmits): in a question of many lines a
	// plain Enter adds a line and Ctrl+Enter answers; in a one-line question
	// Shift+Enter adds nothing and Enter answers.
	askOpen := `document.querySelector("#ask-sheet").open && document.activeElement?.id === "ask-input"`
	b.run("ask for a note", `import("/app/dialogs.js").then((m) => { window.e2eAsk = undefined; m.ask({ title: "A note to test Enter", input: true }).then((a) => { window.e2eAsk = a; }); }); true`)
	b.waitJS("the question, its field focused", askOpen)
	b.do("type, then Enter", chromedp.KeyEvent("a"), chromedp.KeyEvent(kb.Enter))
	b.waitJS("a line added, not answered", `document.querySelector("#ask-input").value === "a\n" && document.querySelector("#ask-sheet").open && window.e2eAsk === undefined`)
	b.do("Ctrl+Enter", chromedp.KeyEvent(kb.Enter, chromedp.KeyModifiers(chromedp.ModifierCtrl)))
	b.waitJS("answered", `!document.querySelector("#ask-sheet").open && window.e2eAsk === "a"`)
	b.run("ask for a name", `import("/app/dialogs.js").then((m) => { window.e2eAsk = undefined; m.ask({ title: "A name to test Enter", input: true, line: true }).then((a) => { window.e2eAsk = a; }); }); true`)
	b.waitJS("the one-line question, its field focused", askOpen)
	b.do("type, then Shift+Enter", chromedp.KeyEvent("b"), chromedp.KeyEvent(kb.Enter, chromedp.KeyModifiers(chromedp.ModifierShift)))
	time.Sleep(300 * time.Millisecond)
	b.waitJS("no line added, not answered", `document.querySelector("#ask-input").value === "b" && document.querySelector("#ask-sheet").open && window.e2eAsk === undefined`)
	b.do("Enter", chromedp.KeyEvent(kb.Enter))
	b.waitJS("answered", `!document.querySelector("#ask-sheet").open && window.e2eAsk === "b"`)

	b.until("open Add project", `document.querySelector("#new-project-sheet").open`, chromedp.Click(chromedp.ID("side-new-project")))
	b.until("choose Write a project brief", `!document.querySelector("#plan-home").hidden`, chromedp.Click(chromedp.CSS(`#new-project-nav [data-rail=plan]`)))
	b.until("start a plan", `!document.querySelector("#plan-work").hidden`, chromedp.Click(chromedp.ID("plan-new")))
	b.do("describe the idea",
		chromedp.SendKeys(chromedp.ID("plan-idea"), "A recipe box for my family"),
		chromedp.SendKeys(chromedp.ID("plan-name"), "recipes"))
	b.waitJS("Next ready, the name focused", `!document.querySelector("#plan-next").disabled && document.activeElement?.id === "plan-name"`)
	// Enter in the one-line name goes on, on a touch screen's keyboard too.
	b.run("a coarse pointer", `window.e2eMatchMedia = window.matchMedia; window.matchMedia = (q) => q === "(pointer: coarse)" ? { matches: true, media: q, addEventListener() {}, removeEventListener() {} } : window.e2eMatchMedia.call(window, q); true`)
	b.do("Enter in the name", chromedp.KeyEvent(kb.Enter))
	b.run("a fine pointer again", `window.matchMedia = window.e2eMatchMedia; true`)
	b.waitJS("the interview", `document.querySelector(".plan-q-card")`)
	b.waitJS("the question, flagged as not mentioned, with the brief beside it", `document.querySelector(".plan-q-card.is-missing") &&
		document.querySelector("#plan-live h1")?.textContent === "Fake plan" && document.querySelector("#plan-live .plan-open-mark") &&
		document.querySelector(".plan-st.is-current")?.textContent.includes("Interview") &&
		document.querySelector(".plan-topic.is-done")?.textContent.includes("Users")`)
	b.clickIn(".plan-q-card .plan-chip", "Single user", "span")
	b.waitJS("the suggestion picked", `document.querySelector(".plan-q-card .plan-chip[aria-pressed=true]")?.textContent.includes("Single user")`)
	b.until("send the answer", `document.querySelector("#plan-talk .plan-qa-a")?.textContent === "Single user"`,
		chromedp.Click(chromedp.CSS(`.plan-compose .btn.primary:not(:disabled)`)))
	b.until("review the brief", `document.querySelector("#plan-verdict.is-ready")`, chromedp.Click(chromedp.CSS(`#plan-next:not(:disabled)`)))
	b.waitJS("the brief to edit", `document.querySelector("#plan-brief").value.includes("Single user.")`)
	b.until("choose the repository", `document.querySelector(".plan-source")`, chromedp.Click(chromedp.CSS(`#plan-next:not(:disabled)`)))
	b.clickIn(".plan-source", "From URL", ".plan-source-name")
	b.waitJS("the URL source, for the plan", `document.querySelector("#new-project-nav [data-rail=url]").getAttribute("aria-current") === "true" &&
		!document.querySelector("#new-project-plan-note").hidden && document.querySelector("#new-project").name.value === "recipes"`)
	b.do("paste the remote", chromedp.SendKeys(chromedp.CSS(`#new-project input[name=remote_url]`), remote))
	b.until("use it for the plan", `!document.querySelector('.plan-pane[data-step="launch"]').hidden && document.querySelector("#plan-summary")?.textContent.includes("plan.git")`,
		chromedp.Click(chromedp.CSS(`#new-project-go:not(:disabled)`)))
	b.waitJS("the launch summary", `document.querySelector("#plan-summary").textContent.includes("Build the first version of recipes") &&
		document.querySelector("#plan-launch-claude").textContent.includes("Go.")`)
	b.until("launch", `!document.querySelector("#new-project-sheet").open || document.querySelector(".np-step.is-run, .np-step.is-ok")`,
		chromedp.Click(chromedp.CSS(`#plan-next:not(:disabled)`)))
	b.waitJS("the goal it started, open", `!document.querySelector("#new-project-sheet").open && document.querySelector("#project-name")?.textContent === "recipes" &&
		!document.querySelector("#goal-detail").hidden && document.querySelector("#goal-detail").textContent.includes("Build the first version of recipes")`)

	if got := run(t, plan, h.gitEnv, "git", "show", "main:BRIEF.md"); !strings.Contains(got, "Single user.") {
		t.Errorf("BRIEF.md on main: %q", got)
	}
	if got := run(t, plan, h.gitEnv, "git", "show", "main:CLAUDE.md"); !strings.Contains(got, "# recipes: rules for Claude") {
		t.Errorf("CLAUDE.md on main: %q", got)
	}
	var drafts []json.RawMessage
	h.api.must("GET", "/api/plans", nil, http.StatusOK, &drafts)
	if len(drafts) != 0 {
		t.Errorf("drafts after launching: %s", drafts)
	}
}

// The Shell view's header says where the shell runs: with one runner of
// the user's, its name as text (no menu of one) and the shell's folder,
// shortened. With a second runner it is a menu: picking the other opens a
// shell there and leaves the first running, and the next visit opens on
// the runner picked. Also on a phone's screen.
func TestBrowserShellHeader(t *testing.T) {
	endToEnd(t)
	chrome := needChrome(t)
	h := startRunnerHub(t)
	b := newBrowser(t, chrome)
	b.signIn(h)
	openShell := func() {
		b.until("open Code", `document.querySelector("#view-run.active, #view-files.active")`, chromedp.Click(chromedp.CSS(`.nav [data-view=code]`)))
		b.until("open the Shell view", `document.querySelector("#view-run.active")`, chromedp.Click(chromedp.CSS(`.view.active .page-tabs [data-tab=run]`)))
	}

	openShell()
	// The folder is the runner's own path: C:\…\app on Windows.
	b.waitJS("the shell's header", `!document.querySelector("#shell-head").hidden && document.querySelector("#shell-runner-name").textContent === "laptop" && document.querySelector("#shell-dir").textContent.endsWith(`+fmt.Sprintf("%q", string(filepath.Separator)+"app")+`)`)
	b.waitJS("no menu of one runner", `document.querySelector("#shell-runner-wrap").hidden`)
	b.waitJS("the terminal below it", `!document.querySelector("#term-wrap").hidden && !!document.querySelector("#term .xterm")`)

	// A second runner of the user's: the runner is a menu of both.
	dir := procsTempDir(t)
	var code struct{ Code string }
	h.api.must("POST", "/api/runners/codes", map[string]any{}, http.StatusOK, &code)
	desk := startDash(t, h.dash, h.runnerEnv, "runner", "-data", filepath.Join(dir, "data"), "-projects", filepath.Join(dir, "projects"),
		"-name", "desk", "-env", filepath.Join(dir, "none.env"), "--server", h.base, "--code", code.Code)
	deskID := ""
	waitFor(t, desk, "the second runner to come online", func() bool {
		var rs struct {
			Runners []struct {
				ID, Name string
				Online   bool
			}
		}
		h.api.must("GET", "/api/runners", nil, http.StatusOK, &rs)
		for _, r := range rs.Runners {
			if r.Name == "desk" && r.Online {
				deskID = r.ID
			}
		}
		return deskID != ""
	})
	b.waitJS("the runner menu", `!document.querySelector("#shell-runner-wrap").hidden && [...document.querySelector("#shell-runner").options].map((o) => o.textContent).join() === "desk,laptop" && document.querySelector("#shell-runner").value === `+fmt.Sprintf("%q", h.runnerID))

	// Pick desk: a shell opens there; laptop's keeps running.
	pick := fmt.Sprintf(`(() => { const s = document.querySelector("#shell-runner"); s.value = %q; return s.dispatchEvent(new Event("change")); })()`, deskID)
	if _, err := chromedp.Run(b.ctx, chromedp.Evaluate[bool](pick)); err != nil {
		b.fail("pick desk", err)
	}
	b.waitJS("a shell on desk", `document.querySelector("#shell-runner").value === `+fmt.Sprintf("%q", deskID)+` && document.querySelector("#shell-dir").title.startsWith(`+fmt.Sprintf("%q", dir)+`)`)
	running := func(runner string) string {
		return fmt.Sprintf(`fetch("/api/projects/%s/processes").then((r) => r.json()).then((l) => l.some((p) => p.kind === "pty" && p.running && p.runner === %q))`, h.project.ID, runner)
	}
	b.waitJS("laptop's shell still running", running("laptop"))
	b.waitJS("desk's shell running", running("desk"))

	// The next visit opens on desk, also on a phone.
	b.do("a phone's screen", chromedp.EmulateViewport(390, 844, chromedp.EmulatePortrait, chromedp.EmulateMobile, chromedp.EmulateTouch))
	b.do("reload", chromedp.Reload())
	b.waitJS("the board", `document.querySelector("#project-name")?.textContent === "app"`)
	openShell()
	b.waitJS("desk's shell again", `document.querySelector("#shell-runner").value === `+fmt.Sprintf("%q", deskID)+` && document.querySelector("#shell-dir").title.startsWith(`+fmt.Sprintf("%q", dir)+`)`)
	b.waitJS("the header fits the phone", `document.querySelector("#shell-head").getBoundingClientRect().right <= 390`)

	// A finger dragged down the terminal scrolls back in its output.
	b.waitJS("the shell's prompt", `[...document.querySelectorAll("#term .xterm-rows > div")].some((r) => r.textContent.trim() !== "")`)
	b.run("fill the terminal", `import("/app/terminal.js").then(({ term }) => term.write("filler\r\n".repeat(200), () => { window.shellTerm = term; })); true`)
	b.waitJS("output to scroll back in", `window.shellTerm?.buffer.active.viewportY > 100`)
	b.run("drag a finger down the terminal", `const target = document.querySelector("#term .xterm-screen"), before = shellTerm.buffer.active.viewportY;
		const touch = (type, y) => target.dispatchEvent(new TouchEvent(type, { bubbles: true, cancelable: true,
			touches: type === "touchend" ? [] : [new Touch({ identifier: 1, target, clientX: 100, clientY: y })] }));
		touch("touchstart", 200);
		for (let y = 210; y <= 400; y += 10) touch("touchmove", y);
		touch("touchend");
		shellTerm.buffer.active.viewportY < before - 5`)
}
