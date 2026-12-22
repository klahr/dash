package main

import (
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/chromedp/chromedp"
)

// A task and a goal of another project that were under way when the page
// loaded: their first change is announced, by a toast and a notification
// with the tag the hub's push has. With push on, the page shows only what
// the hub doesn't push: a project of the runner's own. The runner's copy of the
// hub's project, whose events reach the page too, is never announced.
func TestBrowserNotifiesElsewhere(t *testing.T) {
	endToEnd(t)
	chrome := needChrome(t)
	h := startRunnerHub(t)
	api, pid := h.api, h.project.ID
	const peer = "/peer/laptop"
	var open, own struct{ ID string }
	api.must("POST", peer+"/api/projects", map[string]any{"name": "open"}, http.StatusCreated, &open)
	api.must("POST", peer+"/api/projects", map[string]any{"name": "own"}, http.StatusCreated, &own)

	// ask starts a task that runs until answer answers its question.
	ask := func(prefix, project string) string {
		t.Helper()
		var td struct{ ID string }
		api.must("POST", prefix+"/api/projects/"+project+"/todos", map[string]any{"title": "Task elsewhere", "prompt": "ask a question first", "enqueue": true}, http.StatusCreated, &td)
		return td.ID
	}
	request := func(prefix, task string) string {
		t.Helper()
		for deadline := time.Now().Add(slow(time.Minute)); ; time.Sleep(100 * time.Millisecond) {
			var ps []struct {
				ID     string
				TodoID string `json:"todo_id"`
			}
			api.must("GET", prefix+"/api/permissions", nil, http.StatusOK, &ps)
			for _, p := range ps {
				if p.TodoID == task {
					return p.ID
				}
			}
			if time.Now().After(deadline) {
				t.Fatalf("task %s asked nothing", task)
			}
		}
	}
	answer := func(prefix, task string) {
		t.Helper()
		api.must("POST", prefix+"/api/permissions/"+request(prefix, task), map[string]any{"decision": "allow",
			"answers": map[string]string{"Which database should the app use?": "SQLite", "Which tests should I add?": "Unit"}}, http.StatusNoContent, nil)
		waitStatus(t, api, prefix+"/api/todos/"+task, "review", nil)
	}

	task := ask("", pid)
	request("", task)
	var goal struct{ ID string }
	api.must("POST", "/api/goals", map[string]any{"project": pid, "title": "Goal elsewhere", "description": "Export.\nAsk first: Which format?", "mode": "ask"}, http.StatusCreated, &goal)
	for deadline := time.Now().Add(slow(time.Minute)); ; time.Sleep(100 * time.Millisecond) {
		var g struct{ Status string }
		api.must("GET", "/api/goals/"+goal.ID, nil, http.StatusOK, &g)
		if g.Status == "waiting_for_you" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the goal is %s", g.Status)
		}
	}

	b := newBrowser(t, chrome)
	b.signIn(h)
	b.do("open the other project", chromedp.Navigate(h.base+"/p/"+open.ID))
	b.waitJS("the other project open", `document.querySelector("#project-name")?.textContent === "open"`)
	// The page in the background, its notifications and toasts recorded.
	b.run("record notifications", `
		localStorage.setItem("dash.notify", "1");
		window.e2eNotes = []; window.e2eToasts = [];
		window.Notification = class { static permission = "granted"; constructor(head, o) { window.e2eNotes.push(o.tag + " " + head); } close() {} };
		document.hasFocus = () => false;
		new MutationObserver((ms) => { for (const m of ms) for (const n of m.addedNodes) window.e2eToasts.push(n.textContent); }).observe(document.querySelector("#toasts"), { childList: true });
		import("/app/state.js").then((m) => { window.e2eState = m.state; }); true`)
	b.waitJS("the page's state, its computers connected", `window.e2eState && window.e2eState.projects.length === 3 && !window.e2eState.pushOn`)
	note := func(tag, head string) string {
		return fmt.Sprintf(`window.e2eNotes.filter((n) => n.startsWith(%q)).length === 1`, tag+" "+head)
	}
	toasted := func(head, title string) string {
		return fmt.Sprintf(`window.e2eToasts.some((x) => x.includes(%q) && x.includes(%q))`, head, title)
	}

	answer("", task)
	b.waitJS("the task's first change: a toast", toasted("Ready for review", "Task elsewhere"))
	b.waitJS("and a notification", note("dash-"+task, "Ready for review"))
	api.must("POST", "/api/goals/"+goal.ID+"/stop", nil, http.StatusOK, nil)
	b.waitJS("the goal's first change: a toast", toasted("Goal done", "Goal elsewhere"))
	b.waitJS("and a notification", note("dash-goal-"+goal.ID, "Goal done"))

	// The all-projects board, which has every project's tasks but not their goals.
	var second struct{ ID string }
	api.must("POST", "/api/goals", map[string]any{"project": pid, "title": "Goal on all", "description": "Export.\nAsk first: Which format?", "mode": "ask"}, http.StatusCreated, &second)
	b.waitJS("the second goal waits: a toast", toasted("Goal waits for you", "Goal on all"))
	b.run("open All projects", `import("/app/projects.js").then((m) => m.selectAll()); true`)
	b.waitJS("the all-projects board", `window.e2eState.all`)
	api.must("POST", "/api/goals/"+second.ID+"/stop", nil, http.StatusOK, nil)
	b.waitJS("a goal's change there: a toast", toasted("Goal done", "Goal on all"))
	b.waitJS("and a notification", note("dash-goal-"+second.ID, "Goal done"))
	b.run("back to the other project", fmt.Sprintf(`import("/app/projects.js").then((m) => m.selectProject(window.e2eState.projects.find((p) => p.id === %q))); true`, open.ID))
	b.waitJS("the other project open again", `!window.e2eState.all`)

	// Push on: the hub pushes its own project's events, the page only the rest.
	b.run("push on", `window.e2eState.pushOn = true; window.e2eNotes = []; window.e2eToasts = []; true`)
	pushed := ask("", pid)
	b.waitJS("the question's toast", `window.e2eToasts.length > 0`)
	answer("", pushed)
	b.waitJS("the review's toast", toasted("Ready for review", "Task elsewhere"))
	local := ask(peer, own.ID)
	localReq := request(peer, local)
	b.waitJS("the runner's own project: its question", note("dash-perm-"+localReq, ""))
	answer(peer, local)
	b.waitJS("and its review", note("dash-"+local, "Ready for review"))
	b.waitJS("no others: the hub pushed those of its project, which the runner has a copy of", fmt.Sprintf(
		`window.e2eNotes.every((n) => n.startsWith("dash-perm-%s ") || n.startsWith("dash-%s "))`, localReq, local))
	b.waitJS("one toast for each", `window.e2eToasts.filter((x) => x.includes("Ready for review")).length === 2`)
}
