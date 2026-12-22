package main

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"
	"github.com/klahr/dash/internal/testbin"
)

// fakeGhForRunner is a gh, alone in a new directory for $PATH, signed in as
// alice, in the organizations acme, empty-org (no repositories) and zeta
// (where she can't create repositories). It creates repositories by
// remembering them, and logs its calls to log. With fail, every call fails
// as a gh whose login expired does.
func fakeGhForRunner(t *testing.T, fail bool) (dir, log string) {
	t.Helper()
	dir = t.TempDir()
	log = filepath.Join(dir, "calls")
	failing := ""
	if fail {
		failing = `echo "HTTP 401: Bad credentials (https://api.github.com/user)" >&2; exit 1`
	}
	testbin.Write(t, filepath.Join(dir, testbin.Exe("gh")), `#!/bin/sh
echo "$*" >> `+log+`
`+failing+`
made=`+dir+`/made-$(echo "$3" | tr / _)
case "$*" in
  "api user --jq .login") echo alice ;;
  "api graphql"*) echo '{"data":{"viewer":{"organizations":{"nodes":[{"login":"zeta","viewerCanCreateRepositories":false},{"login":"acme","viewerCanCreateRepositories":true},{"login":"empty-org","viewerCanCreateRepositories":true}]}}}}' ;;
  "repo view "*" --json nameWithOwner,url")
    if [ -f "$made" ]; then echo "{\"nameWithOwner\":\"$3\",\"url\":\"https://github.com/$3\"}"; else echo "GraphQL: Could not resolve to a Repository" >&2; exit 1; fi ;;
  "repo create "*) touch "$made"; echo "https://github.com/$3" ;;
  *) echo "unexpected: $*" >&2; exit 1 ;;
esac
`)
	return dir, log
}

// Add project → New GitHub repository: the Owner picker lists gh's user,
// then their organizations (one with no repositories too; one where they
// can't create, marked and not pickable). An owner/name typed in the name
// moves the owner to the picker; an unknown owner is refused. The repository
// is created in the picked owner (kept for next time), on a wide screen and
// a phone's. Another runner whose gh can't list the owners says so, and a
// name can still be typed.
func TestBrowserNewGitHubRepoOwner(t *testing.T) {
	// Not endToEnd: t.Setenv below can't be in a parallel test.
	if testing.Short() {
		t.Skip("end-to-end: builds and runs dash (skipped with -short)")
	}
	chrome := needChrome(t)
	ghDir, ghLog := fakeGhForRunner(t, false)
	// The runners find this gh first, never one signed in on this computer.
	t.Setenv("PATH", ghDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	h := startRunnerHub(t)
	b := newBrowser(t, chrome)
	b.signIn(h)
	shot := func(name string) {
		if dir := os.Getenv("DASH_TEST_SHOTS"); dir != "" {
			buf, err := chromedp.Run(b.ctx, chromedp.FullScreenshot(90))
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, name+".jpg"), buf, 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	js := func(what, expr string) {
		if _, err := chromedp.Run(b.ctx, chromedp.Evaluate[bool](expr)); err != nil {
			b.fail(what, err)
		}
	}
	setName := func(v string) {
		js("type "+v, fmt.Sprintf(`(() => { const i = document.querySelector("#new-project").github; i.value = %q; return i.dispatchEvent(new Event("input")); })()`, v))
	}
	pick := func(sel, v string) {
		js("pick "+v, fmt.Sprintf(`(() => { const s = document.querySelector(%q); s.value = %q; return s.dispatchEvent(new Event("change")); })()`, sel, v))
	}
	openCreate := func() {
		b.until("open Add project", `document.querySelector("#new-project-sheet").open`, chromedp.Click(chromedp.ID("side-new-project")))
		b.until("choose New GitHub repository", `document.querySelector("#new-project-nav [data-rail=create]").getAttribute("aria-current") === "true"`,
			chromedp.Click(chromedp.CSS(`#new-project-nav [data-rail=create]`)))
		// It runs on runners labelled elsewhere, which laptop isn't: nothing
		// clones the new repository (which isn't on GitHub at all).
		js("runs on elsewhere", `(() => { const i = document.querySelector("#new-project").runs_on; i.value = "elsewhere"; return i.dispatchEvent(new Event("input")); })()`)
	}
	const owners = `[...document.querySelector("#new-project-owner").options].map((o) => o.textContent + (o.disabled ? "!" : "")).join()`
	const hint = `document.querySelector("#new-project-github-hint").textContent`
	const where = `document.querySelector("#new-project-where").textContent`

	openCreate()
	b.waitJS("the owners, the user first", owners+` === "alice (you),acme,empty-org,zeta (can't create repositories)!" && document.querySelector("#new-project-owner").value === "alice"`)
	shot("newrepo-wide")
	setName("acme/new")
	b.waitJS("the owner moved to the picker", `document.querySelector("#new-project-owner").value === "acme" && document.querySelector("#new-project").github.value === "new" && `+hint+`.includes("private repository in acme")`)
	setName("nobody/new")
	b.waitJS("an unknown owner refused", where+`.includes("nobody isn't alice or one of their organizations") && document.querySelector("#new-project-go").disabled`)
	setName("zeta/new")
	b.waitJS("an org she can't create in refused", where+`.includes("doesn't let alice create repositories in zeta") && document.querySelector("#new-project-go").disabled`)
	setName("new")
	b.until("create acme/new", `!document.querySelector("#new-project-sheet").open`, chromedp.Click(chromedp.CSS(`#new-project-go:not(:disabled)`)))
	if calls, _ := os.ReadFile(ghLog); !strings.Contains(string(calls), "repo create acme/new --private\n") {
		t.Errorf("gh calls:\n%s", calls)
	}

	// Next time acme is picked again; this time in her own account, on a phone.
	openCreate()
	b.do("a phone's screen", chromedp.EmulateViewport(390, 844, chromedp.EmulatePortrait, chromedp.EmulateMobile, chromedp.EmulateTouch))
	b.waitJS("the owner picked last time", `document.querySelector("#new-project-owner").value === "acme"`)
	b.waitJS("the owner and name fit the phone", `(() => { const r = document.querySelector(".np-gh-new").getBoundingClientRect(); return r.width > 0 && r.right <= 390; })()`)
	pick("#new-project-owner", "alice")
	setName("mine")
	b.waitJS("in her own account", hint+`.includes("private repository in alice")`)
	shot("newrepo-phone")
	b.until("create alice/mine", `!document.querySelector("#new-project-sheet").open`, chromedp.Click(chromedp.CSS(`#new-project-go:not(:disabled)`)))
	if calls, _ := os.ReadFile(ghLog); !strings.Contains(string(calls), "repo create alice/mine --private\n") {
		t.Errorf("gh calls:\n%s", calls)
	}

	// The sheet closed while it adds one: the project shown stays, with the
	// sheet open in it, and the toast's Open goes to the new one.
	b.do("a wide screen", chromedp.EmulateViewport(1600, 1000))
	const shown = `localStorage.getItem("dash.project")`
	js("hold the adding", `(() => {
		const real = window.fetch;
		window.shownBefore = `+shown+`;
		window.fetch = async (url, o) => {
			if (o?.method === "POST" && String(url).endsWith("/api/projects")) await new Promise((ok) => { window.letAdd = ok; });
			return real(url, o);
		};
		return true;
	})()`)
	openCreate()
	b.waitJS("the owners listed", `document.querySelector("#new-project-owner").value !== ""`)
	setName("later")
	b.until("create alice/later", `!!window.letAdd`, chromedp.Click(chromedp.CSS(`#new-project-go:not(:disabled)`)))
	b.until("close the sheet meanwhile", `!document.querySelector("#new-project-sheet").open`, chromedp.KeyEvent(kb.Escape))
	js("open a form", `(() => { document.querySelector("#quick-sheet").showModal(); window.letAdd(); return true; })()`)
	const openToast = `[...document.querySelectorAll("#toasts .toast")].find((t) => t.textContent.includes("Created later"))?.querySelector(".toast-action")`
	b.waitJS("a toast with Open", openToast+`?.textContent === "Open"`)
	b.waitJS("the project and its form stay", shown+` === window.shownBefore && document.querySelector("#quick-sheet").open`)
	js("Open", `(() => { document.querySelector("#quick-sheet").close(); `+openToast+`.click(); return true; })()`)
	b.waitJS("the new project shown", shown+` !== window.shownBefore`)

	// A second runner of hers, whose gh can't list the owners.
	badDir, _ := fakeGhForRunner(t, true)
	env := append([]string{}, h.runnerEnv...)
	for i, e := range env {
		if p, ok := strings.CutPrefix(e, "PATH="); ok {
			env[i] = "PATH=" + badDir + string(os.PathListSeparator) + p
		}
	}
	dir := procsTempDir(t)
	var code struct{ Code string }
	h.api.must("POST", "/api/runners/codes", map[string]any{}, http.StatusOK, &code)
	desk := startDash(t, h.dash, env, "runner", "-data", filepath.Join(dir, "data"), "-projects", filepath.Join(dir, "projects"),
		"-name", "desk", "-env", filepath.Join(dir, "none.env"), "--server", h.base, "--code", code.Code)
	waitFor(t, desk, "the second runner to come online", func() bool {
		var rs struct {
			Runners []struct {
				Name   string
				Online bool
			}
		}
		h.api.must("GET", "/api/runners", nil, http.StatusOK, &rs)
		for _, r := range rs.Runners {
			if r.Name == "desk" && r.Online {
				return true
			}
		}
		return false
	})
	b.do("a wide screen", chromedp.EmulateViewport(1600, 1000))
	b.reload()
	openCreate()
	b.do("a phone's screen", chromedp.EmulateViewport(390, 844, chromedp.EmulatePortrait, chromedp.EmulateMobile, chromedp.EmulateTouch))
	pick("#new-project select[name=machine]", "desk")
	b.waitJS("the error, the picker hidden", `document.querySelector("#new-project-owner-note").textContent.includes("Bad credentials") && document.querySelector(".np-owner").hidden`)
	setName("acme/other")
	b.waitJS("a name can still be typed", `!document.querySelector("#new-project-go").disabled && `+hint+`.includes("repository in acme")`)
	shot("newrepo-error-phone")
	pick("#new-project select[name=machine]", "laptop")
	b.waitJS("laptop's owners again", `!document.querySelector(".np-owner").hidden && document.querySelector("#new-project-owner-note").hidden && document.querySelector("#new-project").github.value === "other" && document.querySelector("#new-project-owner").value === "acme"`)
}
