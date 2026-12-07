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
