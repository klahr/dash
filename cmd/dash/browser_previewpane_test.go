package main

import (
	"context"
	"net"
	"net/http"
	"os/exec"
	"strconv"
	"testing"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/input"
	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"
)

// The live preview pane, on a History commit whose app goes live: the server
// log open beside the page and resizable from its top edge, the path bar
// loading another page of the app in the frame, and Maximize: the preview
// over the whole app below the top bar, in the URL (?preview=max) so a reload
// opens it so again, left with Esc (before Esc closes the pane) or Back.
// Chrome resolves dash.test and its preview hosts to the hub, so the page
// loads through the preview proxy as it would on a real domain.
func TestBrowserPreviewPane(t *testing.T) {
	endToEnd(t)
	chrome := needChrome(t)
	needPython3(t)
	h := startRunnerHubWith(t, []string{"DASH_PREVIEW_DOMAIN=preview.dash.test"})
	api, pid := h.api, h.project.ID
	api.must("PATCH", "/api/projects/"+pid, map[string]any{"run_command": `printf '<h1>home</h1>' > index.html; ` +
		`printf '<h1>settings</h1>' > settings.html; exec python3 -m http.server --bind 127.0.0.1 $PORT`}, http.StatusOK, nil)

	_, port, err := net.SplitHostPort(h.addr)
	if err != nil {
		t.Fatal(err)
	}
	b := newBrowser(t, chrome, chromedp.Flag("host-resolver-rules", "MAP dash.test 127.0.0.1, MAP *.dash.test 127.0.0.1"))
	h.base = "http://dash.test:" + port
	b.signIn(h)
	b.do("a laptop's screen", chromedp.EmulateViewport(1366, 768))

	// The newest commit's preview (no warning: today's code), live.
	b.until("open History", `document.querySelector("#view-history.active")`,
		chromedp.Click(chromedp.CSS(`.nav [data-view=history]`)))
	b.until("open the newest commit", `!document.querySelector("#commit-detail").hidden`, chromedp.Click(chromedp.CSS(`#graph li:first-child .graph-commit`)))
	previewBtn := `[...document.querySelectorAll("#cd-actions button")].find((e) => /preview/i.test(e.textContent))`
	b.waitJS("Preview in the commit's actions", previewBtn+`?.disabled === false`)
	runJS(t, b, previewBtn+`.click(), true`) // click Preview
	b.waitJS("the page, live", `document.querySelector("#d-preview").dataset.state === "live" && !document.querySelector("#pv-iframe").hidden`)

	// The preview takes the commit pane's whole width, below the commit's
	// head; the bar in one line; the log open, with its handle.
	b.waitJS("the preview as wide as the commit pane", `(() => { const c = document.querySelector("#commit-detail").getBoundingClientRect(), p = document.querySelector("#d-preview").getBoundingClientRect(), h = document.querySelector("#cd-title").getBoundingClientRect(); return Math.abs(p.left - c.left) < 2 && p.width >= c.width - 2 && p.top >= h.bottom - 1; })()`)
	b.waitJS("the bar in one line", `document.querySelector(".pv-bar").getBoundingClientRect().height < 70`)
	b.waitJS("the log open, with its handle", `document.querySelector("#pv-log").open && document.querySelector("#pv-log-resize").getClientRects().length > 0`)
	b.waitJS("the app's requests in the log", `/GET \/ /.test(document.querySelector("#pv-log-text").textContent)`)

	// The path bar: Enter loads the page in the frame, through the sign-in's next.
	runJS(t, b, `(() => { const i = document.querySelector("#pv-path"); i.focus(); i.value = "settings.html"; i.form.requestSubmit(); return true; })()`)
	b.waitJS("the settings page loaded", `/next=%2Fsettings\.html/.test(document.querySelector("#pv-iframe").src) && /GET \/settings\.html/.test(document.querySelector("#pv-log-text").textContent) && document.querySelector("#pv-path").value === "/settings.html"`)
	b.waitJS("a path of another host refused", `(() => { const i = document.querySelector("#pv-path"); i.value = "https://example.com/x"; i.form.requestSubmit(); return true; })() && /only its own pages/.test(document.querySelector(".toasts")?.textContent || "") && /settings\.html/.test(document.querySelector("#pv-iframe").src)`)
	runJS(t, b, `document.querySelector("#pv-path").value = "/settings.html", document.activeElement?.blur(), true`)

	// The log's handle: dragged up, the log grows; ↓ shrinks it; both kept.
	logH := `document.querySelector("#pv-log-text").getBoundingClientRect().height`
	before := evalNum(t, b, logH)
	b.do("drag the handle up", dragY(t, b, `#pv-log-resize`, -120))
	after := evalNum(t, b, logH)
	if after < before+100 || after > before+140 {
		t.Fatalf("log height after dragging up 120px: %v, was %v", after, before)
	}
	b.waitJS("the height kept", `Number(localStorage.getItem("dash.pvLogH")) > 250`)
	b.do("shrink it with ↓", chromedp.Focus(chromedp.ID("pv-log-resize")), chromedp.KeyEvent(kb.ArrowDown))
	b.waitJS("16px less", `Math.abs(`+logH+` - `+strconv.FormatFloat(after-16, 'f', 1, 64)+`) < 2`)
	b.do("close the log", chromedp.Click(chromedp.CSS(`#pv-log summary`)))
	b.waitJS("closed, and remembered", `!document.querySelector("#pv-log").open && localStorage.getItem("dash.pvLogOpen") === "0" && !document.querySelector("#pv-log-resize").getClientRects().length`)
	b.do("open it again", chromedp.Click(chromedp.CSS(`#pv-log summary`)))

	// Maximize: over the board and the commit, below the top bar, in the URL.
	maxed := `document.querySelector(".app").classList.contains("pv-max") && (() => { const r = document.querySelector("#d-preview").getBoundingClientRect(), top = document.querySelector(".topbar").getBoundingClientRect(); return r.left < 1 && Math.abs(r.top - top.bottom) < 2 && Math.abs(r.right - innerWidth) < 2; })()`
	b.until("maximize", maxed, chromedp.Click(chromedp.ID("pv-max")))
	b.waitJS("pressed, and in the URL", `document.querySelector("#pv-max").getAttribute("aria-pressed") === "true" && new URLSearchParams(location.search).get("preview") === "max"`)
	b.reload()
	b.waitJS("maximized again after a reload", maxed+` && document.querySelector("#d-preview").dataset.state === "live" && document.querySelector("#d-preview").parentElement.id === "commit-detail"`)
	runJS(t, b, `document.activeElement?.blur(), true`)
	b.do("press Esc", chromedp.KeyEvent(kb.Escape))
	b.waitJS("restored, the pane still open", `!document.querySelector(".app").classList.contains("pv-max") && !document.querySelector("#d-preview").hidden && !new URLSearchParams(location.search).has("preview")`)
	b.do("press m", chromedp.KeyEvent("m"))
	b.waitJS("maximized with m, a step Back returns from", maxed+` && new URLSearchParams(location.search).get("preview") === "max"`)
	b.do("go back", chromedp.NavigateBack())
	b.waitJS("Back restores it", `!document.querySelector(".app").classList.contains("pv-max") && !document.querySelector("#d-preview").hidden`)

	// A phone: full screen as before, no maximize nor log handle.
	b.do("maximize again", chromedp.Click(chromedp.ID("pv-max")))
	b.do("a phone's screen", chromedp.EmulateViewport(390, 844, chromedp.EmulatePortrait, chromedp.EmulateMobile, chromedp.EmulateTouch))
	b.waitJS("full screen, not maximized", `!document.querySelector(".app").classList.contains("pv-max") && (() => { const r = document.querySelector("#d-preview").getBoundingClientRect(); return Math.abs(r.width - innerWidth) < 2 && r.height > innerHeight * .9; })() && !document.querySelector("#pv-log-resize").getClientRects().length && !document.querySelector("#pv-max").getClientRects().length`)
	b.do("a wide screen", chromedp.EmulateViewport(1920, 1080))
	b.waitJS("maximized again, as chosen", maxed)
}

// needPython3 skips a test whose app is served by python3 -m http.server
// when python3 doesn't run here. It runs it rather than looking it up:
// Windows has a python3.exe on its PATH, the Microsoft Store's stub, that
// only says Python isn't installed, so the preview never goes live.
func needPython3(t *testing.T) {
	t.Helper()
	if err := exec.Command("python3", "--version").Run(); err != nil {
		t.Skipf("needs python3 for the app's server: python3 --version: %v", err)
	}
}

// evalNum is the number expr gives in the page.
func evalNum(t *testing.T, b *browser, expr string) float64 {
	t.Helper()
	v, err := chromedp.Run(b.ctx, chromedp.Evaluate[float64](expr))
	if err != nil {
		t.Fatalf("%s: %v", expr, err)
	}
	return v
}

// dragY drags the element sel matches by dy pixels, with the mouse.
func dragY(t *testing.T, b *browser, sel string, dy float64) chromedp.Action[chromedp.Void] {
	t.Helper()
	sel = strconv.Quote(sel)
	x := evalNum(t, b, `(() => { const r = document.querySelector(`+sel+`).getBoundingClientRect(); return r.left + r.width / 2; })()`)
	y := evalNum(t, b, `(() => { const r = document.querySelector(`+sel+`).getBoundingClientRect(); return r.top + r.height / 2; })()`)
	return chromedp.Func(func(ctx context.Context, tg *chromedp.Target) error {
		for _, ev := range []input.DispatchMouseEventParams{
			{Type: input.DispatchMouseEventTypeMouseMoved, X: x, Y: y},
			{Type: input.DispatchMouseEventTypeMousePressed, X: x, Y: y, Button: input.MouseButtonLeft, Buttons: 1, ClickCount: 1},
			{Type: input.DispatchMouseEventTypeMouseMoved, X: x, Y: y + dy/2, Button: input.MouseButtonLeft, Buttons: 1},
			{Type: input.DispatchMouseEventTypeMouseMoved, X: x, Y: y + dy, Button: input.MouseButtonLeft, Buttons: 1},
			{Type: input.DispatchMouseEventTypeMouseReleased, X: x, Y: y + dy, Button: input.MouseButtonLeft, ClickCount: 1},
		} {
			if _, err := cdp.Call(ctx, tg, input.DispatchMouseEvent, ev); err != nil {
				return err
			}
		}
		return nil
	})
}
