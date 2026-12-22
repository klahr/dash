package main

import (
	"fmt"
	"net/http"
	"testing"

	"github.com/chromedp/chromedp"
)

// Group & combine: picked drafts are sorted into groups (the fake Claude on
// the runner puts the first two in one group and the next two in another),
// shown in a sheet where a draft can move and a group can be dropped, and
// nothing is combined before Combine N groups. On a wide screen and a
// phone's.
func TestBrowserGroupAndCombine(t *testing.T) {
	endToEnd(t)
	chrome := needChrome(t)
	h := startRunnerHub(t)
	api, pid := h.api, h.project.ID
	for n := range 5 {
		var r struct{ Todo struct{ ID string } }
		api.must("POST", "/api/projects/"+pid+"/issues", map[string]any{"title": fmt.Sprintf("Unchecked error %d", n), "type": "bug", "severity": "high",
			"file": fmt.Sprintf("pkg/f%d.go", n), "source": "manual"}, http.StatusCreated, &r)
	}
	const drafts = `document.querySelectorAll('#board .col[data-lane="draft"] .todo').length`
	const sheet = `document.querySelector("dialog.group-sheet[open]")`

	b := newBrowser(t, chrome)
	b.signIn(h)
	b.waitJS("five drafts", drafts+` === 5`)
	still := func() {
		b.waitJS("the cards settled", `document.getAnimations().every((a) => a.playState !== "running")`)
	}
	pickAll := func() {
		b.until("Select", `!!document.querySelector("#combine-bar .select-all")`, chromedp.Click(chromedp.CSS(`#board .col[data-lane="draft"] .select-drafts`)))
		still()
		b.until("Select all", `!!document.querySelector("#combine-bar .group-combine")`, chromedp.Click(chromedp.CSS(`#combine-bar .select-all`)))
	}
	pickAll()
	b.until("Group & combine proposes two groups", sheet+` && document.querySelectorAll(".group-sheet .group-card:not(.alone)").length === 2 &&
		/Fake group 1/.test(document.querySelector(".group-sheet .group-list").textContent) &&
		document.querySelectorAll(".group-sheet .group-card.alone .group-draft").length === 1 &&
		document.querySelector(".group-sheet .group-go").textContent === "Combine 2 groups"`,
		chromedp.Click(chromedp.CSS(`#combine-bar .group-combine`)))
	b.waitJS("nothing combined yet", drafts+` === 5`)

	// Move a draft of the second group out of all groups: that group can't be combined.
	if _, err := chromedp.Run(b.ctx, chromedp.Evaluate[bool](`(() => {
		const sel = document.querySelectorAll(".group-sheet .group-card:not(.alone)")[1].querySelector(".group-move");
		sel.value = "none"; sel.dispatchEvent(new Event("change"));
		return true;
	})()`)); err != nil {
		t.Fatalf("move a draft out: %v", err)
	}
	b.waitJS("the group needs two drafts", `document.querySelectorAll(".group-sheet .group-card.alone .group-draft").length === 2 &&
		/Needs two drafts/.test(document.querySelectorAll(".group-sheet .group-card:not(.alone)")[1].textContent) &&
		document.querySelector(".group-sheet .group-go").textContent === "Combine 1 group"`)
	b.until("drop the second group", `document.querySelectorAll(".group-sheet .group-card:not(.alone)").length === 1 &&
		document.querySelectorAll(".group-sheet .group-card.alone .group-draft").length === 3`,
		chromedp.Click(chromedp.CSS(`.group-sheet .group-card:not(.alone) ~ .group-card:not(.alone) .group-drop`)))
	b.until("combine", `!`+sheet+` && /5 drafts → 4 tasks/.test(document.querySelector("#toasts").textContent)`,
		chromedp.Click(chromedp.CSS(`.group-sheet .group-go`)))
	b.waitJS("four drafts left", drafts+` === 4`)
	b.do("clear", chromedp.Click(chromedp.CSS(`#combine-bar .clear-picks`)))

	// A phone: the sheet fits the screen, and Cancel changes nothing.
	b.do("a phone's screen", chromedp.EmulateViewport(390, 844, chromedp.EmulatePortrait, chromedp.EmulateMobile, chromedp.EmulateTouch))
	b.do("reload", chromedp.Reload())
	b.waitJS("the board", `document.querySelector("#project-name")?.textContent === "app"`)
	b.until("the drafts lane", `document.querySelector('#board .col[data-lane="draft"]')?.offsetWidth > 0`, chromedp.Click(chromedp.CSS(`.lane-tab[data-lane="draft"]`)))
	pickAll()
	b.until("the proposal on a phone", sheet+` && (() => {
		const r = document.querySelector("dialog.group-sheet").getBoundingClientRect();
		return r.left >= 0 && r.right <= innerWidth && [...document.querySelectorAll(".group-sheet .group-move")].every((s) => { const q = s.getBoundingClientRect(); return q.width > 0 && q.right <= r.right; });
	})()`, chromedp.Click(chromedp.CSS(`#combine-bar .group-combine`)))
	b.until("Cancel", `!`+sheet, chromedp.Click(chromedp.CSS(`.group-sheet .sheet-actions .btn:not(.primary)`)))
	b.waitJS("still four drafts", drafts+` === 4`)
	b.do("a wide screen", chromedp.EmulateReset())
}

// Group & combine on the all-projects board, where no project is open: a
// group's ⋯ → Combine… takes the project from its drafts and changes that
// project only; drafts of two projects are refused without asking; and a
// proposal that arrives after another board opened isn't shown.
func TestBrowserGroupAndCombineAllProjects(t *testing.T) {
	endToEnd(t)
	chrome := needChrome(t)
	h := startRunnerHub(t)
	api, app := h.api, h.project.ID
	var shop struct{ ID string }
	api.must("POST", "/api/projects", map[string]any{"name": "shop", "remote_url": "https://example.com/shop.git", "runs_on": []string{"any"}}, http.StatusCreated, &shop)
	// group makes two drafts in project pid, in a group.
	group := func(pid, name string) (parent string, ids []string) {
		for n := range 2 {
			var td struct{ ID string }
			api.must("POST", "/api/projects/"+pid+"/todos", map[string]any{"title": fmt.Sprintf("%s %d", name, n), "prompt": "Stay a draft"}, http.StatusCreated, &td)
			ids = append(ids, td.ID)
		}
		var p struct{ ID string }
		api.must("POST", "/api/projects/"+pid+"/parents", map[string]any{"title": name + " fixes", "ids": ids}, http.StatusCreated, &p)
		return p.ID, ids
	}
	appParent, appIDs := group(app, "App")
	shopParent, shopIDs := group(shop.ID, "Shop")
	// drafts counts project pid's drafts, less its groups' headers.
	drafts := func(pid string) (n int) {
		var todos []struct{ Kind, Status string }
		api.must("GET", "/api/projects/"+pid+"/todos", nil, http.StatusOK, &todos)
		for _, td := range todos {
			if td.Status == "draft" && td.Kind != "parent" {
				n++
			}
		}
		return n
	}
	wantDrafts := func(when string, inApp, inShop int) {
		t.Helper()
		if a, s := drafts(app), drafts(shop.ID); a != inApp || s != inShop {
			t.Fatalf("%s: %d drafts in app and %d in shop, want %d and %d", when, a, s, inApp, inShop)
		}
	}
	const sheet = `document.querySelector("dialog.group-sheet[open]")`

	b := newBrowser(t, chrome)
	b.signIn(h)
	b.do("open All projects", chromedp.Navigate(h.base+"/all"))
	b.waitJS("both groups", fmt.Sprintf(`document.querySelector("#project-name")?.textContent === "All projects" && !!document.querySelector(%q) && !!document.querySelector(%q)`,
		cardSel(appParent), cardSel(shopParent)))
	// Every proposal asked for is noted in e2e.asked; with e2e.hold, its
	// answer waits for e2e.release().
	b.run("watch the requests", `
		const real = window.fetch;
		window.e2e = { asked: [], hold: false, release: null, settled: "" };
		window.fetch = async function (u, ...rest) {
			const url = String(u?.url || u);
			if (!url.endsWith("/todos/group")) return real.call(this, u, ...rest);
			window.e2e.asked.push(url);
			const res = await real.call(this, u, ...rest);
			if (window.e2e.hold) await new Promise((done) => { window.e2e.release = done; });
			return res;
		};
		true`)

	// Drafts of two projects: refused, and nothing is asked. This board has
	// no picking (no boxes, no bar), so the page's own code is asked directly.
	b.run("group drafts of both projects", fmt.Sprintf(`import("/app/groupcombine.js").then((m) => m.groupAndCombine([%q, %q, %q])).catch((e) => { window.e2e.refused = e.message; }); true`, appIDs[0], shopIDs[0], shopIDs[1]))
	b.waitJS("drafts of two projects are refused", `window.e2e.refused === "Pick drafts of one project to group."`)
	b.waitJS("no proposal asked for or shown", `window.e2e.asked.length === 0 && !`+sheet)
	b.run("pick drafts from the page's code", fmt.Sprintf(`import("/app/tags.js").then((m) => { m.pickDrafts([%q, %q]); window.e2e.picked = m.picked.size; }); true`, shopIDs[0], shopIDs[1]))
	b.waitJS("nothing picked, and no bar", `window.e2e.picked === 0 && document.querySelector("#combine-bar").hidden`)

	// Drafts of one project: that project is asked, and only it changes.
	b.until("open shop's group's menu", `!!document.querySelector(".pop-menu")`, chromedp.Click(chromedp.CSS(cardSel(shopParent)+" .parent-menu")))
	b.clickText(".pop-menu [role=menuitem] .menu-label", "Combine…")
	b.waitJS("the proposal for shop's drafts", fmt.Sprintf(`%s && window.e2e.asked.length === 1 && window.e2e.asked[0].endsWith("/api/projects/%s/todos/group") &&
		[...document.querySelectorAll(".group-sheet .group-draft")].map((e) => e.dataset.id).sort().join() === %q.split(",").sort().join() &&
		document.querySelector(".group-sheet .group-go").textContent === "Combine 1 group"`, sheet, shop.ID, shopIDs[0]+","+shopIDs[1]))
	wantDrafts("before Combine", 2, 2)
	b.until("combine", `!`+sheet+` && /2 drafts → 1 task/.test(document.querySelector("#toasts").textContent)`,
		chromedp.Click(chromedp.CSS(`.group-sheet .group-go`)))
	wantDrafts("after Combine", 2, 1)

	// The answer arrives once app's own board is open: no sheet over it, even
	// though the drafts are app's.
	b.run("ask for app's drafts, holding the answer", fmt.Sprintf(`
		window.e2e.hold = true;
		import("/app/groupcombine.js").then((m) => m.groupAndCombine([%q, %q])).then(() => { window.e2e.settled = "ok"; }, (e) => { window.e2e.settled = String(e); });
		true`, appIDs[0], appIDs[1]))
	b.waitJS("the answer held", `!!window.e2e.release`)
	b.clickTextUntil("#side-project-list .side-project", "app", `document.querySelector("#project-name")?.textContent === "app"`)
	b.run("let the answer in", `window.e2e.release(); true`)
	b.waitJS("the late proposal dropped", `window.e2e.settled === "ok" && !`+sheet)
	wantDrafts("after the late proposal", 2, 1)
}
