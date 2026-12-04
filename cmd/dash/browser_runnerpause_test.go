package main

import (
	"net/http"
	"testing"
	"time"

	"github.com/chromedp/chromedp"
)

// A runner's Taking tasks switch in the status popover pauses and resumes it
// in place: the popover stays open, the focus stays on the switch, the line
// keeps its own click (the Runners sheet doesn't open), and the hub has the
// change. On a phone the switch is a usable touch target beside the line.
func TestBrowserRunnerPauseSwitch(t *testing.T) {
	endToEnd(t)
	chrome := needChrome(t)
	h := startRunnerHub(t)
	b := newBrowser(t, chrome)
	b.signIn(h)

	paused := func(want bool) {
		t.Helper()
		deadline := time.Now().Add(10 * time.Second)
		for {
			var list struct {
				Runners []struct {
					ID     string `json:"id"`
					Paused bool   `json:"paused"`
				} `json:"runners"`
			}
			h.api.must("GET", "/api/runners", nil, http.StatusOK, &list)
			if len(list.Runners) == 1 && list.Runners[0].Paused == want {
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("the runner's paused isn't %v: %+v", want, list.Runners)
			}
			time.Sleep(100 * time.Millisecond)
		}
	}

	const sw = `#status-list .status-runner-item > .status-runner-pause[role=switch]`
	b.openStatus(`document.querySelector(` + "`" + sw + "`" + `)?.getAttribute("aria-checked") === "true"`)
	b.waitJS("the switch is the line's sibling", `!document.querySelector("#status-list .status-runner .status-runner-pause")
		&& / taking tasks$/.test(document.querySelector(`+"`"+sw+"`"+`).getAttribute("aria-label"))
		&& /^Pause /.test(document.querySelector(`+"`"+sw+"`"+`).title)`)
	shot(b, "runner-pause-wide")

	b.until("pause the runner", `document.querySelector(`+"`"+sw+"`"+`)?.getAttribute("aria-checked") === "false"`, chromedp.Click(chromedp.CSS(sw)))
	paused(true)
	b.waitJS("paused in place", `document.querySelector("#status-pop").open && !document.querySelector("#runners-sheet").open
		&& document.activeElement?.matches(`+"`"+sw+"`"+`)
		&& /^Resume /.test(document.activeElement.title)
		&& [...document.querySelectorAll(".toast")].some((t) => t.textContent.includes("paused: it finishes what it runs and takes no new tasks"))
		&& document.querySelector("#status-list .status-runner-count")?.textContent === "Paused"`)

	b.until("resume the runner", `document.querySelector(`+"`"+sw+"`"+`)?.getAttribute("aria-checked") === "true"`, chromedp.Click(chromedp.CSS(sw)))
	paused(false)
	b.waitJS("resumed in place", `document.querySelector("#status-pop").open && !document.querySelector("#runners-sheet").open
		&& document.activeElement?.matches(`+"`"+sw+"`"+`)
		&& [...document.querySelectorAll(".toast")].some((t) => t.textContent.endsWith("takes tasks again"))`)

	phone := newBrowser(t, chrome)
	phone.signIn(h)
	phone.do("a phone's screen", chromedp.EmulateViewport(390, 844, chromedp.EmulatePortrait, chromedp.EmulateMobile, chromedp.EmulateTouch))
	phone.openStatus(`!!document.querySelector(` + "`" + sw + "`" + `)`)
	phone.waitJS("a usable switch beside the line", `(() => {
		const s = document.querySelector(`+"`"+sw+"`"+`).getBoundingClientRect();
		const l = document.querySelector("#status-list .status-runner-item > .status-runner").getBoundingClientRect();
		const list = document.querySelector("#status-list");
		return s.width >= 40 && s.height >= 30 && s.left >= l.right - 1 && Math.abs(s.top - l.top) < 2
			&& list.scrollWidth <= list.clientWidth + 1;
	})()`)
	shot(phone, "runner-pause-phone")
}
