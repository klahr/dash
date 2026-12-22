package main

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"

	"github.com/klahr/dash/internal/model"
)

// Project settings → Deploy: environments the hub refuses are kept when the
// sheet closes, with why and Finish; a member sees what they may not change
// read-only, with the reason, and adds only environments the hub takes.
//
// $DASH_TEST_SHOTS, if set, is a folder its screenshots are saved in.
func TestBrowserEnvironmentRights(t *testing.T) {
	endToEnd(t)
	chrome := needChrome(t)
	h := startRunnerHub(t)
	api, path := h.api, "/api/projects/"+h.project.ID
	api.must("PATCH", path, map[string]any{"environments": []map[string]any{
		{"name": "production", "deploy_command": "echo production", "url": "https://example.com"},
		{"name": "staging", "deploy_command": "echo staging", "settings_role": "member"},
	}}, http.StatusOK, nil)
	envs := func() []model.Environment {
		var p struct {
			Environments []model.Environment `json:"environments"`
		}
		api.must("GET", path, nil, http.StatusOK, &p)
		return p.Environments
	}

	const (
		open   = `document.querySelector("#settings-sheet").open`
		card   = `document.querySelectorAll("#settings-envs .env-edit")`
		addBtn = `document.querySelector("#settings-env-add")`
	)
	openDeploy := func(b *browser) {
		t.Helper()
		b.until("open the project menu", `document.querySelector("#project-menu").open`, chromedp.Click(chromedp.CSS(`#project-menu > summary`)))
		b.until("open the settings", open, chromedp.Click(chromedp.ID("pm-settings")))
		b.until("show Deploy", `document.querySelector("#settings-sheet-section-deploy").classList.contains("current")`,
			chromedp.Click(chromedp.ID("settings-sheet-rail-deploy")))
	}
	js := func(b *browser, what, expr string) {
		t.Helper()
		if _, err := chromedp.Run(b.ctx, chromedp.Evaluate[bool](`(() => { `+expr+`; return true; })()`)); err != nil {
			b.fail(what, err)
		}
	}
	closeSheet := func(b *browser) {
		t.Helper()
		b.until("close the settings", `!`+open+` && !new URLSearchParams(location.search).has("sheet")`, chromedp.KeyEvent(kb.Escape))
	}
	shot := func(b *browser, name string) {
		dir := os.Getenv("DASH_TEST_SHOTS")
		if dir == "" {
			return
		}
		time.Sleep(time.Second)
		ctx, cancel := context.WithTimeout(b.ctx, 10*time.Second)
		defer cancel()
		if png, err := chromedp.Run(ctx, chromedp.FullScreenshot(90)); err == nil {
			_ = os.WriteFile(filepath.Join(dir, name+".png"), png, 0o644)
		}
	}

	// The owner: a URL the hub refuses, with a new script beside it.
	b := newBrowser(t, chrome)
	b.signIn(h)
	openDeploy(b)
	b.waitJS("the owner may change both", card+`.length === 2 && !document.querySelector("#settings-envs .env-lock") && !`+addBtn+`.hidden`)
	js(b, "type a script and a bad URL", `const li = `+card+`[1], s = li.querySelector("textarea"), u = li.querySelector("input[type=url]");
		s.value = "echo a long script"; s.dispatchEvent(new Event("input", { bubbles: true }));
		u.value = "example.com"; u.dispatchEvent(new Event("input", { bubbles: true })); u.dispatchEvent(new Event("change", { bubbles: true }))`)
	b.waitJS("refused, under the environments", `document.querySelector("#settings-sheet-section-deploy .field-error")?.textContent.includes("URL")`)
	closeSheet(b)
	b.waitJS("one toast, with why and Finish", `(() => { const ts = [...document.querySelectorAll("#toasts .toast.error")]; return ts.length === 1 &&
		ts[0].textContent.includes("environments not saved") && ts[0].textContent.includes("URL") && ts[0].querySelector(".toast-action").textContent === "Finish"; })()`)
	js(b, "press Finish", `document.querySelector("#toasts .toast-action").click()`)
	b.waitJS("the draft again, with why", open+` && `+card+`[1].querySelector("textarea").value === "echo a long script" &&
		`+card+`[1].querySelector("input[type=url]").value === "example.com" &&
		document.querySelector("#settings-sheet-section-deploy .field-error")?.textContent.includes("URL")`)
	js(b, "fix the URL", `const u = `+card+`[1].querySelector("input[type=url]"); u.value = "https://staging.example.com";
		u.dispatchEvent(new Event("input", { bubbles: true })); u.dispatchEvent(new Event("change", { bubbles: true }))`)
	waitFor(t, nil, "the draft saved", func() bool {
		e := envs()
		return e[1].DeployCommand == "echo a long script" && e[1].URL == "https://staging.example.com"
	})

	// The network down as the sheet closes: kept too.
	js(b, "cut the network", `window.realFetch = window.fetch; window.fetch = (u, o) => o?.method === "PATCH" ? Promise.reject(new TypeError("Failed to fetch")) : window.realFetch(u, o);
		const s = `+card+`[1].querySelector("textarea"); s.value = "echo offline"; s.dispatchEvent(new Event("input", { bubbles: true }))`)
	closeSheet(b)
	b.waitJS("said so", `[...document.querySelectorAll("#toasts .toast.error")].some((x) => x.textContent.includes("environments not saved"))`)
	js(b, "the network back", `window.fetch = window.realFetch`)
	openDeploy(b)
	b.waitJS("the script is there", card+`[1].querySelector("textarea").value === "echo offline"`)
	closeSheet(b)
	waitFor(t, nil, "saved on closing", func() bool { return envs()[1].DeployCommand == "echo offline" })

	// bea, a member; the project's runner is the owner's.
	var me struct{ Org struct{ ID int64 } }
	api.must("GET", "/api/me", nil, http.StatusOK, &me)
	var inv struct{ Token string }
	api.must("POST", "/api/orgs/"+strconv.FormatInt(me.Org.ID, 10)+"/invitations",
		map[string]any{"email": "bea@example.com", "role": "member", "password": h.password}, http.StatusCreated, &inv)
	newClient(t, h.base).must("POST", "/api/invitations/register",
		map[string]string{"token": inv.Token, "username": "bea", "password": "bea-long-password"}, http.StatusCreated, nil)
	asBea := *h
	asBea.username, asBea.password = "bea", "bea-long-password"
	m := newBrowser(t, chrome)
	m.signIn(&asBea)
	openDeploy(m)
	m.waitJS("production read-only, and why", `(() => { const li = `+card+`[0];
		return li.querySelector(".env-lock").textContent.includes("only admins and owners") && !li.querySelector("button") &&
			[...li.querySelectorAll("textarea, input:not([type=checkbox])")].every((e) => e.readOnly) &&
			[...li.querySelectorAll("select, input[type=checkbox]")].every((e) => e.disabled); })()`)
	m.waitJS("staging's commands read-only, its URL not", `(() => { const li = `+card+`[1];
		return li.querySelector(".env-lock").textContent.includes("every runner") && [...li.querySelectorAll("textarea")].every((e) => e.readOnly) &&
			!li.querySelector("input[type=url]").readOnly && !li.querySelector(".btn.danger"); })()`)
	m.waitJS("no Add environment, and why", addBtn+`.hidden && document.querySelector("#settings-env-add-why").textContent.includes("every runner")`)
	shot(m, "env-rights-wide")
	js(m, "change staging's URL", `const u = `+card+`[1].querySelector("input[type=url]"); u.value = "https://bea.example.com";
		u.dispatchEvent(new Event("input", { bubbles: true })); u.dispatchEvent(new Event("change", { bubbles: true }))`)
	waitFor(t, nil, "bea's URL saved", func() bool { return envs()[1].URL == "https://bea.example.com" })
	m.do("a phone's screen", chromedp.EmulateViewport(390, 844, chromedp.EmulatePortrait, chromedp.EmulateMobile, chromedp.EmulateTouch))
	m.waitJS("it fits the phone", `[...`+card+`].every((e) => e.scrollWidth <= e.clientWidth + 1 && e.getBoundingClientRect().right <= innerWidth)`)
	shot(m, "env-rights-narrow")
	m.do("a desktop's screen", chromedp.EmulateViewport(1600, 1000))

	// On no one else's runner, she adds one with roles she may set.
	api.must("PATCH", path, map[string]any{"runs_on": []string{"nowhere"}}, http.StatusOK, nil)
	m.reload()
	m.waitJS("the board again", `document.querySelector("#project-name")?.textContent === "app"`)
	if !m.check(open) {
		openDeploy(m)
	}
	m.waitJS("Add environment", `!`+addBtn+`.hidden && document.querySelector("#settings-env-add-why").hidden`)
	m.until("add one", card+`.length === 3`, chromedp.Click(chromedp.ID("settings-env-add")))
	m.waitJS("only Members to pick", `[...`+card+`[2].querySelectorAll(".env-role-row select")].map((s) => [...s.options].map((o) => o.value).join("+")).join() === "member,none+member,member"`)
	js(m, "write its script", `const s = `+card+`[2].querySelector("textarea"); s.value = "echo preview";
		s.dispatchEvent(new Event("input", { bubbles: true })); s.dispatchEvent(new Event("change", { bubbles: true }))`)
	waitFor(t, nil, "bea's environment saved", func() bool {
		e := envs()
		return len(e) == 3 && e[2].Name == "preview" && e[2].SettingsRole == model.RoleMember
	})
}
