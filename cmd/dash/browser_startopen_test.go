package main

import (
	"context"
	"testing"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/chromedp"
)

// A pane opened while the page still loads stays open: the router starts once
// the first project is in, and the URL it then applies, the one the page was
// opened at, doesn't name the pane. The project's permissions, which the
// router waits for, are held here until the pane is open.
func TestBrowserPaneOpenedWhileLoading(t *testing.T) {
	endToEnd(t)
	chrome := needChrome(t)
	h := startRunnerHub(t)
	b := newBrowser(t, chrome)
	b.signIn(h)
	b.do("hold the project's permissions", chromedp.Func(func(ctx context.Context, tg *chromedp.Target) error {
		_, err := cdp.Call(ctx, tg, page.AddScriptToEvaluateOnNewDocument, page.AddScriptToEvaluateOnNewDocumentParams{Source: `(() => {
			const real = window.fetch, held = new Promise((go) => { window.e2eRelease = go; });
			window.fetch = async (u, o) => {
				if (String(u).includes("/api/permissions?")) { window.e2eHeld = true; await held; }
				if (!String(u).endsWith("/api/releases")) return real(u, o);
				return new Response(JSON.stringify({ projects: [{ project_id: "` + h.project.ID + `", name: "app", branch: "main",
					build: { state: "passed", at: "2026-12-02T09:00:00Z" }, unreleased: { tag: "1.4.0", commits: 3 }, environments: [],
					next_action: { kind: "release", from: "1.4.0" } }] }), { status: 200, headers: { "Content-Type": "application/json" } });
			};
		})();`})
		return err
	}))
	b.do("open /releases", chromedp.Navigate(h.base+"/releases"))
	b.waitJS("the row, with the page still loading", `window.e2eHeld && !!document.querySelector("#releases-table tbody tr .rel-open") && !history.state?.dash`)
	b.run("open it", `document.querySelector("#releases-table tbody tr .rel-open").click(); true`)
	b.waitJS("the pane", `!document.querySelector("#release-detail").hidden`)
	b.run("let the page load", `window.e2eRelease(); true`)
	b.waitJS("the router started", `!!history.state?.dash`)
	// A pane that closes is hidden once its closing animation has run.
	b.waitJS("the pane still open", `new Promise((done) => setTimeout(() => done(true), 400)).then(() =>
		!document.querySelector("#release-detail").hidden && location.pathname === "/releases/`+h.project.ID+`")`)
	b.do("go back", chromedp.Click(chromedp.ID("rd-close")))
	b.waitJS("the list again", `document.querySelector("#release-detail").hidden && location.pathname === "/releases"`)
}
