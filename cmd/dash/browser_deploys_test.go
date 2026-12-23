package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"

	"github.com/klahr/dash/internal/model"
)

// putReleaseBuild saves the build of a release tag of project pid in the
// running hub's database, as its CI watcher does when it follows one on
// GitHub (these tests have no GitHub).
func (h *runnerHub) putReleaseBuild(t *testing.T, pid, tag, sha, state string, runs ...model.CIRun) {
	t.Helper()
	if runs == nil {
		runs = []model.CIRun{}
	}
	now := time.Now()
	data, err := json.Marshal(model.ReleaseBuild{Tag: tag, SHA: sha, State: state, Runs: runs, Pushed: now, Updated: now})
	if err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", "file:"+filepath.Join(h.hubData, "dash.db")+"?_pragma=busy_timeout(10000)")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`INSERT INTO release_builds (project_id, tag, state, pushed, data) VALUES (?, ?, ?, ?, ?)
		ON CONFLICT (project_id, tag) DO UPDATE SET state = excluded.state, pushed = excluded.pushed, data = excluded.data`,
		pid, tag, state, now.UnixMilli(), string(data)); err != nil {
		t.Fatal(err)
	}
}

// A project's environments in its pane on Releases (History's Releases →
// opens it at Deploys and rollback), against a real hub and runner: Deploy…
// on an environment's card runs its script on the runner and goes live; the
// deploy opens in a pane over the project's with its log, and Esc closes it.
// Deploy… is the one place to deploy: it lists what the environment's
// source allows (here main: the default branch's commits, newest first and
// chosen), with their release tags; a tag made with POST /tags (which only
// tags) shows up there. A release whose build runs deploys once it passes,
// with no question; one whose build failed only an admin may deploy, as
// Deploy anyway. Once a newer commit is live, the card offers Roll back to
// the one before, which deploys it again after asking; its pane shows how
// its checks went. History's Tag release… opens New release with the commit
// chosen: the one place to tag. On a phone's screen the panes cover the
// page and their close buttons read Back. Project settings → Deploy lists
// the environments to edit, with their checks and Source: with Promote from
// ▾ an environment, promoting is the next step, and Deploy… on that one.
// History → Deploys' old link opens the deploys.
//
// $DASH_TEST_SHOTS, if set, is a folder the page's screenshots are saved
// in (wide and narrow), for a person to look at.
func TestBrowserDeploys(t *testing.T) {
	endToEnd(t)
	chrome := needChrome(t)
	h := startRunnerHub(t)
	api, pid := h.api, h.project.ID
	api.must("PATCH", "/api/projects/"+pid, map[string]any{"environments": []map[string]any{
		{"name": "production", "deploy_command": "echo deploying $DASH_ENV at $DASH_COMMIT", "url": "https://example.com"},
		{"name": "staging", "deploy_command": "echo staging rollback=$DASH_ROLLBACK", "verify_command": `test -n "$DASH_COMMIT"`, "soak": 1},
	}}, http.StatusOK, nil)

	// Deploy ships release tags: tag what origin has.
	first := strings.TrimSpace(run(t, "", h.gitEnv, "git", "--git-dir", h.origin, "rev-parse", "main"))
	run(t, "", h.gitEnv, "git", "--git-dir", h.origin, "tag", "1.0.0", first)

	b := newBrowser(t, chrome)
	b.signIn(h)
	shot := func(name string) {
		dir := os.Getenv("DASH_TEST_SHOTS")
		if dir == "" {
			return
		}
		time.Sleep(time.Second) // panes and drawers done sliding
		ctx, cancel := context.WithTimeout(b.ctx, 10*time.Second)
		defer cancel()
		if png, err := chromedp.Run(ctx, chromedp.FullScreenshot(90)); err == nil {
			_ = os.WriteFile(filepath.Join(dir, name+".png"), png, 0o644)
		}
	}
	// closeDeploy closes the deploy's pane with its button, once the pane is
	// done sliding in: a click while it slides presses the button and lets go
	// beside it, which is no click.
	closeDeploy := func(what string) {
		t.Helper()
		b.waitJS(what+": the pane slid in", `!document.querySelector("#deploy-detail").getAnimations().length`)
		b.do(what, chromedp.Click(chromedp.ID("dd-close")))
		b.waitJS(what+": closed", `document.querySelector("#deploy-detail").hidden`)
	}

	b.until("open History", `document.querySelector("#view-history.active")`,
		chromedp.Click(chromedp.CSS(`.nav [data-view=history]`)))
	pipeline := `document.querySelector("#view-releases.active") && !document.querySelector("#release-detail").hidden && location.pathname === "/p/` + pid + `/releases/pipeline"`
	b.until("its Releases → opens the project", pipeline, chromedp.Click(chromedp.ID("history-releases")))
	open := func(id string) string { return `document.querySelector("#` + id + `").open` }
	b.waitJS("at Deploys and rollback, the only section open", open("rd-deploys")+` && document.querySelectorAll("#release-detail .rel-fold[open]").length === 1`)
	b.waitJS("what is live, a line per environment", `[...document.querySelectorAll("#rd-live-list li")].map((e) => e.textContent).join() === "productionnothing live yet,stagingnothing live yet"`)
	b.waitJS("a card per environment", `[...document.querySelectorAll("#env-cards .env-card .env-name")].map((e) => e.textContent).join() === "production,staging"`)
	b.waitJS("nothing deployed yet", `document.querySelector('#env-details [data-env="production"]').textContent.includes("Nothing deployed here yet")`)

	// Deploy production: it needs an admin's approval (the owner is the
	// org's only admin, so their own will do); approved, it runs on the
	// runner and goes live.
	b.waitJS("production needs an approval", `document.querySelector('#env-cards [data-env="production"]').textContent.includes("Deploys need approval from an admin")`)
	// openPicker opens env's Deploy… picker and waits until it shows ready.
	// The click opens the sheet at once, and its list comes when the
	// candidates do (slow on a loaded machine): it clicks only until the
	// sheet is open, since a second click lands on the open sheet's backdrop
	// and closes it again before its list shows.
	openPicker := func(what, env, ready string) {
		t.Helper()
		b.until(what, `document.querySelector("dialog.sheet[open] .tag-pick")`,
			chromedp.Click(chromedp.CSS(`#env-cards [data-env="`+env+`"] .env-deploy`)))
		b.waitJS(what+": its list", ready)
	}
	// pickTag deploys tag to env with Deploy's picker; the newest commit,
	// which tag names, is the one chosen.
	chosen := `document.querySelector('dialog.sheet[open] .tag-pick input[name=pick]:checked')?.closest(".tag-pick-row")`
	pickTag := func(env, tag string) {
		t.Helper()
		openPicker("open "+env+"'s Deploy", env, `document.querySelector("dialog.sheet[open] .tag-pick input[name=pick]")`)
		b.waitJS(tag+" the newest, chosen", chosen+`?.dataset.tag === "`+tag+`" && `+chosen+` === document.querySelector("dialog.sheet[open] .tag-pick-row")`)
		b.until("deploy "+tag+" to "+env, `!document.querySelector("dialog.sheet[open] .tag-pick")`,
			chromedp.Click(chromedp.CSS(`dialog.sheet[open] footer button[value=ok]`)))
	}
	pickTag("production", "1.0.0")
	b.waitJS("no Promote on the cards", `!document.querySelector("#env-cards").textContent.includes("Promote to")`)
	b.waitJS("approve on the card", `document.querySelector('#env-cards [data-env="production"] .env-awaiting button.primary')`)
	b.waitJS("it awaits approval in the list", `document.querySelector("#deploy-list li .status.d-awaiting_approval")`)
	shot("deploys-approval-wide")
	// Named by its commit: the deploy gets its tag when the runner starts it.
	b.until("ask to approve it", `document.querySelector("#ask-sheet").open && /^Approve the deploy of (1\.0\.0|[0-9a-f]{7}).* to production\?$/.test(document.querySelector("#ask-title").textContent)`,
		chromedp.Click(chromedp.CSS(`#env-cards [data-env="production"] .env-awaiting button.primary`)))
	b.until("approve it", `!document.querySelector("#ask-sheet").open`, chromedp.Click(chromedp.ID("ask-ok")))
	b.waitJS("the deploy live in the list", `document.querySelector("#deploy-list li .status.d-live")`)
	b.waitJS("the card shows it live", `document.querySelector('#env-details [data-env="production"] .env-live .status.d-live')`)
	shot("deploys-wide")

	// Its pane: over the project's pane, beside the list of projects, with the log.
	b.until("open the deploy", `!document.querySelector("#deploy-detail").hidden`,
		chromedp.Click(chromedp.CSS(`#deploy-list li .deploy-open`)))
	b.waitJS("its title and log", `document.querySelector("#dd-title").textContent === "Deploy to production" && document.querySelector("#dd-log").textContent.includes("deploying production at ")`)
	b.waitJS("its phases", `[...document.querySelectorAll("#dd-phases .deploy-phase-name")].map((e) => e.textContent).join() === "Awaiting approval,Queued,Deploying,Verifying,Live" || [...document.querySelectorAll("#dd-phases .deploy-phase-name")].map((e) => e.textContent).join() === "Awaiting approval,Queued,Deploying,Live"`)
	b.waitJS("over the project's pane, the projects beside it", `(() => { const d = document.querySelector("#deploy-detail").getBoundingClientRect(), p = document.querySelector("#release-detail").getBoundingClientRect();
		return Math.abs(d.left - p.left) < 1 && document.querySelector("#releases-list").getBoundingClientRect().right <= d.left + 1 && document.querySelector("#dd-close").getAttribute("aria-label") === "Close"; })()`)
	b.waitJS("the address names it", `location.pathname === "/p/`+pid+`/deploys/" + document.querySelector("#deploy-list li.selected").dataset.id`)
	b.waitJS("who approved it", `document.querySelector("#dd-facts").textContent.includes("Approved by")`)
	shot("deploy-pane-wide")
	if _, err := chromedp.Run(b.ctx, chromedp.Evaluate[bool](`document.activeElement?.blur(), true`)); err != nil {
		t.Fatal(err)
	}
	b.do("press Esc", chromedp.KeyEvent(kb.Escape))
	b.waitJS("the pane closed, the project's pane again", `document.querySelector("#deploy-detail").hidden && !document.querySelector("#deploy-list li.selected") && `+pipeline)

	// Staging, checked by its verify command and a soak; then a newer
	// commit, and Roll back to the first.
	// The picker's Deploy is clicked only until the picker closes (each
	// click queues one), never until it is live: checks and a soak take
	// longer than until waits between clicks.
	stagingDeploys := `[...document.querySelectorAll("#deploy-list li .deploy-env")].filter((e) => e.textContent === "staging").length`
	stagingLiveAt := func(tag, commit string) string {
		return `document.querySelector('#env-details [data-env="staging"] .env-live .status.d-live') && document.querySelector('#env-details [data-env="staging"] .env-live code')?.textContent === "` + tag + ` (` + commit[:7] + `)"`
	}
	stagingIdle := `!document.querySelector('#env-cards [data-env="staging"].busy')`
	pickTag("staging", "1.0.0")
	b.waitJS("staging deployed once", stagingDeploys+` === 1`)
	b.waitJS("staging live at the first", stagingLiveAt("1.0.0", first)+` && `+stagingIdle)
	next := strings.TrimSpace(run(t, "", h.gitEnv, "git", "--git-dir", h.origin, "commit-tree", "main^{tree}", "-p", "main", "-m", "second"))
	run(t, "", h.gitEnv, "git", "--git-dir", h.origin, "update-ref", "refs/heads/main", next)
	run(t, "", h.gitEnv, "git", "--git-dir", h.origin, "tag", "1.1.0", next)
	pickTag("staging", "1.1.0")
	b.waitJS("staging deployed twice", stagingDeploys+` === 2`)
	b.waitJS("staging live at the next", stagingLiveAt("1.1.0", next)+` && `+stagingIdle)
	b.waitJS("Roll back to the first", `document.querySelector('#env-cards [data-env="staging"] .env-rollback button')?.textContent.includes("Roll back to `+first[:7]+`")`)
	shot("deploys-rollback-wide")
	b.until("ask to roll back", `document.querySelector("#ask-sheet").open`, chromedp.Click(chromedp.CSS(`#env-cards [data-env="staging"] .env-rollback button`)))
	b.until("roll back", `!document.querySelector("#ask-sheet").open`, chromedp.Click(chromedp.ID("ask-ok")))
	b.waitJS("rolled back", stagingDeploys+` === 3 && document.querySelector("#deploy-list .status.d-rolled_back") && `+stagingLiveAt("1.0.0", first))
	b.until("open Environment details", open("rd-envs"), chromedp.Click(chromedp.CSS(`#rd-envs > summary`)))
	b.until("open the rollback", `document.querySelector("#dd-title").textContent === "Rollback to staging" && !document.querySelector("#dd-checks-wrap").hidden`,
		chromedp.Click(chromedp.CSS(`#env-details [data-env="staging"] .env-live`)))
	b.waitJS("its checks", `[...document.querySelectorAll("#dd-checks .deploy-check")].map((e) => e.textContent).join() === "PassedVerify command,PassedSoak"`)
	b.waitJS("its log says it rolled back", `document.querySelector("#dd-log").textContent.includes("staging rollback=1")`)
	b.waitJS("no rollback to the commit just rolled back", `!document.querySelector("#dd-actions").textContent.includes("Roll back") && !document.querySelector('#env-cards [data-env="staging"] .env-rollback')`)
	shot("deploy-rollback-pane-wide")
	closeDeploy("close the pane")
	// History → Commits: the commit is marked live in both, and its pane lists
	// its deploys, each opening over the project's pane.
	b.until("History → Commits", `document.querySelector("#view-history.active")`,
		chromedp.Click(chromedp.CSS(`.nav [data-view=history]`)))
	b.waitJS("live in both", `[...document.querySelectorAll('#graph li[data-hash="`+first+`"] .graph-ref.env')].map((e) => e.textContent).join() === "Live in production,Live in staging"`)
	b.until("open the commit", `document.querySelector("#cd-facts .commit-deploys")`,
		chromedp.Click(chromedp.CSS(`#graph li[data-hash="`+first+`"] .graph-commit`)))
	b.waitJS("its deploys", `document.querySelectorAll("#cd-facts .commit-deploys button").length === 3`)
	b.until("open one over the project's pane", `document.querySelector("#view-releases.active") && !document.querySelector("#release-detail").hidden && !document.querySelector("#deploy-detail").hidden && location.pathname.includes("/deploys/") && `+open("rd-deploys"),
		chromedp.Click(chromedp.CSS(`#cd-facts .commit-deploys button`)))
	b.waitJS("no Deploy again on its pane: Deploy… on the card does it", `!document.querySelector('#dd-actions [data-act="again"]') && document.querySelector('#dd-actions [data-act="link"]')`)
	closeDeploy("close the pane")

	// History's Tag release… opens New release, with the
	// commit chosen; History has no Deploy to….
	b.until("History → Commits again", `document.querySelector("#view-history.active")`,
		chromedp.Click(chromedp.CSS(`.nav [data-view=history]`)))
	// The commit's pane may still be open from before: a click would close it.
	b.run("open the commit again", `(() => { if (document.querySelector("#commit-detail").hidden) document.querySelector('#graph li[data-hash="`+first+`"] .graph-commit').click(); return true; })()`)
	b.waitJS("its pane, with Tag release…", `!document.querySelector("#commit-detail").hidden && [...document.querySelectorAll("#cd-actions button")].some((e) => e.textContent === "Tag release…")`)
	b.waitJS("no Deploy to…", `![...document.querySelectorAll("#cd-actions button")].some((e) => e.textContent.startsWith("Deploy"))`)
	b.run("Tag release…", `[...document.querySelectorAll("#cd-actions button")].find((e) => e.textContent === "Tag release…").click(); true`)
	b.waitJS("New release open, on the commit", pipeline+` && `+open("rd-release")+` && document.querySelector("#rr-commit").textContent.includes("`+first[:7]+`") && document.querySelector("#rr-commit .rr-tip") && !document.querySelector("#rr-body").hidden`)
	b.waitJS("the changes waiting are the branch's, not the commit's", `document.querySelector("#rd-changes-head").textContent === "No changes waiting"`)
	b.waitJS("no release sheet", `!document.querySelector("#release-sheet")`)
	shot("tag-release-commit-wide")
	b.until("back to the tip", `!document.querySelector("#rr-commit .rr-tip") && !document.querySelector("#rr-body").hidden`,
		chromedp.Click(chromedp.CSS(`#rr-commit .rr-tip`)))
	// A merge meanwhile (one more unreleased commit in GET /api/releases)
	// keeps the version and Pre-release picked, and says the branch changed.
	b.run("answer GET /api/releases with more commits", `(() => {
		const real = window.fetch;
		window.moreCommits = 0;
		window.fetch = async (u, o) => {
			const res = await real(u, o);
			if (!String(u).endsWith("/api/releases")) return res;
			const out = await res.json();
			for (const p of out.projects) p.unreleased = { ...p.unreleased, commits: 100 + window.moreCommits };
			return new Response(JSON.stringify(out), { status: 200, headers: { "Content-Type": "application/json" } });
		};
		return true;
	})()`)
	merge := func(what string) {
		t.Helper()
		b.run(what, `window.moreCommits++; window.formWas = document.querySelector("#rr-fields fieldset"); true`)
		api.must("PATCH", "/api/projects/"+pid, map[string]any{"name": "app"}, http.StatusOK, nil) // its event has the page read the list again
	}
	reread := `document.querySelector("#rr-fields fieldset") && document.querySelector("#rr-fields fieldset") !== window.formWas && !document.querySelector("#rr-body").hidden`
	merge("a merge, nothing picked")
	b.waitJS("the form is read again", reread)
	b.run("pick the last version", `(() => { const r = [...document.querySelectorAll("#rr-fields input[name=version]")].filter((e) => e.value !== "custom").at(-1); r.click(); window.picked = r.value; return true; })()`)
	merge("a merge, a version picked")
	b.waitJS("the form says so, and keeps it", `document.querySelector("#rr-commit").textContent.includes("has changed since") && document.querySelector("#rr-fields fieldset") === window.formWas && document.querySelector("#rr-fields input[name=version]:checked").value === window.picked && document.querySelector("#rr-ok").textContent.includes(window.picked)`)
	shot("tag-release-outdated-wide")
	b.run("start again", `document.querySelector("#rr-commit .rr-tip").click(); true`)
	b.waitJS("the first version again", reread+` && !document.querySelector("#rr-commit .rr-tip") && document.querySelector("#rr-fields input[name=version]").checked`)
	b.run("tick Pre-release", `document.querySelector("#rr-fields input[name=pre]").click(); true`)
	merge("a merge, Pre-release ticked")
	b.waitJS("Pre-release stays", `document.querySelector("#rr-commit").textContent.includes("has changed since") && document.querySelector("#rr-fields input[name=pre]").checked`)
	b.run("untick it", `document.querySelector("#rr-fields input[name=pre]").click(); true`)
	merge("a merge, nothing picked again")
	b.waitJS("the form is read again, on the tip", reread+` && !document.querySelector("#rr-commit .rr-tip")`)
	b.waitJS("no Deploy… under Builds", `!document.querySelector("#rd-build .run-deploy")`)

	// Deploy's picker shows each tag's release build, kept up to date while
	// one builds, with a link to its runs. A tag whose build failed is an
	// admin's only (the owner is one): its button reads Deploy anyway, and
	// nothing deploys unless they press it. One whose build still runs waits
	// for it, with no question; an admin may tick Deploy anyway instead.
	b.run("open Deploys and rollback", `(() => { const d = document.querySelector("#rd-deploys"); if (!d.open) d.querySelector("summary").click(); return true; })()`)
	h.putReleaseBuild(t, pid, "1.1.0", next, "building")
	build := func(tag string) string {
		return `document.querySelector('dialog.sheet[open] .tag-pick-row[data-tag="` + tag + `"] .tag-build')`
	}
	openPicker("open staging's Deploy with the builds", "staging", build("1.1.0"))
	b.waitJS("1.1.0 building, 1.0.0 without a build", build("1.1.0")+`.dataset.build === "building" && `+build("1.0.0")+`.dataset.build === "unknown"`)
	shot("deploy-builds-wide")
	h.putReleaseBuild(t, pid, "1.1.0", next, "failed", model.CIRun{ID: 9, Workflow: "Release", Status: "completed", Conclusion: "failure",
		SHA: next, Branch: "1.1.0", URL: "https://example.com/runs/9"})
	b.waitJS("it turns failed while the picker is open, linked to its run", build("1.1.0")+`?.dataset.build === "failed" && `+build("1.1.0")+`.href === "https://example.com/runs/9"`)
	okButton := `document.querySelector("dialog.sheet[open] footer button[value=ok]")`
	b.do("pick 1.1.0", chromedp.Click(chromedp.CSS(`dialog.sheet[open] .tag-pick-row[data-tag="1.1.0"] input`)))
	b.waitJS("only anyway, said so", okButton+`.textContent === "Deploy 1.1.0 anyway" && `+okButton+`.classList.contains("danger") && `+
		`document.querySelector('dialog.sheet[open] .tag-pick-row[data-tag="1.1.0"]').textContent.includes("release build failed")`)
	shot("deploy-build-failed-wide")
	b.until("don't deploy", `!document.querySelector("dialog.sheet[open] .tag-pick")`, chromedp.KeyEvent(kb.Escape))
	time.Sleep(500 * time.Millisecond)
	b.waitJS("nothing deployed", stagingDeploys+` === 3`)

	// Still building: the deploy waits for it, with no question, and shows
	// waiting for its build (on the card, the list and its pane, where an
	// admin may deploy it anyway) until it passes; cancelled, it never goes.
	// Its run's address isn't http(s), so its badge links nowhere (webURL).
	h.putReleaseBuild(t, pid, "1.1.0", next, "building", model.CIRun{ID: 9, Workflow: "Release", Status: "in_progress",
		SHA: next, Branch: "1.1.0", URL: "javascript:alert(1)"})
	openPicker("open staging's Deploy again", "staging", build("1.1.0"))
	b.waitJS("1.1.0 building, unlinked", build("1.1.0")+`.dataset.build === "building" && `+build("1.1.0")+`.tagName === "SPAN" && !`+build("1.1.0")+`.hasAttribute("href")`)
	b.do("pick 1.1.0 again", chromedp.Click(chromedp.CSS(`dialog.sheet[open] .tag-pick-row[data-tag="1.1.0"] input`)))
	b.waitJS("it says it waits; an admin may deploy anyway", okButton+`.textContent === "Deploy 1.1.0 once built" && `+
		`!document.querySelector("dialog.sheet[open] .tag-pick-now").hidden && !document.querySelector("dialog.sheet[open] .tag-pick-now input").checked`)
	shot("deploy-build-running-wide")
	b.until("deploy it again", `!document.querySelector("dialog.sheet[open] .tag-pick")`, chromedp.Click(chromedp.CSS(`dialog.sheet[open] footer button[value=ok]`)))
	b.waitJS("no question asked", `!document.querySelector("dialog.build-ask-sheet[open]")`)
	b.waitJS("it waits", stagingDeploys+` === 4 && document.querySelector("#deploy-list li .status.d-waiting_build")`)
	b.waitJS("the card says so, with Deploy anyway", `document.querySelector('#env-cards [data-env="staging"]').textContent.includes("deploys once its release build passes") && document.querySelector('#env-cards [data-env="staging"] [data-act="anyway"]')`)
	b.until("open it", `!document.querySelector("#deploy-detail").hidden && document.querySelector("#dd-meta .status.d-waiting_build")`,
		chromedp.Click(chromedp.CSS(`#deploy-list li .deploy-open`)))
	b.waitJS("its build on the pane, unlinked, and Deploy anyway", `document.querySelector("#dd-facts .tag-build")?.dataset.build === "building" && document.querySelector("#dd-facts .tag-build").tagName === "SPAN" && !document.querySelector('#dd-facts .tag-build[href], #dd-facts a[href^="javascript"]') && document.querySelector('#dd-actions [data-act="anyway"]')`)
	b.until("ask to cancel it", `document.querySelector("#ask-sheet").open`, chromedp.Click(chromedp.CSS(`#dd-actions [data-act=cancel]`)))
	b.until("cancel it", `!document.querySelector("#ask-sheet").open`, chromedp.Click(chromedp.ID("ask-ok")))
	b.waitJS("it no longer waits", `!document.querySelector("#deploy-list li .status.d-waiting_build")`)
	closeDeploy("close its pane")
	// The toasts this left (under the pointer, so held) would cover the list on the phone below.
	b.until("dismiss the toasts", `!document.querySelector(".toast")`, chromedp.Click(chromedp.CSS(`.toast .toast-close`)))

	// A commit after the newest tag: tagging it (POST /tags, the one way
	// to tag) only tags; then staging's picker lists it, newest, and
	// deploys it. The picker offers no release of its own.
	third := strings.TrimSpace(run(t, "", h.gitEnv, "git", "--git-dir", h.origin, "commit-tree", "main^{tree}", "-p", "main", "-m", "third"))
	run(t, "", h.gitEnv, "git", "--git-dir", h.origin, "update-ref", "refs/heads/main", third)
	var rel struct {
		Tag     string         `json:"tag"`
		Deploys []model.Deploy `json:"deploys"`
	}
	api.must("POST", "/api/projects/"+pid+"/tags", map[string]any{"bump": "patch"}, http.StatusCreated, &rel)
	if rel.Tag != "1.1.1" || len(rel.Deploys) != 0 {
		t.Fatalf("the tag: %+v", rel)
	}
	if got := strings.TrimSpace(run(t, "", h.gitEnv, "git", "--git-dir", h.origin, "rev-parse", "1.1.1^{commit}")); got != third {
		t.Fatalf("origin's 1.1.1 is %s, want %s", got, third)
	}
	openPicker("open staging's Deploy", "staging", `document.querySelector('dialog.sheet[open] .tag-pick input[name=pick]')`)
	b.waitJS("1.1.1, newest and chosen; no new release", chosen+`?.dataset.tag === "1.1.1" && `+chosen+`.dataset.commit === "`+third+`" && !document.querySelector("dialog.sheet[open] .tag-pick").textContent.includes("New release")`)
	shot("deploy-picker-wide")
	b.until("deploy it", `!document.querySelector("dialog.sheet[open] .tag-pick")`,
		chromedp.Click(chromedp.CSS(`dialog.sheet[open] footer button[value=ok]`)))
	b.waitJS("staging deploys the new tag", stagingDeploys+` === 5`)
	b.waitJS("staging live at the new tag", stagingLiveAt("1.1.1", third)+` && `+stagingIdle)
	// Its toast (held while the pointer is on it) would cover the list on the phone below.
	b.run("dismiss the toasts", `document.querySelectorAll("#toasts .toast-close").forEach((x) => x.click()); true`)
	b.waitJS("dismiss the toasts: gone", `!document.querySelector(".toast")`)

	// On a phone: the panes cover the page, with Back.
	b.do("a phone's screen", chromedp.EmulateViewport(390, 844, chromedp.EmulatePortrait, chromedp.EmulateMobile, chromedp.EmulateTouch))
	b.waitJS("the cards one above the other", `(() => { const c = document.querySelectorAll("#env-cards .env-card"); return c.length === 2 && c[1].getBoundingClientRect().top >= c[0].getBoundingClientRect().bottom; })()`)
	shot("deploys-narrow")
	b.until("open the deploy on the phone", `!document.querySelector("#deploy-detail").hidden`,
		chromedp.Click(chromedp.CSS(`#deploy-list li .deploy-open`)))
	b.waitJS("full screen with Back", `document.querySelector("#deploy-detail").getBoundingClientRect().width >= 389 && document.querySelector("#dd-close").getAttribute("aria-label") === "Back"`)
	shot("deploy-pane-narrow")
	closeDeploy("go back")
	// (One click: the project's own Back lies under it while it slides away.)
	b.waitJS("the project's pane, full screen with Back", `(() => { const r = document.querySelector("#release-detail").getBoundingClientRect(); return !document.querySelector("#release-detail").hidden && r.left <= 0 && r.width >= innerWidth - 1 && document.querySelector("#rd-close").getAttribute("aria-label") === "Back"; })()`)
	b.waitJS("what is live, on top, fits the phone", `(() => { const s = document.querySelector("#rd-live-list"); return s.textContent.includes("staging1.1.1") && s.getBoundingClientRect().right <= innerWidth && document.querySelector("#rd-body").scrollWidth <= innerWidth; })()`)
	shot("release-pane-narrow")
	// The picker fits the phone.
	openPicker("open staging's Deploy on the phone", "staging", `document.querySelector('dialog.sheet[open] .tag-pick input[name=pick]:checked')`)
	b.waitJS("it fits the phone", `(() => { const d = document.querySelector("dialog.sheet[open]"); return d.getBoundingClientRect().right <= innerWidth + 1 && d.querySelector("form").scrollWidth <= d.clientWidth + 1; })()`)
	shot("deploy-picker-narrow")
	b.until("Esc closes the picker", `!document.querySelector("dialog.sheet[open] .tag-pick")`, chromedp.KeyEvent(kb.Escape))

	// Project settings → Deploy lists the environments.
	b.do("a desktop's screen", chromedp.EmulateViewport(1600, 1000))
	b.run("open Environment details for its Settings…", `(() => { const d = document.querySelector("#rd-envs"); if (!d.open) d.querySelector("summary").click(); return true; })()`)
	b.until("open the environments' settings", `document.querySelector("#settings-sheet").open && document.querySelectorAll("#settings-envs .env-edit").length === 2`,
		chromedp.Click(chromedp.ID("deploy-settings")))
	b.waitJS("the Deploy section shown", `document.querySelector('#settings-sheet .rail-section[data-section="deploy"]').classList.contains("current")`)
	b.waitJS("where each deploys", `document.querySelector("#settings-envs .env-hint").textContent.includes("Deploys on")`)
	b.waitJS("their checks", `[...document.querySelectorAll("#settings-envs .env-checks textarea")].map((e) => e.value).join() === ',test -n "$DASH_COMMIT"'`)
	b.waitJS("who may deploy", `[...document.querySelectorAll("#settings-envs .env-role-row select")].map((e) => e.value).join() === "admin,admin,admin,member,none,admin"`)
	sources := `[...document.querySelectorAll("#settings-envs .env-source-row select:first-child")]`
	b.waitJS("each one's source: main, no environment to promote from", sources+`.map((e) => e.value).join() === "main,main" && [...document.querySelectorAll("#settings-envs .env-live-on")].every((e) => e.hidden)`)
	b.waitJS("no Wait for build, Live on first or Build command", `!/Wait for|Live on first|Build command/.test(document.querySelector("#settings-envs").textContent) && document.querySelector("#settings-envs").textContent.includes("runs the whole build and deploy")`)
	b.waitJS("pre-releases only for Releases", `[...document.querySelectorAll("#settings-envs .env-include-prereleases")].every((e) => e.hidden)`)
	b.waitJS("the settings history", `[...document.querySelectorAll("#settings-env-history .env-change")].length === 2 && document.querySelector("#settings-env-history").textContent.includes("added")`)
	shot("settings-deploy-wide")
	b.do("a phone's screen again", chromedp.EmulateViewport(390, 844, chromedp.EmulatePortrait, chromedp.EmulateMobile, chromedp.EmulateTouch))
	b.waitJS("the checks fit the phone", `[...document.querySelectorAll("#settings-envs .env-checks")].every((e) => e.scrollWidth <= e.clientWidth + 1 && e.getBoundingClientRect().right <= innerWidth)`)
	shot("settings-deploy-narrow")

	// The promote order: with production's Source set to Promote from ▾
	// staging, staging is above production in what is live, and
	// Environment details says where production deploys from.
	b.do("a desktop's screen for the settings", chromedp.EmulateViewport(1600, 1000))
	b.run("production: Source → Promote from", `(() => { const s = `+sources+`[0]; s.value = "promote"; s.dispatchEvent(new Event("change", { bubbles: true })); return true; })()`)
	b.waitJS("which environment, beside it", `(() => { const s = document.querySelectorAll("#settings-envs .env-live-on")[0]; return !s.hidden && s.parentElement === `+sources+`[0].parentElement && [...s.options].map((o) => o.value).join() === ",staging"; })()`)
	b.run("from staging", `(() => { const s = document.querySelectorAll("#settings-envs .env-live-on")[0]; s.value = "staging"; s.dispatchEvent(new Event("change", { bubbles: true })); return true; })()`)
	shot("settings-source-wide")
	waitProject := func() bool {
		var p struct {
			Environments []model.Environment `json:"environments"`
		}
		api.must("GET", "/api/projects/"+pid, nil, http.StatusOK, &p)
		return len(p.Environments) == 2 && p.Environments[0].Source == model.SourcePromote && p.Environments[0].PromoteFrom == "staging"
	}
	for deadline := time.Now().Add(20 * time.Second); !waitProject(); time.Sleep(200 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("production's source wasn't saved as promote from staging")
		}
	}
	// Closing it goes Back a moment later (router.js): navigating before that lands aborts the load.
	b.until("close the settings", `!document.querySelector("#settings-sheet").open && !new URLSearchParams(location.search).has("sheet")`, chromedp.KeyEvent(kb.Escape))
	b.do("a phone's screen for the promote order", chromedp.EmulateViewport(390, 844, chromedp.EmulatePortrait, chromedp.EmulateMobile, chromedp.EmulateTouch))
	b.do("open History → Deploys' old link", chromedp.Navigate(h.base+"/p/"+pid+"/deploys"))
	b.waitJS("its deploys on Releases", pipeline+` && `+open("rd-deploys"))
	b.waitJS("staging, then production, with the version live on each", `[...document.querySelectorAll("#rd-live-list li")].map((e) => e.querySelector(".rel-live-env").textContent + " " + e.querySelector(".rel-live-version").textContent).join() === "staging 1.1.1,production 1.0.0"`)
	b.waitJS("where production deploys from", `document.querySelector('#env-details [data-env="production"]').textContent.includes("Promotes what is live on staging, when someone does.")`)
	b.waitJS("the next step, for the row and the pane", `document.querySelector("#rd-next .rel-main")?.textContent === "Promote to production" && document.querySelector("#releases-list .rel-text").textContent === "1.1.1 is on staging, not on production yet"`)
	shot("deploys-chain-narrow")
	b.do("a desktop's screen again", chromedp.EmulateViewport(1600, 1000))
	shot("deploys-chain-wide")

	// Promote is Deploy… on production: what is live on staging, the only
	// choice, and nothing else; staging's card has no Promote of its own.
	b.waitJS("no Promote button on staging's card", `!document.querySelector('#env-cards [data-env="staging"]').textContent.includes("Promote to")`)
	openPicker("open production's Deploy", "production", `document.querySelector("dialog.sheet[open] .tag-pick input[name=pick]")`)
	b.waitJS("only what is live on staging, to promote", `(() => { const rows = document.querySelectorAll("dialog.sheet[open] .tag-pick-row");
		return rows.length === 1 && rows[0].classList.contains("tag-pick-promote") && rows[0].textContent.startsWith("Promote 1.1.1 from staging") && rows[0].querySelector("input").checked &&
			document.querySelector("dialog.sheet[open] footer button[value=ok]").textContent === "Promote 1.1.1 to production"; })()`)
	shot("deploy-promote-wide")
	b.until("promote it", `!document.querySelector("dialog.sheet[open] .tag-pick")`, chromedp.Click(chromedp.CSS(`dialog.sheet[open] footer button[value=ok]`)))
	b.waitJS("the next step is to approve it", `document.querySelector("#rd-next .rel-main")?.textContent.startsWith("Approve")`)
	b.waitJS("it awaits approval on production", `document.querySelector('#env-cards [data-env="production"] .env-awaiting')`)
}

// A deploy awaiting approval in Needs you, against a real hub and runner:
// with the page open, a deploy that starts waiting shows up as a row (the
// event, then the server saying the owner may approve it), counted on the
// nav entry. Opened, the pane beside the list says what it deploys and who
// asked, with Approve and Reject; on a phone's screen it is full screen
// with Back. Approved, the row is gone and the deploy runs.
//
// $DASH_TEST_SHOTS, if set, is a folder its screenshots are saved in.
func TestBrowserNeedsYouDeploy(t *testing.T) {
	endToEnd(t)
	chrome := needChrome(t)
	h := startRunnerHub(t)
	api, pid := h.api, h.project.ID
	api.must("PATCH", "/api/projects/"+pid, map[string]any{"environments": []map[string]any{
		{"name": "production", "deploy_command": "echo deploying $DASH_ENV at $DASH_COMMIT"},
	}}, http.StatusOK, nil)
	first := strings.TrimSpace(run(t, "", h.gitEnv, "git", "--git-dir", h.origin, "rev-parse", "main"))
	run(t, "", h.gitEnv, "git", "--git-dir", h.origin, "tag", "1.0.0", first)

	b := newBrowser(t, chrome)
	b.signIn(h)
	shot := func(name string) {
		dir := os.Getenv("DASH_TEST_SHOTS")
		if dir == "" {
			return
		}
		time.Sleep(time.Second) // panes done sliding
		ctx, cancel := context.WithTimeout(b.ctx, 10*time.Second)
		defer cancel()
		if png, err := chromedp.Run(ctx, chromedp.FullScreenshot(90)); err == nil {
			_ = os.WriteFile(filepath.Join(dir, name+".png"), png, 0o644)
		}
	}
	b.until("open Needs you", `document.querySelector("#view-needs.active")`, chromedp.Click(chromedp.CSS(`.nav [data-view=needs]`)))
	b.waitJS("nothing needs you", `!document.querySelector("#needs-empty").hidden`)

	// The owner, the org's only admin, may approve their own deploy.
	var d model.Deploy
	api.must("POST", "/api/projects/"+pid+"/deploys", map[string]any{"environment": "production", "commit": first}, http.StatusCreated, &d)
	if d.Status != model.DeployAwaiting {
		t.Fatalf("the deploy doesn't await approval: %+v", d)
	}
	rows := `[...document.querySelectorAll("#needs-list li")]`
	b.waitJS("the deploy comes in, counted", rows+`.length === 1 && `+rows+`[0].querySelector(".need-kind").textContent === "Deploy" && document.querySelector("#needs-badge").textContent === "1"`)
	b.waitJS("named by where it goes", rows+`[0].querySelector(".need-title").textContent.endsWith("to production") && `+rows+`[0].textContent.includes("app")`)
	b.waitJS("the switch over", `!document.getAnimations().some((a) => a.effect?.pseudoElement?.startsWith("::view-transition"))`)

	b.until("open it", `!document.querySelector("#need-detail").hidden`, chromedp.Click(chromedp.CSS(`#needs-list li .need-open`)))
	b.waitJS("the list beside the pane", `document.querySelector("#needs-list").getBoundingClientRect().right <= document.querySelector("#need-detail").getBoundingClientRect().left + 1`)
	b.waitJS("what it deploys and who asked", `(() => { const t = document.querySelector("#nd-deploy").textContent; return !document.querySelector("#nd-deploy").hidden && t.includes("production") && t.includes("Requested") && t.includes("by admin"); })()`)
	b.waitJS("Approve and Reject", `[...document.querySelectorAll("#nd-actions button")].map((e) => e.textContent).join("|") === "Approve|Reject"`)
	b.waitJS("the URL names it", `location.pathname === "/needs/`+d.ID+`"`)
	b.waitJS("no task's sections", `document.querySelector("#nd-prompt-wrap").hidden && document.querySelector("#nd-diff-wrap").hidden`)
	shot("needs-deploy-wide")

	// A phone: full screen, with Back.
	b.do("a phone's screen", chromedp.EmulateViewport(390, 844, chromedp.EmulatePortrait, chromedp.EmulateMobile, chromedp.EmulateTouch))
	b.waitJS("full screen", `(() => { const r = document.querySelector("#need-detail").getBoundingClientRect(); return r.left <= 0 && r.width >= innerWidth - 1; })()`)
	b.waitJS("Approve on screen", `(() => { const r = document.querySelector('#nd-actions [data-act="approve"]')?.getBoundingClientRect(); return !!r && r.width > 0 && r.right <= innerWidth; })()`)
	shot("needs-deploy-phone")
	b.do("go back", chromedp.Click(chromedp.ID("nd-close")))
	b.waitJS("the list again", `document.querySelector("#need-detail").hidden && document.querySelector("#view-needs.active")`)
	b.do("a wide screen again", chromedp.EmulateViewport(1600, 1000))

	// Approve it: asked first; then the row is gone and the deploy runs.
	b.until("open it again", `!document.querySelector("#need-detail").hidden`, chromedp.Click(chromedp.CSS(`#needs-list li .need-open`)))
	b.until("ask to approve it", `document.querySelector("#ask-sheet").open && document.querySelector("#ask-title").textContent.endsWith("to production?")`,
		chromedp.Click(chromedp.CSS(`#nd-actions [data-act="approve"]`)))
	b.until("approve it", `!document.querySelector("#ask-sheet").open`, chromedp.Click(chromedp.ID("ask-ok")))
	b.waitJS("the row gone, the pane closed", rows+`.length === 0 && document.querySelector("#need-detail").hidden && document.querySelector("#needs-badge").hidden`)
	waitStatus(t, api, "/api/deploys/"+d.ID, "live", nil)
}
