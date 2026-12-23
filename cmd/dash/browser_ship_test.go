package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"
)

// Ship, against a real hub and runner: the row's Ship… opens the pane at the
// next step without shipping, whose button says what it does; one click tags
// the commit on origin (a bare repository on disk) and deploys it to
// staging (a script that waits for a file), and the page moves on from
// Deploying to live, with Promote next. Not allowed, the button is disabled
// and says why; the whole form is under Edit version and notes, with Tag
// only. Only that the changes are ready is made up here: the project has no
// GitHub builds, so GET /api/releases's answer gets Ship as its next step
// until a deploy is on its way.
func TestBrowserShip(t *testing.T) {
	endToEnd(t)
	chrome := needChrome(t)
	h := startRunnerHub(t)
	pid := h.project.ID
	gate := filepath.Join(t.TempDir(), "go")
	h.api.must("PATCH", "/api/projects/"+pid, map[string]any{"environments": []map[string]any{
		{"name": "staging", "deploy_command": `echo shipping $DASH_TAG; until [ -e "` + gate + `" ]; do sleep 0.1; done`},
		{"name": "production", "deploy_command": "echo production", "source": "promote", "promote_from": "staging"},
	}}, http.StatusOK, nil)
	git := func(args ...string) string {
		t.Helper()
		return strings.TrimSpace(run(t, "", h.gitEnv, "git", append([]string{"--git-dir", h.origin}, args...)...))
	}
	git("tag", "1.0.0", "main")
	next := git("commit-tree", "main^{tree}", "-p", "main", "-m", "Add login")
	git("update-ref", "refs/heads/main", next)

	ship, err := json.Marshal(map[string]any{"kind": "ship", "environment": "staging", "from": "1.0.0", "version": "1.0.1", "commit": next})
	if err != nil {
		t.Fatal(err)
	}
	stub := fmt.Sprintf(`(() => {
		const real = window.fetch;
		window.e2eShip = %s;
		window.e2eTags = [];
		window.fetch = async (u, o) => {
			const tags = String(u).endsWith("/tags") && o?.method === "POST";
			if (tags) window.e2eTags.push(o.body);
			const res = await real(u, o);
			if (tags && res.ok) window.e2eShip = null;
			if (!String(u).endsWith("/api/releases") || !window.e2eShip) return res;
			const out = await res.json(), p = out.projects.find((x) => x.project_id === %q);
			if (p && !p.environments.some((e) => ["deploying", "waiting_build"].includes(e.state))) {
				Object.assign(p, { build: { state: "passed", sha: window.e2eShip.commit }, unreleased: { tag: "1.0.0", counted: true, commits: 1 }, next_action: window.e2eShip });
			}
			return new Response(JSON.stringify(out), { status: 200, headers: { "Content-Type": "application/json" } });
		};
	})();`, ship, pid)

	b := newBrowser(t, chrome)
	b.do("make the changes ready", chromedp.Func(func(ctx context.Context, tg *chromedp.Target) error {
		_, err := cdp.Call(ctx, tg, page.AddScriptToEvaluateOnNewDocument, page.AddScriptToEvaluateOnNewDocumentParams{Source: stub})
		return err
	}))
	b.signIn(h)
	b.do("a wide screen", chromedp.EmulateViewport(1440, 900))
	b.do("open /releases", chromedp.Navigate(h.base+"/releases"))
	rowMain, main := `document.querySelector("#releases-list .rel-main")`, `document.querySelector("#rd-next .rel-main")`
	b.waitJS("Ship… in the list", rowMain+`?.textContent === "Ship…"`)
	b.do("Ship…, from the keyboard", chromedp.Focus(chromedp.CSS(`#releases-list .rel-main`)), chromedp.KeyEvent(kb.Enter))
	b.waitJS("the pane, at the next step", `!document.querySelector("#release-detail").hidden && document.activeElement?.id === "rd-next" && `+main+`?.textContent === "Ship 1.0.1 to staging"`)
	b.do("Enter again", chromedp.KeyEvent(kb.Enter))
	b.waitJS("it says what it does", `document.querySelector("#rd-next .rel-text").textContent === "Tag 1 change as 1.0.1, wait for the release build, then deploy it to staging."`)
	shot(b, "ship-wide")

	// What the server says of the caller and the environment.
	reread := func(what, js string) {
		t.Helper()
		b.run(what, js+`; true`)
		h.api.must("PATCH", "/api/projects/"+pid, map[string]any{"name": "app"}, http.StatusOK, nil) // its event has the page read the list again
	}
	reread("someone who may not", `window.e2eShip.blocked = "only admins of the org may deploy to staging"`)
	b.waitJS("disabled, with why", main+`.disabled && document.querySelector("#rd-next-why").textContent === "Only admins of the org may deploy to staging."`)
	shot(b, "ship-blocked")
	reread("one that needs an approval", `delete window.e2eShip.blocked; window.e2eShip.approvers = "an admin (or owner)"`)
	b.waitJS("who approves it", `!`+main+`.disabled && document.querySelector("#rd-next-why").textContent === "Needs approval from an admin (or owner) before it deploys to staging."`)
	shot(b, "ship-approval")
	reread("back to none", `delete window.e2eShip.approvers`)
	b.waitJS("no more", `document.querySelector("#rd-next-why").hidden`)

	// The whole form: its button does the same, and it can only tag.
	ok := `document.querySelector("#rr-ok")`
	b.until("Edit version and notes", `document.querySelector("#rd-release").open`, chromedp.Click(chromedp.CSS(`#rd-next .link`)))
	b.waitJS("the same button, and Tag only", ok+`.textContent === "Ship 1.0.1 to staging" && !`+ok+`.disabled && !document.querySelector("#rr-tag").hidden`)
	shot(b, "ship-form")
	b.run("tick Pre-release", `document.querySelector("#rr-fields input[name=pre]").click(); true`)
	b.waitJS("staging takes no pre-release: it only tags", ok+`.textContent === "Release 1.0.1-rc.1" && document.querySelector("#rr-tag").hidden`)
	b.run("press Ship above with the form changed", main+`.click(); true`)
	b.waitJS("it doesn't pass the form by", `document.querySelector(".toast")?.textContent.includes("You changed the version")`)
	b.run("untick it", `document.querySelector("#rr-fields input[name=pre]").click(); document.querySelectorAll("#toasts .toast-close").forEach((x) => x.click()); true`)
	b.waitJS("nothing was tagged yet", `window.e2eTags.length === 0 && `+ok+`.textContent === "Ship 1.0.1 to staging"`)

	// A phone: all of it fits.
	b.do("a phone", chromedp.EmulateViewport(390, 844, chromedp.EmulatePortrait, chromedp.EmulateMobile, chromedp.EmulateTouch))
	b.waitJS("nothing wider than the screen", `document.querySelector("#rd-body").scrollWidth <= innerWidth && [`+main+`, `+ok+`, document.querySelector("#rr-tag")].every((e) => e.offsetWidth > 0 && e.getBoundingClientRect().right <= innerWidth)`)
	b.run("to the next step", `document.querySelector("#rd-next").scrollIntoView({ block: "start" }); true`)
	shot(b, "ship-phone")
	b.do("a wide screen again", chromedp.EmulateViewport(1440, 900))

	// Ship: twice at once, as a double click would.
	b.run("ship it", `(() => { const x = `+main+`; x.click(); x.click(); return true; })()`)
	b.waitJS("deploying", `document.querySelector("#rd-next .rel-text").textContent === "Deploying 1.0.1 to staging" && !`+main)
	b.waitJS("in the list too", `document.querySelector("#releases-list .rel-text").textContent === "Deploying 1.0.1 to staging"`)
	b.waitJS("one request, for what the button said", fmt.Sprintf(`window.e2eTags.length === 1 && window.e2eTags[0] === JSON.stringify({ sha: %q, version: "1.0.1", ship_to: "staging" })`, next))
	shot(b, "ship-deploying")
	if got := git("rev-parse", "1.0.1^{commit}"); got != next {
		t.Fatalf("origin's 1.0.1 is %s, want %s", got, next)
	}
	if err := os.WriteFile(gate, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	b.waitJS("live on staging, Promote next", `document.querySelector("#rd-live-list li").textContent.startsWith("staging1.0.1") && `+main+`?.textContent === "Promote to production"`)
	shot(b, "ship-live")
	if got := git("tag", "-l"); got != "1.0.0\n1.0.1" {
		t.Fatalf("tags on origin: %q", got)
	}
}
