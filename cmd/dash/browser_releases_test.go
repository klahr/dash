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

// The Releases page: a row per project with its build, unreleased commits,
// a column per environment (the union, in chain order) and the next step's
// button; a CI-only project's environment cells stay empty. The Projects
// filter is the All projects board's. A row opens its pipeline in a pane
// beside the list (its URL names it; Esc closes it): the strip of its steps,
// each going to its section. Full screen with Back on a phone, where the
// rows collapse to the project, the build, a line of environments and the
// button. The top bar counts the failing builds, and opens Releases. GET
// /api/releases is answered here (the page's own fetch is wrapped): the
// projects have no GitHub builds or deploys to summarize.
func TestBrowserReleasesPage(t *testing.T) {
	endToEnd(t)
	chrome := needChrome(t)
	h := startRunnerHub(t)
	app := h.project.ID
	var shop struct{ ID string }
	h.api.must("POST", "/api/projects", map[string]any{"name": "shop", "remote_url": "https://example.com/shop.git", "runs_on": []string{"any"}}, http.StatusCreated, &shop)

	n := func(i int) *int { return &i }
	summary := map[string]any{"projects": []map[string]any{
		{
			"project_id": app, "name": "app", "branch": "main",
			"build":      map[string]any{"state": "failed", "failed_job": "test", "at": "2026-12-02T09:00:00Z", "url": "https://example.com/run/1"},
			"unreleased": map[string]any{"tag": "1.4.0", "commits": n(3)},
			"environments": []map[string]any{
				{"name": "staging", "version": "1.4.1", "commit": "aaaaaaa", "live_since": "2026-12-02T08:00:00Z", "state": "up_to_date"},
				{"name": "production", "version": "1.4.0", "commit": "bbbbbbb", "live_since": "2026-11-30T08:00:00Z", "state": "behind", "from": "staging", "behind": n(2)},
			},
			"next_action": map[string]any{"kind": "fix_build", "url": "https://example.com/run/1"},
		},
		{
			"project_id": shop.ID, "name": "shop", "branch": "main",
			"build":        map[string]any{"state": "passed", "at": "2026-12-02T09:00:00Z"},
			"unreleased":   map[string]any{"tag": "0.2.0", "commits": n(1)},
			"environments": []any{},
			"next_action":  map[string]any{"kind": "release", "from": "0.2.0"},
		},
	}}
	body, err := json.Marshal(summary)
	if err != nil {
		t.Fatal(err)
	}
	stub := fmt.Sprintf(`(() => {
		const answer = %s, real = window.fetch;
		window.fetch = (u, o) => String(u).endsWith("/api/releases")
			? Promise.resolve(new Response(JSON.stringify(answer), { status: 200, headers: { "Content-Type": "application/json" } }))
			: real(u, o);
	})();`, body)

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
	rows := `[...document.querySelectorAll("#releases-table tbody tr")]`
	b.waitJS("a row per project, in the list's order", rows+`.map((r) => r.querySelector(".rel-name").textContent).join("|") === "app|shop"`)
	b.waitJS("the environment columns", `[...document.querySelectorAll("#releases-table thead th")].filter((e) => e.offsetWidth).map((e) => e.textContent).join("|") === "Project|Build (main)|Unreleased|staging|production|Next step"`)
	b.waitJS("app's cells", rows+`[0].querySelector(".rel-build").textContent === "Failed · test" && `+rows+`[0].querySelector(".rel-unreleased").textContent === "3 commits" &&
		[...`+rows+`[0].querySelectorAll(".rel-env")].map((e) => e.querySelector(".rel-version").textContent + "/" + e.querySelector(".rel-state").textContent).join("|").endsWith("1.4.0/2 behind staging")`)
	b.waitJS("app's button", rows+`[0].querySelector(".rel-main").textContent === "Ask Claude to fix it"`)
	b.waitJS("shop: CI only, its environment cells empty", rows+`[1].querySelectorAll(".rel-env:empty").length === 2 && `+rows+`[1].querySelector(".rel-main").textContent === "New release"`)
	b.waitJS("the colour bar", `getComputedStyle(`+rows+`[0].querySelector(".rel-project")).boxShadow.includes("inset")`)
	shot(b, "releases-wide")

	// The … menu has the rest; Promote is Deploy… on the environment, not here.
	b.until("open …, with its choices", `(() => { const t = [...document.querySelectorAll(".pop-menu [role^=menuitem]")].map((e) => e.textContent).join("|"); return t.includes("Deploy…") && !t.includes("Promote"); })()`,
		chromedp.Click(chromedp.CSS(`#releases-table tbody tr .rel-more`)))
	shot(b, "releases-menu")
	b.do("close it", chromedp.KeyEvent(kb.Escape))

	// A click on the row opens its pane beside the list; Esc closes it.
	b.run("click the row", rows+`[0].querySelector(".rel-unreleased").click(); true`)
	b.waitJS("the pane", `!document.querySelector("#release-detail").hidden && document.querySelector("#rd-title").textContent === "app"`)
	b.waitJS("its URL", fmt.Sprintf(`location.pathname === %q`, "/releases/"+app))
	b.waitJS("the list beside the pane", `document.querySelector("#releases-table").getBoundingClientRect().right <= document.querySelector("#release-detail").getBoundingClientRect().left + 1`)
	b.waitJS("an X", `document.querySelector("#rd-close").getAttribute("aria-label") === "Close"`)
	b.waitJS("the strip", `(() => { const t = [...document.querySelectorAll("#rd-strip button")].map((e) => e.textContent).join(" → ");
		return t.startsWith("main (3 new) → 1.4.0") && t.endsWith("staging live → production 2 behind"); })()`)
	b.waitJS("the Environments section", `!document.querySelector("#rd-envs").hidden`)
	shot(b, "releases-pane")
	if _, err := chromedp.Run(b.ctx, chromedp.Evaluate[bool](`document.activeElement?.blur(), true`)); err != nil {
		t.Fatal(err)
	}
	b.do("press Esc", chromedp.KeyEvent(kb.Escape))
	b.waitJS("closed", `document.querySelector("#release-detail").hidden && location.pathname === "/releases"`)

	// The Projects filter is All projects': hide shop.
	b.until("open Projects", `!!document.querySelector("[role=menu]")`, chromedp.Click(chromedp.CSS(`#releases-tools .project-filter-pick`)))
	b.clickText("[role=menu] [role^=menuitem]", "shop")
	b.waitJS("shop hidden", rows+`.length === 1 && JSON.parse(localStorage.getItem("dash.allHidden") || "[]").includes(`+fmt.Sprintf("%q", shop.ID)+`)`)
	b.do("close it", chromedp.KeyEvent(kb.Escape))

	// One project's page.
	b.do("open /p/app/releases", chromedp.Navigate(h.base+"/p/"+app+"/releases"))
	b.waitJS("only app", rows+`.length === 1 && document.querySelector("#releases-title").textContent === "Releases · app"`)

	// A phone: the rows collapse, the pane is full screen with Back.
	b.do("a phone", chromedp.EmulateViewport(390, 844, chromedp.EmulatePortrait, chromedp.EmulateMobile, chromedp.EmulateTouch))
	b.do("open /releases", chromedp.Navigate(h.base+"/releases"))
	b.waitJS("the row, collapsed", `(() => {
		const r = document.querySelector("#releases-table tbody tr");
		const btn = r?.querySelector(".rel-main")?.getBoundingClientRect();
		return !!r && getComputedStyle(r).display === "grid" && r.querySelector(".rel-envs-short").offsetHeight > 0 &&
			!r.querySelector(".rel-env").offsetHeight && r.getBoundingClientRect().right <= innerWidth &&
			!!r.querySelector(".rel-icon") && btn?.width > 0 && btn.right <= innerWidth;
	})()`)
	shot(b, "releases-phone")
	b.until("open the row", `!document.querySelector("#release-detail").hidden`, chromedp.Click(chromedp.CSS(`#releases-table tbody tr .rel-open`)))
	b.waitJS("full screen, with Back", `(() => { const r = document.querySelector("#release-detail").getBoundingClientRect(); return r.left <= 0 && r.width >= innerWidth - 1 && document.querySelector("#rd-close").getAttribute("aria-label") === "Back"; })()`)
	shot(b, "releases-phone-pane")
	b.do("go back", chromedp.Click(chromedp.ID("rd-close")))
	b.waitJS("the list again", `document.querySelector("#release-detail").hidden && document.querySelector("#view-releases.active")`)
	b.waitJS("not in the bottom nav", `!document.querySelector(".nav > [data-view=releases]").offsetWidth`)
	b.openDrawer(`document.querySelector(".menu .menu-releases")?.offsetWidth > 0`)
}
