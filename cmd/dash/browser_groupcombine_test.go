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
