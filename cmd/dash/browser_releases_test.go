package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"
)

// The Releases page: a row per project with one sentence and one button,
// what needs the user first ("Needs you", "In progress", "Up to date"). The
// Projects filter is the All projects board's. A row opens the project in a
// pane beside the list (its URL names it; Esc closes it): what is live, the
// changes waiting, the next step, then folded sections, of which one opens
// itself when something in it failed, and a redraw leaves alone what the
// user toggled. Full screen with Back on a phone. The top bar counts the
// failing builds, and opens Releases. GET /api/releases, and what the
// release form reads, are answered here (the page's own fetch is wrapped):
// the projects have no GitHub builds or deploys to summarize.
func TestBrowserReleasesPage(t *testing.T) {
	endToEnd(t)
	chrome := needChrome(t)
	h := startRunnerHub(t)
	project := func(name string) string {
		var p struct{ ID string }
		h.api.must("POST", "/api/projects", map[string]any{"name": name, "remote_url": "https://example.com/" + name + ".git", "runs_on": []string{"any"}}, http.StatusCreated, &p)
		return p.ID
	}
	app, shop, wiki, blog, lib := h.project.ID, project("shop"), project("wiki"), project("blog"), project("lib")

	type m = map[string]any
	passed := m{"state": "passed", "at": "2026-12-02T09:00:00Z"}
	summary := m{"projects": []m{
		// Nothing to do: one environment on Main.
		{"project_id": wiki, "name": "wiki", "branch": "main", "build": passed, "unreleased": m{"tag": "2.0.0", "counted": true, "commits": 0},
			"environments": []m{{"name": "production", "version": "2.0.0", "commit": "ccccccc", "live_since": "2026-12-01T08:00:00Z", "state": "up_to_date"}},
			"next_action":  m{"kind": "none"}},
		// Running, and nothing to do about it.
		{"project_id": blog, "name": "blog", "branch": "main", "build": passed, "unreleased": m{"tag": "3.1.0", "counted": true, "commits": 0},
			"environments": []m{{"name": "production", "version": "3.0.0", "state": "deploying", "deploy": "d7", "deploy_version": "3.1.0"}},
			"next_action":  m{"kind": "none"}},
		// A failed build, and a staging → production chain.
		{"project_id": app, "name": "app", "branch": "main",
			"build":      m{"state": "failed", "failed_job": "test", "at": "2026-12-02T09:00:00Z", "url": "https://example.com/run/1"},
			"unreleased": m{"tag": "1.4.0", "counted": true, "commits": 8},
			"environments": []m{
				{"name": "staging", "version": "1.4.1", "commit": "aaaaaaa", "live_since": "2026-12-02T08:00:00Z", "state": "up_to_date"},
				{"name": "production", "version": "1.4.0", "commit": "bbbbbbb", "live_since": "2026-11-30T08:00:00Z", "state": "behind", "from": "staging", "behind": 2},
			},
			"next_action": m{"kind": "fix_build", "url": "https://example.com/run/1"}},
		// No environments.
		{"project_id": shop, "name": "shop", "branch": "main", "build": passed, "unreleased": m{"tag": "0.2.0", "counted": true, "commits": 1},
			"environments": []any{}, "next_action": m{"kind": "release", "from": "0.2.0", "version": "0.2.1", "commit": fmt.Sprintf("%040d", 1)}},
		// A deploy the user may approve.
		{"project_id": lib, "name": "lib", "branch": "main", "build": passed, "unreleased": m{"tag": "1.1.0", "counted": true, "commits": 0},
			"environments": []m{{"name": "production", "version": "1.0.0", "live_since": "2026-11-30T08:00:00Z", "state": "awaiting_approval", "deploy": "d9", "deploy_version": "1.1.0", "can_approve": true}},
			"next_action":  m{"kind": "approve", "environment": "production", "deploy": "d9", "version": "1.1.0"}},
	}}
	var changes []m
	for i := range 8 {
		changes = append(changes, m{"sha": fmt.Sprintf("%040d", i+1), "subject": fmt.Sprintf("Change %d", 8-i)})
	}
	form := m{"sha": fmt.Sprintf("%040d", 1), "format": "X.Y.Z", "tags": []string{"1.4.0"}, "previous": "1.4.0", "since": 8, "sha_tags": []string{}, "changes": changes,
		"notes": "", "suggestions": m{"latest": "1.4.0", "patch": "1.4.1", "minor": "1.5.0", "major": "2.0.0"}, "ci": m{"state": "failing", "runs": []any{}}, "can_tag": true}
	answers, err := json.Marshal(m{"releases": summary, "form": form})
	if err != nil {
		t.Fatal(err)
	}
	stub := fmt.Sprintf(`(() => {
		const { releases, form } = %s, real = window.fetch;
		const json = (x) => Promise.resolve(new Response(JSON.stringify(x), { status: 200, headers: { "Content-Type": "application/json" } }));
		window.e2eReleases = releases;
		window.fetch = (u, o) => String(u).endsWith("/api/releases") ? json(window.e2eReleases)
			: String(u).includes("/api/projects/%s/release?") ? json(form) : real(u, o);
	})();`, answers, app)

	b := newBrowser(t, chrome)
	b.do("answer GET /api/releases", chromedp.Func(func(ctx context.Context, tg *chromedp.Target) error {
		_, err := cdp.Call(ctx, tg, page.AddScriptToEvaluateOnNewDocument, page.AddScriptToEvaluateOnNewDocumentParams{Source: stub})
		return err
	}))
	b.signIn(h)
	b.do("a wide screen", chromedp.EmulateViewport(1440, 900))
	b.waitJS("the top bar counts the failing build", `!document.querySelector("#top-builds").hidden && document.querySelector("#top-builds").textContent === "1 failing"`)
	b.until("it opens Releases", `document.querySelector("#view-releases.active")`, chromedp.Click(chromedp.ID("top-builds")))
	b.waitJS("the switch over", `!document.getAnimations().some((a) => a.effect?.pseudoElement?.startsWith("::view-transition"))`)
	b.waitJS("the URL", `location.pathname === "/releases"`)
	rows := `[...document.querySelectorAll("#releases-list .rel-row")]`
	row := func(id string) string {
		return `document.querySelector('#releases-list .rel-row[data-key="` + id + `"]')`
	}
	b.waitJS("the groups, what needs the user first", `[...document.querySelectorAll("#releases-list .rel-group")].map((g) => g.querySelector("h3").textContent + ": " +
		[...g.querySelectorAll(".rel-name")].map((e) => e.textContent).join()).join("|") === "Needs you: app,shop,lib|In progress: blog|Up to date: wiki"`)
	b.waitJS("one sentence each", rows+`.map((r) => r.querySelector(".rel-text").textContent).join("|") ===
		"Build failed: test|1 change ready to ship|1.1.0 is waiting for your approval|Deploying 3.1.0 to production|2.0.0 live"`)
	b.waitJS("at most one button each", rows+`.map((r) => r.querySelector(".rel-main")?.textContent || "").join("|") === "Ask Claude to fix it|Release…|Approve 1.1.0||"`)
	b.waitJS("the colour bar", `getComputedStyle(`+rows+`[0]).boxShadow.includes("inset")`)
	shot(b, "releases-wide")

	// The … menu has the rest; Promote is Deploy… on the environment, not here.
	b.until("open …, with its choices", `(() => { const t = [...document.querySelectorAll(".pop-menu [role^=menuitem]")].map((e) => e.textContent).join("|"); return t.includes("Deploy…") && !t.includes("Promote"); })()`,
		chromedp.Click(chromedp.CSS(`#releases-list .rel-row .rel-more`)))
	shot(b, "releases-menu")
	b.do("close it", chromedp.KeyEvent(kb.Escape))

	// j and k follow the order on the page, not the answer's.
	b.run("nothing focused", `document.activeElement?.blur(); true`)
	b.do("press j", chromedp.KeyEvent("j"))
	b.waitJS("the first row", `document.activeElement === `+row(app)+`.querySelector(".rel-open")`)
	b.do("press j again", chromedp.KeyEvent("j"))
	b.waitJS("the second", `document.activeElement === `+row(shop)+`.querySelector(".rel-open")`)

	// A click on the row opens its pane beside the list; Esc closes it.
	b.run("click the row", row(app)+`.querySelector(".rel-text").click(); true`)
	b.waitJS("the pane", `!document.querySelector("#release-detail").hidden && document.querySelector("#rd-title").textContent === "app"`)
	b.waitJS("its URL", fmt.Sprintf(`location.pathname === %q`, "/releases/"+app))
	b.waitJS("the list beside the pane", `document.querySelector("#releases-list").getBoundingClientRect().right <= document.querySelector("#release-detail").getBoundingClientRect().left + 1`)
	b.waitJS("an X", `document.querySelector("#rd-close").getAttribute("aria-label") === "Close"`)
	b.waitJS("what is live, in promote order", `[...document.querySelectorAll("#rd-live-list li")].map((e) => e.querySelector(".rel-live-env").textContent + " " + e.querySelector(".rel-live-version").textContent).join() === "staging 1.4.1,production 1.4.0"`)
	b.waitJS("the changes, the first few", `document.querySelector("#rd-changes-head").textContent === "8 changes waiting for a passing build" &&
		document.querySelectorAll(".rel-changes li").length === 5 && document.querySelector(".rel-changes li").textContent.startsWith("Change 8") && document.querySelector("#rd-changes-body button").textContent === "3 more"`)
	b.waitJS("the next step, as the row's", `document.querySelector("#rd-next .rel-text").textContent === "Build failed: test" && document.querySelectorAll("#rd-next .rel-main").length === 1 && document.querySelector("#rd-next .rel-main").textContent === "Ask Claude to fix it"`)
	folds := `[...document.querySelectorAll("#release-detail .rel-fold")].map((e) => (e.open ? "+" : "-") + e.querySelector("summary").textContent).join()`
	b.waitJS("the sections folded, but Builds: it failed", folds+` === "-Deploys and rollback,+Builds,-Environment details,-New release"`)
	shot(b, "releases-pane")
	b.until("3 more", `document.querySelectorAll(".rel-changes li").length === 8 && document.querySelector("#rd-changes-body button").textContent === "Show fewer"`,
		chromedp.Click(chromedp.CSS(`#rd-changes-body button`)))

	// What the user closed or opened stays so when the list is read again.
	b.run("close Builds, open Environment details", `document.querySelector("#rd-build > summary").click(); document.querySelector("#rd-envs > summary").click(); true`)
	b.run("the next answer has another change", `window.e2eReleases.projects.find((p) => p.name === "app").unreleased.commits = 9; true`)
	h.api.must("PATCH", "/api/projects/"+app, m{"name": "app"}, http.StatusOK, nil) // its event has the page read the list again
	b.waitJS("read again, the sections as the user left them", `document.querySelector("#rd-changes-head").textContent.startsWith("9 changes") && `+folds+` === "-Deploys and rollback,-Builds,+Environment details,-New release"`)

	if _, err := chromedp.Run(b.ctx, chromedp.Evaluate[bool](`document.activeElement?.blur(), true`)); err != nil {
		t.Fatal(err)
	}
	b.do("press Esc", chromedp.KeyEvent(kb.Escape))
	b.waitJS("closed", `document.querySelector("#release-detail").hidden && location.pathname === "/releases"`)

	// The other panes: awaiting approval, no environments (Release 0.2.1 only
	// tags; the link under it opens the form), nothing to do.
	paneOf := func(what, id, ready string) {
		t.Helper()
		b.run("open "+what, row(id)+`.querySelector(".rel-open").click(); true`)
		b.waitJS(what, ready)
		shot(b, "releases-pane-"+what)
	}
	paneOf("approval", lib, `document.querySelector("#rd-title").textContent === "lib" && document.querySelector("#rd-next .rel-main").textContent === "Approve 1.1.0" && document.querySelector("#rd-deploys").open && !document.querySelector("#rd-build").open`)
	paneOf("idle", wiki, `document.querySelector("#rd-title").textContent === "wiki" && document.querySelector("#rd-next .rel-text").textContent === "2.0.0 live. Nothing to do now." && !document.querySelector("#rd-next .rel-main") && !document.querySelector("#release-detail .rel-fold[open]")`)
	paneOf("no-envs", shop, `document.querySelector("#rd-title").textContent === "shop" && document.querySelector("#rd-live").hidden && document.querySelector("#rd-deploys").hidden && document.querySelector("#rd-changes-head").textContent === "1 change ready to ship" && document.querySelector("#rd-next .rel-main").textContent === "Release 0.2.1"`)
	b.until("Edit version and notes opens the form", `document.querySelector("#rd-release").open && document.querySelector("#rd-release").classList.contains("rel-flash")`, chromedp.Click(chromedp.CSS(`#rd-next .link`)))
	b.do("close it", chromedp.Click(chromedp.ID("rd-close")))
	b.waitJS("closed again", `document.querySelector("#release-detail").hidden && location.pathname === "/releases"`)

	// The Projects filter is All projects': hide shop.
	b.until("open Projects", `!!document.querySelector("[role=menu]")`, chromedp.Click(chromedp.CSS(`#releases-tools .project-filter-pick`)))
	b.clickText("[role=menu] [role^=menuitem]", "shop")
	b.waitJS("shop hidden", rows+`.length === 4 && JSON.parse(localStorage.getItem("dash.allHidden") || "[]").includes(`+fmt.Sprintf("%q", shop)+`)`)
	b.do("close it", chromedp.KeyEvent(kb.Escape))

	// One project's page.
	b.do("open /p/app/releases", chromedp.Navigate(h.base+"/p/"+app+"/releases"))
	b.waitJS("only app", rows+`.length === 1 && document.querySelector("#releases-title").textContent === "Releases · app"`)

	// A phone: the button under the sentence, the pane full screen with Back.
	b.do("a phone", chromedp.EmulateViewport(390, 844, chromedp.EmulatePortrait, chromedp.EmulateMobile, chromedp.EmulateTouch))
	b.do("open /releases", chromedp.Navigate(h.base+"/releases"))
	b.waitJS("the rows fit", rows+`.length === 4 && `+rows+`.every((r) => {
		const btn = r.querySelector(".rel-main")?.getBoundingClientRect(), text = r.querySelector(".rel-text").getBoundingClientRect();
		return r.getBoundingClientRect().right <= innerWidth && text.width > 0 && text.right <= innerWidth && (!btn || btn.width > 0 && btn.right <= innerWidth && btn.top >= text.bottom);
	})`)
	shot(b, "releases-phone")
	b.until("open the row", `!document.querySelector("#release-detail").hidden`, chromedp.Click(chromedp.CSS(`#releases-list .rel-row .rel-open`)))
	b.waitJS("full screen, with Back", `(() => { const r = document.querySelector("#release-detail").getBoundingClientRect(); return r.left <= 0 && r.width >= innerWidth - 1 && document.querySelector("#rd-close").getAttribute("aria-label") === "Back"; })()`)
	b.waitJS("nothing wider than the screen", `document.querySelector("#rd-body").scrollWidth <= innerWidth && document.querySelectorAll(".rel-changes li").length === 5`)
	shot(b, "releases-phone-pane")
	b.do("go back", chromedp.Click(chromedp.ID("rd-close")))
	b.waitJS("the list again", `document.querySelector("#release-detail").hidden && document.querySelector("#view-releases.active")`)
	b.waitJS("not in the bottom nav", `!document.querySelector(".nav > [data-view=releases]").offsetWidth`)
	b.openDrawer(`document.querySelector(".menu .menu-releases")?.offsetWidth > 0`)
}
