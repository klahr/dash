package main

import (
	"testing"

	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"
)

// Saving one of a runner's settings redraws its page around the field being
// typed in by then: a half-typed threshold or label stays, with the focus,
// and a button reached with Tab keeps the focus too.
func TestBrowserRunnerSaveKeepsTyping(t *testing.T) {
	endToEnd(t)
	chrome := needChrome(t)
	h := startRunnerHub(t)
	b := newBrowser(t, chrome)
	b.signIn(h)

	const (
		percent  = `#runner-detail input[aria-label^="Warn below percent"]`
		gb       = `#runner-detail input[aria-label^="Warn below GB"]`
		label    = `#runner-detail .label-picker-input`
		parallel = `#runner-manage input[type=number]`
	)
	b.openStatus(`!!document.querySelector("#status-list .status-runner:not(.status-runner-more)")`)
	b.until("open the runner's page", `document.querySelector("#runners-sheet").open && !!document.querySelector('`+percent+`')`,
		chromedp.Click(chromedp.CSS(`#status-list .status-runner:not(.status-runner-more)`)))

	// The page as drawn now is marked; once the save has redrawn it, the
	// mark is gone.
	mark := `document.querySelector("#runner-detail .runner-head").dataset.old = "1";`
	const redrawn = `!document.querySelector("#runner-detail .runner-head").dataset.old`

	// The next field gets the focus and half a number before the first
	// one's save is back (both in one script, so always in that order).
	b.run("change a threshold and type in the next", mark+`
		const p = document.querySelector('`+percent+`'), g = document.querySelector('`+gb+`');
		p.focus(); p.value = "7"; p.dispatchEvent(new Event("change", { bubbles: true }));
		g.focus(); g.value = "4"; true;`)
	b.waitJS("the page redrawn around the threshold", redrawn+` && document.activeElement === document.querySelector('`+gb+`')
		&& document.activeElement.value === "4" && document.querySelector('`+percent+`').value === "7"`)

	b.run("change a threshold and type half a label", mark+`
		const p = document.querySelector('`+percent+`'), l = document.querySelector('`+label+`');
		p.value = "8"; p.dispatchEvent(new Event("change", { bubbles: true }));
		l.focus(); l.value = "hal"; true;`)
	b.waitJS("the page redrawn around the label", redrawn+` && document.activeElement === document.querySelector('`+label+`')
		&& document.activeElement.value === "hal" && document.querySelector('`+percent+`').value === "8"`)

	// Leaving the label saves it, and doesn't pull the focus back.
	b.run("leave the label for tasks at once", mark+`
		const n = document.querySelector('`+parallel+`'); n.focus(); n.value = "3"; true;`)
	b.waitJS("the page redrawn around tasks at once", redrawn+` && document.activeElement === document.querySelector('`+parallel+`')
		&& document.activeElement.value === "3" && document.querySelector("#runner-detail .label-chip")?.textContent === "hal"`)

	// Tab from tasks at once goes to Pause, which is drawn anew.
	b.run("type tasks at once", mark+`document.querySelector('`+parallel+`').select(); true;`)
	b.do("type and Tab on", chromedp.KeyEvent("2"+kb.Tab))
	b.waitJS("the focus on Pause", redrawn+` && document.activeElement?.dataset.focus === "paused" && document.querySelector('`+parallel+`').value === "2"`)
}
