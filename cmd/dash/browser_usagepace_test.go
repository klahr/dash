package main

import (
	"testing"

	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"
)

// The usage sheet redraws every second, but leaves alone a pace field whose
// error shows (the number stays, to be fixed) or whose save is on its way.
func TestBrowserUsagePaceFieldsKept(t *testing.T) {
	chrome := needChrome(t)
	h := startRunnerHub(t)
	b := newBrowser(t, chrome)
	b.signIn(h)

	b.waitJS("the pace's requests answered here", `(() => {
		window.pace = { follow: true, parallel: 2, max_parallel: 5 };
		window.puts = [];
		const usage = () => ({ known: true, windows: [], pace: { ...pace } });
		const real = window.fetch;
		window.fetch = async (u, o) => {
			const path = new URL(u, location.href).pathname;
			if (path !== "/api/usage" && path !== "/api/queue/pace") return real(u, o);
			if (path === "/api/queue/pace") {
				const req = JSON.parse(o.body);
				puts.push(req);
				if (window.slow) await new Promise((done) => { window.land = done; });
				Object.assign(pace, req);
			}
			return new Response(JSON.stringify(usage()), { status: 200, headers: { "Content-Type": "application/json" } });
		};
		window.max = document.querySelector("#pace-max");
		window.follow = document.querySelector("#pace-follow");
		window.errs = () => document.querySelectorAll("#usage-sheet .field-error").length;
		// ticked is true once the sheet has redrawn: a tick puts the reason back.
		window.mark = () => { document.querySelector("#usage-reason").textContent = "?"; return true; };
		window.ticked = () => document.querySelector("#usage-reason").textContent !== "?";
		import("/app/usage.js").then((m) => { m.setUsage(usage()); m.openUsage(); });
		return true;
	})()`)
	b.waitJS("the sheet with the saved number", `document.querySelector("#usage-sheet").open && max.value === "5"`)
	redrawn := func() {
		t.Helper()
		b.waitJS("mark the sheet", `mark()`)
		b.waitJS("the sheet redrawn", `ticked()`)
	}
	enter := func(number string) {
		t.Helper()
		b.waitJS("the number selected", `(max.focus(), max.select(), document.activeElement === max)`)
		b.do("enter "+number, chromedp.SendKeys(`#pace-max`, number+kb.Tab))
	}

	enter("100")
	b.waitJS("the error", `errs() === 1 && document.activeElement !== max`)
	redrawn()
	b.waitJS("the number kept with its error", `max.value === "100" && errs() === 1 && puts.length === 0`)

	// The checkbox still saves, with the number saved before, and keeps what
	// was picked while that takes a while.
	b.waitJS("turn it off, slowly", `(window.slow = true, follow.click(), true)`)
	b.waitJS("the save on its way", `!!window.land`)
	redrawn()
	b.waitJS("still off", `!follow.checked && pace.follow`)
	b.waitJS("the save lands", `(window.slow = false, land(), true)`)
	b.waitJS("off, and the hidden number's error gone", `!pace.follow && !follow.checked && errs() === 0 && puts.length === 1 && puts[0].max_parallel === 5`)
	b.waitJS("turn it on", `(follow.click(), true)`)
	b.waitJS("on, with the saved number", `pace.follow && follow.checked && max.value === "5" && !document.querySelector("#pace-max-row").hidden`)

	// Fixed, it saves and the error goes.
	enter("100")
	b.waitJS("the error again", `errs() === 1`)
	enter("8")
	b.waitJS("saved", `pace.max_parallel === 8 && errs() === 0 && max.value === "8"`)
}
