package main

import (
	"fmt"
	"net/http"
	"testing"

	"github.com/chromedp/chromedp"
)

// On a phone the page scrolls down a lane, not the column: a redraw of the
// board (a task added elsewhere) leaves the card at the top of the screen
// where it was, instead of moving the page (it moved ~400px: the redrawn lane
// tabs lost the browser's scroll anchor, and scrollIntoView on the sticky
// chosen tab scrolled the page).
func TestBrowserPhoneBoardKeepsScroll(t *testing.T) {
	endToEnd(t)
	chrome := needChrome(t)
	h := startRunnerHub(t)
	api, pid := h.api, h.project.ID
	const drafts = 60
	for i := range drafts {
		api.must("POST", "/api/projects/"+pid+"/todos", map[string]any{"title": fmt.Sprintf("Draft %d", i), "prompt": "Stay a draft"}, http.StatusCreated, nil)
	}

	b := newBrowser(t, chrome)
	b.do("a phone", chromedp.EmulateViewport(390, 844, chromedp.EmulatePortrait, chromedp.EmulateMobile, chromedp.EmulateTouch))
	b.signIn(h)
	b.until("show Drafts", fmt.Sprintf(`document.querySelector("#board .col.active")?.dataset.lane === "draft" && document.querySelectorAll("#board .col.active .todo").length >= %d`, drafts),
		chromedp.Click(chromedp.CSS(`.lane-tab[data-lane=draft]`)))
	b.run("scroll down the lane", `scrollTo(0, 2000); scrollY > 1500`)
	// The cards skipped off screen (content-visibility) take their real size
	// a frame or two after the scroll, and the browser's scroll anchoring then
	// moves the page by a few dozen pixels: note the card only once it stays.
	b.waitJS("the card at the top, where it stays", `(() => {
		const head = document.querySelector("#board-head").getBoundingClientRect().bottom;
		const c = [...document.querySelectorAll("#board .col.active .todo")].find((e) => e.getBoundingClientRect().top >= head);
		const prev = window.e2e;
		window.e2e = c && { id: c.dataset.id, top: c.getBoundingClientRect().top, y: scrollY, cards: document.querySelectorAll("#board .todo").length };
		return scrollY > 1500 && !!prev && !!e2e && prev.id === e2e.id && prev.top === e2e.top && prev.y === e2e.y;
	})()`)

	// A new draft redraws the board, and goes above the card.
	api.must("POST", "/api/projects/"+pid+"/todos", map[string]any{"title": "One more draft", "prompt": "Stay a draft"}, http.StatusCreated, nil)
	b.waitJS("the card where it was after the redraw", `(() => {
		if (document.querySelectorAll("#board .todo").length <= e2e.cards) return false;
		const c = document.querySelector('#board .todo[data-id="' + e2e.id + '"]');
		return !!c && Math.abs(c.getBoundingClientRect().top - e2e.top) < 2;
	})()`)
}

// Approving a card at the end of a lane leaves the cards above it where they
// were: the lane is a card shorter, and the page (a phone) or the column (a
// desktop) would otherwise scroll back by that much under the pointer.
func TestBrowserBoardKeepsScrollOnApprove(t *testing.T) {
	endToEnd(t)
	chrome := needChrome(t)
	h := startRunnerHub(t)
	api, pid := h.api, h.project.ID
	const n = 12
	ids := make([]string, n)
	for i := range n {
		var rv struct{ ID string }
		api.must("POST", "/api/projects/"+pid+"/todos", map[string]any{"title": fmt.Sprintf("Add a done file %d", i), "prompt": "add a done file", "enqueue": true}, http.StatusCreated, &rv)
		ids[i] = rv.ID
	}
	for _, id := range ids {
		waitStatus(t, api, "/api/todos/"+id, "review", nil)
	}

	b := newBrowser(t, chrome)
	// e2e: the cards in view before the approve, and the one approved (the
	// last but one of them, so cards above and below it are in view).
	const note = `(() => {
		const head = document.querySelector("#board-head").getBoundingClientRect().bottom;
		const cards = [...document.querySelectorAll("#board .col[data-lane=review] .todo[data-id]")]
			.map((e) => ({ id: e.dataset.id, top: e.getBoundingClientRect().top, bottom: e.getBoundingClientRect().bottom }))
			.filter((c) => c.bottom > head && c.top < innerHeight);
		const prev = window.e2e, key = JSON.stringify(cards);
		window.e2e = { key, cards, pick: cards[cards.length - 2]?.id };
		return cards.length >= 3 && prev?.key === key;
	})()`
	const approve = `document.querySelector('#board .todo[data-id="' + e2e.pick + '"] .approve-chip').click(); true`
	// Within a few pixels: cards off screen take their real size a frame or two
	// after a redraw, which moves the rest by a pixel or two. A card is ~130px.
	const stays = `(() => {
		const at = (id) => document.querySelector('#board .col[data-lane=review] .todo[data-id="' + id + '"]')?.getBoundingClientRect().top;
		const above = e2e.cards.slice(0, e2e.cards.findIndex((c) => c.id === e2e.pick));
		return at(e2e.pick) === undefined && above.length > 0 && above.every((c) => Math.abs(at(c.id) - c.top) < 8);
	})()`

	b.do("a phone", chromedp.EmulateViewport(390, 844, chromedp.EmulatePortrait, chromedp.EmulateMobile, chromedp.EmulateTouch))
	b.signIn(h)
	b.until("show Review", fmt.Sprintf(`document.querySelector("#board .col.active")?.dataset.lane === "review" && document.querySelectorAll("#board .col.active .todo").length >= %d`, n),
		chromedp.Click(chromedp.CSS(`.lane-tab[data-lane=review]`)))
	b.run("scroll to the end of the lane", `scrollTo(0, 1e6); scrollY > 300`)
	b.waitJS("the cards in view, where they stay", note)
	b.run("approve a card", approve)
	b.waitJS("the cards above where they were (the page)", stays)
	b.run("scroll back up", `scrollTo(0, 0); true`)
	b.waitJS("the held height given back", `scrollY === 0 && !document.querySelector("#board").style.minHeight`)

	b.do("a desktop", chromedp.EmulateViewport(1280, 700))
	b.waitJS("columns", `getComputedStyle(document.querySelector("#board .col[data-lane=review] .col-body")).overflowY === "auto"`)
	b.run("scroll to the end of the column", `(() => { const c = document.querySelector("#board .col[data-lane=review] .col-body"); c.scrollTop = 1e6; return c.scrollTop > 300; })()`)
	b.waitJS("the cards in view, where they stay", note)
	b.run("approve a card", approve)
	b.waitJS("the cards above where they were (the column)", stays)
}
