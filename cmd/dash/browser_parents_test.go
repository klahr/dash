package main

import (
	"fmt"
	"net/http"
	"testing"

	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"
)

// noteParentPUTs keeps the page's requests that change a task's parent in
// window.parentPUTs.
const noteParentPUTs = `window.parentPUTs = [];
	const send = window.fetch;
	window.fetch = (url, o) => { if (o?.method === "PUT" && /\/parent$/.test(String(url))) window.parentPUTs.push(String(url)); return send(url, o); };
	true`

// A parent task groups drafts under a header in Drafts that opens and
// closes (remembered across a reload); a search match inside opens it;
// dropping a draft onto the middle of a child's card puts it in the parent,
// and dragging a child out of the list takes it out; a child that leaves
// Drafts goes to its own column, under a header of the group there; a
// segment of the header's status bar shows the header in its column; the
// parent's ⋯ ungroups. On a wide screen and a phone's.
func TestBrowserParentTasks(t *testing.T) {
	endToEnd(t)
	chrome := needChrome(t)
	h := startRunnerHub(t)
	api, pid := h.api, h.project.ID
	draft := func(title string) string {
		var td struct{ ID string }
		api.must("POST", "/api/projects/"+pid+"/todos", map[string]any{"title": title, "prompt": "Stay a draft"}, http.StatusCreated, &td)
		return td.ID
	}
	a, b2, c := draft("Alpha zebra"), draft("Beta"), draft("Gamma")
	var parent struct{ ID string }
	api.must("POST", "/api/projects/"+pid+"/parents", map[string]any{"title": "Login fixes", "ids": []string{a, b2}}, http.StatusCreated, &parent)
	parentOf := func(id string) string {
		var td struct {
			ParentID string `json:"parent_id"`
		}
		api.must("GET", "/api/todos/"+id, nil, http.StatusOK, &td)
		return td.ParentID
	}

	// head is the group's header in column lane; bar its status bar's words.
	head := func(lane string) string {
		return fmt.Sprintf(`#board .col[data-lane=%s] .parent-item[data-id=%q] .parent-card`, lane, parent.ID)
	}
	bar := fmt.Sprintf(`(document.querySelector(%q)?.getAttribute("aria-label") || "")`, cardSel(parent.ID)+" .group-bar")

	b := newBrowser(t, chrome)
	b.signIn(h)
	b.waitCard(c, "draft")
	b.waitJS("the group's header, closed, its tasks under it", fmt.Sprintf(`(() => {
		const p = document.querySelector(%q);
		return p?.matches(".parent-card:not(.open)") && %s === "2 drafts" &&
			p.querySelector(".parent-of")?.textContent === "2 of 2" && !document.querySelector(%q) && !document.querySelector(%q) &&
			document.querySelector('#board .col[data-lane=draft] .col-head .n').textContent === "3";
	})()`, head("draft"), bar, cardSel(a), cardSel(b2)))
	b.until("open it", fmt.Sprintf(`document.querySelector(%q)?.matches(".open") && document.querySelector(%q)?.closest("li.child-item") && document.querySelector(%q)?.closest("li.child-item.last")`,
		cardSel(parent.ID), cardSel(a), cardSel(b2)), chromedp.Click(chromedp.CSS(cardSel(parent.ID)+" .parent-toggle")))
	b.do("reload", chromedp.Reload())
	b.waitJS("still open", fmt.Sprintf(`document.querySelector(%q)?.matches(".open") && !!document.querySelector(%q)`, cardSel(parent.ID), cardSel(a)))
	b.until("close it", fmt.Sprintf(`!document.querySelector(%q)`, cardSel(a)), chromedp.Click(chromedp.CSS(cardSel(parent.ID)+" .parent-toggle")))

	// A search that matches a child opens its parent.
	b.until("open search", `document.activeElement === document.querySelector("#board-search-input")`, chromedp.Click(chromedp.ID("board-search-open")))
	b.do("type", chromedp.SendKeys(chromedp.ID("board-search-input"), "zebra"))
	b.waitJS("the match, its parent open", fmt.Sprintf(`!!document.querySelector(%q) && !document.querySelector(%q) && !document.querySelector(%q) && document.querySelector(%q)?.matches(".open")`,
		cardSel(a), cardSel(b2), cardSel(c), cardSel(parent.ID)))
	b.do("Esc", chromedp.KeyEvent(kb.Escape))
	b.waitJS("closed again", fmt.Sprintf(`!document.querySelector(%q) && !!document.querySelector(%q)`, cardSel(a), cardSel(c)))
	b.until("open it again", fmt.Sprintf(`!!document.querySelector(%q)`, cardSel(a)), chromedp.Click(chromedp.CSS(cardSel(parent.ID)+" .parent-toggle")))
	b.waitJS("the cards settled", `document.getAnimations().every((a) => a.playState !== "running")`)

	// Gamma dropped onto the middle of Alpha's card joins the parent.
	b.run("drag Gamma onto Alpha", dragJS+fmt.Sprintf(`
		const src = document.querySelector(%q), r = src.getBoundingClientRect();
		fire("pointerdown", r.left + 60, r.top + 20, src);
		fire("pointermove", r.left + 70, r.top + 26);
		const t = document.querySelector(%q).getBoundingClientRect();
		fire("pointermove", t.left + 80, t.top + t.height / 2);
		window.e2e = { over: document.querySelector(%q).matches(".group-over"), quiet: !!document.querySelector(".drop-slot.quiet") };
		fire("pointerup", t.left + 80, t.top + t.height / 2);
		true`, cardSel(c), cardSel(a), cardSel(a)))
	b.waitJS("Alpha was the group target, without a gap", `window.e2e.over && window.e2e.quiet`)
	b.waitJS("Gamma in the parent", fmt.Sprintf(`!!document.querySelector(%q)?.closest("li.child-item") && %s === "3 drafts"`, cardSel(c), bar))
	if got := parentOf(c); got != parent.ID {
		t.Fatalf("Gamma's parent after the drop: %q, want %q", got, parent.ID)
	}
	b.waitJS("the cards settled", `document.getAnimations().every((a) => a.playState !== "running")`)

	// Gamma, the group's last task, picked up and dropped where it was stays
	// in the group, and so does Alpha dropped after it, at the group's end.
	b.run("note parent changes", noteParentPUTs)
	b.run("drop Gamma back in its place", dragJS+fmt.Sprintf(`
		const src = document.querySelector(%q), r = src.getBoundingClientRect();
		fire("pointerdown", r.left + 60, r.top + 20, src);
		fire("pointermove", r.left + 70, r.top + 26);
		window.e2e = { end: shown(document.querySelector("#board .col[data-lane=draft] .cards")).at(-1).matches(".drop-slot") };
		fire("pointerup", r.left + 70, r.top + 26);
		true`, cardSel(c)))
	b.waitJS("the gap was the group's last place", `window.e2e.end`)
	b.waitJS("the cards settled", `document.getAnimations().every((a) => a.playState !== "running")`)
	b.run("drag Alpha to the group's end", dragJS+fmt.Sprintf(`
		const src = document.querySelector(%q), r = src.getBoundingClientRect();
		fire("pointerdown", r.left + 60, r.top + 20, src);
		fire("pointermove", r.left + 70, r.top + 26);
		const last = document.querySelector(%q).getBoundingClientRect();
		fire("pointermove", last.left + 80, last.bottom - 3);
		window.e2e = { end: shown(document.querySelector("#board .col[data-lane=draft] .cards")).at(-1).matches(".drop-slot") };
		fire("pointerup", last.left + 80, last.bottom - 3);
		true`, cardSel(a), cardSel(c)))
	b.waitJS("the gap was after Gamma", `window.e2e.end`)
	b.waitJS("the cards settled", `document.getAnimations().every((a) => a.playState !== "running")`)
	b.waitJS("no parent changed", fmt.Sprintf(`window.parentPUTs.length === 0 && %s === "3 drafts"`, bar))
	for _, id := range []string{a, b2, c} {
		if got := parentOf(id); got != parent.ID {
			t.Fatalf("%s's parent after drops at the group's end: %q, want %q", id, got, parent.ID)
		}
	}

	// Dragged above the parent's card, out of its list, it leaves it.
	b.run("drag Gamma out", dragJS+fmt.Sprintf(`
		const src = document.querySelector(%q), r = src.getBoundingClientRect();
		fire("pointerdown", r.left + 60, r.top + 20, src);
		fire("pointermove", r.left + 70, r.top + 26);
		const top = document.querySelector(%q).getBoundingClientRect();
		fire("pointermove", top.left + 80, top.top + 3);
		const slot = document.querySelector('#board .col[data-lane=draft] .cards .drop-slot').getBoundingClientRect();
		fire("pointerup", slot.left + 80, slot.top + 3);
		true`, cardSel(c), cardSel(parent.ID)))
	b.waitJS("Gamma alone again", fmt.Sprintf(`!!document.querySelector(%q) && !document.querySelector(%q)?.closest("li.child-item") && %s === "2 drafts"`,
		cardSel(c), cardSel(c), bar))
	if got := parentOf(c); got != "" {
		t.Fatalf("Gamma's parent after dragging it out: %q", got)
	}

	// The same without dragging, by keyboard: Gamma's own ⋯ moves it to the
	// group, picked from a list, and takes it out again.
	focused := func(label string) string {
		return fmt.Sprintf(`document.activeElement?.matches(".pop-menu [role=menuitem]") && document.activeElement.querySelector(".menu-label").textContent === %q`, label)
	}
	// A scroll closes a menu, and the board scrolls as it settles beside the
	// task just opened or moved: the keys wait until it has been still a while.
	b.run("note scrolls", `window.scrolled = performance.now(); document.addEventListener("scroll", () => { window.scrolled = performance.now(); }, true); true`)
	still := func() {
		t.Helper()
		b.waitJS("the page still", `performance.now() - window.scrolled > 400 && document.getAnimations().every((a) => a.playState !== "running")`)
	}
	pick := func(label string) {
		t.Helper()
		still()
		b.run("focus ⋯", `document.querySelector("#d-more").focus(); true`)
		b.do("Enter on ⋯", chromedp.KeyEvent(kb.Enter))
		b.waitJS("its menu", `!!document.activeElement?.closest(".pop-menu")`)
		for i := 0; i < 12 && !b.check(focused(label)); i++ {
			b.do("Down", chromedp.KeyEvent(kb.ArrowDown))
		}
		b.waitJS(label+" has the focus", focused(label))
		shot(b, "group-menu")
		b.do("pick "+label, chromedp.KeyEvent(kb.Enter))
	}
	const inMenu = `[...document.querySelectorAll(".pop-menu .menu-label")].some((e) => e.textContent === %q)`
	b.until("open Gamma", `!document.querySelector("#detail").hidden`, chromedp.Click(chromedp.CSS(cardSel(c)+" .todo-open")))
	still()
	b.until("open its menu", `!!document.querySelector(".pop-menu")`, chromedp.Click(chromedp.ID("d-more")))
	b.waitJS("nothing to take it out of", fmt.Sprintf(inMenu+" && !"+inMenu, "Move to group…", "Take out of group"))
	b.do("close the menu", chromedp.KeyEvent(kb.Escape))
	pick("Move to group…")
	b.waitJS("the open groups", focused("Login fixes"))
	shot(b, "group-pick")
	b.do("pick the group", chromedp.KeyEvent(kb.Enter))
	b.waitJS("Gamma in the group by its menu", fmt.Sprintf(`!!document.querySelector(%q)?.closest("li.child-item") && %s === "3 drafts"`, cardSel(c), bar))
	if got := parentOf(c); got != parent.ID {
		t.Fatalf("Gamma's parent after Move to group: %q, want %q", got, parent.ID)
	}
	still()
	b.until("open its menu again", `!!document.querySelector(".pop-menu")`, chromedp.Click(chromedp.ID("d-more")))
	b.waitJS("no other group to move it to", fmt.Sprintf(inMenu+" && !"+inMenu, "Take out of group", "Move to group…"))
	b.do("close the menu", chromedp.KeyEvent(kb.Escape))
	pick("Take out of group")
	b.waitJS("Gamma alone by its menu", fmt.Sprintf(`!!document.querySelector(%q) && !document.querySelector(%q)?.closest("li.child-item") && %s === "2 drafts"`,
		cardSel(c), cardSel(c), bar))
	if got := parentOf(c); got != "" {
		t.Fatalf("Gamma's parent after Take out of group: %q", got)
	}
	b.until("close Gamma", `document.querySelector("#detail").hidden`, chromedp.Click(chromedp.ID("d-close")))

	// A child that leaves Drafts goes to its own column, under a header of
	// its group there, collapsed at first; the header in Drafts counts the
	// one left.
	api.must("POST", "/api/todos/"+b2+"/enqueue", nil, http.StatusOK, nil)
	b.waitJS("Beta out of Drafts, under the group's collapsed header in its column", fmt.Sprintf(`(() => {
		const other = document.querySelector('#board .col:not([data-lane=draft]) .parent-item[data-id=%q] .parent-card');
		return other?.matches(":not(.open)") && other.querySelector(".parent-of")?.textContent === "1 of 2" &&
			!document.querySelector('#board .col:not([data-lane=draft]) .todo[data-id=%q]') &&
			document.querySelector(%q + " .parent-of")?.textContent === "1 of 2" && /^1 draft, 1 (queued|running|in review)$/.test(%s);
	})()`, parent.ID, b2, head("draft"), bar))

	// Queue all queues the rest; once the runner has run both, the group is
	// in Review only, collapsed; opened, both are under its header there.
	api.must("POST", "/api/todos/"+parent.ID+"/queue-all", nil, http.StatusOK, nil)
	b.waitJS("the group in Review, collapsed", fmt.Sprintf(`(() => {
		const p = document.querySelector(%q);
		return p?.matches(":not(.open)") && p.querySelector(".parent-of")?.textContent === "2 of 2" &&
			!document.querySelector(%q) && %s === "2 in review";
	})()`, head("review"), head("draft"), bar))
	b.until("open it in Review", fmt.Sprintf(`(() => {
		const kid = (id) => document.querySelector('#board .col[data-lane=review] li.child-item[data-parent=%q] .todo[data-id="' + id + '"]');
		return !!kid(%q) && !!kid(%q);
	})()`, parent.ID, a, b2), chromedp.Click(chromedp.CSS(head("review")+" .parent-toggle")))
	b.until("a segment of the bar shows the header in its column", fmt.Sprintf(`!!document.querySelector(%q + ".flash")`, head("review")),
		chromedp.Click(chromedp.CSS(head("review")+" .group-seg.s-review")))

	// The segment's press area is 24px tall and stops at the title, and its
	// focus ring isn't clipped by the bar.
	pressArea := fmt.Sprintf(`(() => {
		const card = document.querySelector(%q), seg = card.querySelector(".group-seg"), s = seg.getBoundingClientRect();
		const title = card.querySelector(".parent-toggle"), t = title.getBoundingClientRect(), x = s.left + 20;
		const at = (y) => document.elementFromPoint(x, y);
		return at(s.top - 8.5) === seg && at(s.top + 14.5) === seg && title.contains(at(t.bottom - 1));
	})()`, head("review"))
	b.waitJS("the segment's press area", pressArea)
	b.run("focus the title", fmt.Sprintf(`document.querySelector(%q).focus(); true`, head("review")+" .parent-toggle"))
	b.do("Tab to the segment", chromedp.KeyEvent(kb.Tab))
	b.waitJS("the segment's focus ring", fmt.Sprintf(`(() => {
		const seg = document.querySelector(%q);
		return document.activeElement === seg && seg.matches(":focus-visible") && getComputedStyle(seg).outlineStyle === "solid" &&
			getComputedStyle(seg.parentElement).overflow === "visible";
	})()`, head("review")+" .group-seg"))
	b.waitJS("the highlight gone", `!document.querySelector(".parent-card.flash")`)
	shot(b, "group-bar-focus")

	// The bar's counts are in words under it too, not by colour alone.
	counts := fmt.Sprintf(`(() => {
		const card = document.querySelector(%q), text = card.querySelector(".group-bar-text"), r = text.getBoundingClientRect();
		return text.textContent === "2 in review" && r.height > 0 && r.top >= card.querySelector(".group-bar").getBoundingClientRect().bottom &&
			r.bottom <= card.getBoundingClientRect().bottom;
	})()`, head("review"))
	b.waitJS("the bar's counts in words", counts)

	// A phone: the header in its column, opening and closing with a tap.
	b.do("a phone's screen", chromedp.EmulateViewport(390, 844, chromedp.EmulatePortrait, chromedp.EmulateMobile, chromedp.EmulateTouch))
	b.until("the review lane", `document.querySelector('#board .col[data-lane="review"]')?.offsetWidth > 0`, chromedp.Click(chromedp.CSS(`.lane-tab[data-lane="review"]`)))
	b.waitJS("the header fits the screen", fmt.Sprintf(`(() => { const r = document.querySelector(%q).getBoundingClientRect(); return r.width > 0 && r.right <= innerWidth; })()`, head("review")))
	b.waitJS("the bar's counts in words on a phone", counts)
	shot(b, "group-bar-phone")
	b.until("tap closes it", fmt.Sprintf(`!document.querySelector(%q)`, cardSel(a)), chromedp.Click(chromedp.CSS(head("review")+" .parent-toggle")))
	b.waitJS("closed, the column still counts its tasks", `document.querySelector('.lane-tab[data-lane="review"] .n')?.textContent === "2"`)
	b.do("a wide screen", chromedp.EmulateReset())

	// ⋯ → Ungroup: its tasks stand alone, the parent goes.
	b.until("open its menu", `!!document.querySelector(".pop-menu")`, chromedp.Click(chromedp.CSS(cardSel(parent.ID)+" .parent-menu")))
	b.clickText(".pop-menu [role=menuitem] .menu-label", "Ungroup")
	b.waitJS("ungrouped", fmt.Sprintf(`!document.querySelector(%q) && !!document.querySelector(%q)`, cardSel(parent.ID), cardSel(a)))
	if got := parentOf(a); got != "" {
		t.Fatalf("Alpha's parent after Ungroup: %q", got)
	}
}

// On the all-projects board's mixed view, a draft dropped among another
// project's group is only reordered: it isn't offered that group, which the
// server would refuse.
func TestBrowserAllBoardDropInOtherProjectsGroup(t *testing.T) {
	endToEnd(t)
	chrome := needChrome(t)
	h := startRunnerHub(t)
	api := h.api
	var shop struct{ ID string }
	api.must("POST", "/api/projects", map[string]any{"name": "shop", "remote_url": "https://example.com/shop.git", "runs_on": []string{"any"}}, http.StatusCreated, &shop)
	draft := func(pid, title string) string {
		var td struct{ ID string }
		api.must("POST", "/api/projects/"+pid+"/todos", map[string]any{"title": title, "prompt": "Stay a draft", "priority": 5}, http.StatusCreated, &td)
		return td.ID
	}
	one, two, other := draft(h.project.ID, "One"), draft(h.project.ID, "Two"), draft(shop.ID, "Other")
	var parent struct{ ID string }
	api.must("POST", "/api/projects/"+h.project.ID+"/parents", map[string]any{"title": "Login fixes", "ids": []string{one, two}}, http.StatusCreated, &parent)

	b := newBrowser(t, chrome)
	b.signIn(h)
	b.do("open All projects", chromedp.Navigate(h.base+"/all"))
	b.waitCard(other, "draft")
	b.until("open the group", fmt.Sprintf(`!!document.querySelector(%q)`, cardSel(two)), chromedp.Click(chromedp.CSS(cardSel(parent.ID)+" .parent-toggle")))
	b.waitJS("the cards settled", `document.getAnimations().every((a) => a.playState !== "running")`)
	b.run("note parent changes", noteParentPUTs)
	b.run("drop Other between One and Two", dragJS+fmt.Sprintf(`
		const src = document.querySelector(%q), r = src.getBoundingClientRect();
		fire("pointerdown", r.left + 60, r.top + 20, src);
		fire("pointermove", r.left + 70, r.top + 26);
		const t = document.querySelector(%q).getBoundingClientRect();
		fire("pointermove", t.left + 80, t.bottom - 3);
		window.e2e = { between: document.querySelector(".drop-slot").nextElementSibling?.dataset.id === %q };
		fire("pointerup", t.left + 80, t.bottom - 3);
		true`, cardSel(other), cardSel(one), two))
	b.waitJS("the gap was in the group", `window.e2e.between`)
	// The parent would be sent once its new place is saved.
	b.run("wait for a late request", `window.waited = false; setTimeout(() => { window.waited = true; }, 1000); true`)
	b.waitJS("no parent asked for", `window.waited && window.parentPUTs.length === 0`)
	b.waitJS("Other on its own", fmt.Sprintf(`!!document.querySelector(%q) && !document.querySelector(%q).closest("li.child-item")`, cardSel(other), cardSel(other)))
}
