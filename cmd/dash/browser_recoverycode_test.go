package main

import (
	"testing"

	"github.com/chromedp/chromedp"
)

// Signing in with a recovery code (login.js): a card of its own says how many
// are left, and its Continue opens the app or, when the server asks for a new
// password in the same answer, signs out and says so on the sign-in form.
func TestBrowserRecoveryCodeSignIn(t *testing.T) {
	endToEnd(t)
	chrome := needChrome(t)
	h := startRunnerHub(t)
	b := newBrowser(t, chrome)

	b.do("open the hub", chromedp.Navigate(h.base+"/"))
	b.do("wait for the sign-in form", chromedp.WaitVisible(chromedp.CSS(`#login input[name=username]`)))
	// The password's sign-in is real, so there is a session for Continue to open
	// the app with, but the page is told a code is still to come. The code's
	// answer is window.__totp; what the page sent for it is window.__sent.
	runJS(t, b, `(() => {
		const real = window.fetch;
		const answer = (body) => new Response(JSON.stringify(body), { status: 200, headers: { "Content-Type": "application/json" } });
		window.fetch = async function (u, ...rest) {
			const path = new URL(String(u?.url || u), location.href).pathname;
			if (path === "/api/login/totp") {
				window.__sent = JSON.parse(rest[0].body);
				return answer(window.__totp);
			}
			const res = await real.call(this, u, ...rest);
			return path === "/api/login" && res.ok ? answer({ totp_required: true, ticket: "test-ticket" }) : res;
		};
		return true;
	})()`)

	visible := func(sel string) string {
		return `document.querySelector("` + sel + `").getClientRects().length > 0`
	}
	// signIn signs in with a recovery code that the server answers with totp,
	// up to the card.
	signIn := func(totp string) {
		t.Helper()
		runJS(t, b, `window.__sent = null, window.__totp = `+totp+`, true`)
		b.typeInto("type the username", `#login input[name=username]`, h.username)
		b.typeInto("type the password", `#login input[name=password]`, h.password)
		b.do("sign in", chromedp.Click(chromedp.CSS(`#login button.btn.primary`)))
		b.waitJS("the code form", visible("#totp"))
		// The form keeps asking for a recovery code at a later sign-in.
		if !b.check(`document.querySelector("#totp-label").textContent === "Recovery code"`) {
			b.do("use a recovery code", chromedp.Click(chromedp.ID("totp-recovery")))
			b.waitJS("asked for a recovery code", `document.querySelector("#totp-label").textContent === "Recovery code"`)
		}
		b.typeInto("type the recovery code", `#totp input[name=code]`, "abcd-efgh")
		b.do("verify", chromedp.Click(chromedp.CSS(`#totp button.btn.primary`)))
		b.waitJS("the recovery code's card, alone", visible("#recovery-used")+` && !(`+visible("#totp")+`) && !(`+visible("#login")+`)`)
		b.waitJS("how many are left", `/\b2 left\b/.test(document.querySelector("#recovery-used-text").textContent)`)
		b.waitJS("the ticket and the code sent", `window.__sent?.ticket === "test-ticket" && window.__sent.code === "abcd-efgh"`)
	}

	// A new password is asked for: Continue doesn't open the app.
	signIn(`{ recovery_used: true, recovery_codes_left: 2, change_password: true }`)
	b.do("continue", chromedp.Click(chromedp.ID("recovery-continue")))
	b.waitJS("the sign-in form, asking for a new password", `location.pathname === "/login.html" && `+visible("#login")+` && !(`+visible("#recovery-used")+`) &&
		/choose a new password/.test(document.querySelector("#login-error").textContent)`)
	runJS(t, b, `window.__me = 0, fetch("/api/me").then((r) => { window.__me = r.status; }), true`)
	b.waitJS("signed out", `window.__me === 401`)

	// In the same tab, without that: Continue opens the app.
	signIn(`{ recovery_used: true, recovery_codes_left: 2 }`)
	b.do("continue", chromedp.Click(chromedp.ID("recovery-continue")))
	b.waitJS("the app", `location.pathname !== "/login.html" && document.querySelector("#project-name")?.textContent === "app"`)
}
