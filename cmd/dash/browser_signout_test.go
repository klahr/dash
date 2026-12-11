package main

import (
	"context"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/chromedp/chromedp"
)

// Signing out (pagekit.js signOut) leaves the next person on a shared
// browser nothing of the last user's: their unsent drafts, planner ideas
// and kept review comments are gone from localStorage (other settings
// stay), this browser's push subscription is dropped (the hub is told
// first, while still signed in, then the browser), and the session ends.
// From the app's account menu, and from the invitation page.
func TestBrowserSignOut(t *testing.T) {
	endToEnd(t)
	chrome := needChrome(t)
	h := startRunnerHub(t)
	b := newBrowser(t, chrome)

	// keep sets the private keys and one that isn't.
	const keep = `(() => {
		for (const k of ["dash.draft.x", "dash.planIdea.x", "dash.comments", "dash.draftOwner", "dash.theme"]) localStorage.setItem(k, "v");
		return true;
	})()`
	// cleared: the private keys gone, the other one kept.
	const cleared = `["dash.draft.x", "dash.planIdea.x", "dash.comments", "dash.draftOwner"].every((k) => localStorage.getItem(k) === null) && localStorage.getItem("dash.theme") === "v"`
	signedOut := func(what string) {
		t.Helper()
		ctx, cancel := context.WithTimeout(b.ctx, slow(30*time.Second))
		defer cancel()
		status, err := chromedp.Run(ctx, chromedp.Evaluate[int](`fetch("/api/me").then((r) => r.status)`, chromedp.EvalAwaitPromise))
		if err != nil {
			b.fail("ask /api/me "+what, err)
		}
		if status != http.StatusUnauthorized {
			t.Fatalf("/api/me %s: %d, want %d", what, status, http.StatusUnauthorized)
		}
	}

	// The app: a push subscription to drop, the keys, then Sign out in the
	// account menu. The page goes to the sign-in page, so what happened is
	// kept in sessionStorage.
	b.signIn(h)
	b.waitJS("keep the private keys", keep)
	b.waitJS("a push subscription", `(() => {
		sessionStorage.setItem("log", "[]");
		const log = (e) => sessionStorage.setItem("log", JSON.stringify([...JSON.parse(sessionStorage.getItem("log")), e]));
		const real = window.fetch;
		window.fetch = async (url, opts = {}) => {
			const res = await real(url, opts);
			log({ url: String(url), method: opts.method || "GET", body: opts.body || "", status: res.status });
			return res;
		};
		if (!("PushManager" in window)) window.PushManager = function () {};
		const sub = { endpoint: "https://push.example.com/sub-1", unsubscribe: async () => { log({ unsubscribe: true }); return true; } };
		navigator.serviceWorker.getRegistration = async () => ({ pushManager: { getSubscription: async () => sub } });
		return true;
	})()`)
	b.until("open the account menu", `document.querySelector("#foot-menu").open`, chromedp.Click(chromedp.CSS(`#foot-menu > summary`)))
	b.do("sign out", chromedp.Click(chromedp.ID("logout")))
	b.waitJS("the sign-in page", `location.pathname === "/login.html"`)
	b.waitJS("no private keys", cleared)
	b.waitJS("the hub told, then the browser, then signed out", `(() => {
		const log = JSON.parse(sessionStorage.getItem("log") || "[]").filter((e) => e.unsubscribe || e.url === "/api/push/subscription" || e.url === "/api/logout");
		const [del, unsub, out] = log;
		return log.length === 3 &&
			del.method === "DELETE" && JSON.parse(del.body).endpoint === "https://push.example.com/sub-1" && del.status !== 401 &&
			unsub.unsubscribe === true &&
			out.method === "POST" && out.status < 300;
	})()`)
	signedOut("after signing out of the app")

	// The invitation page, signed in: its Sign out.
	b.signIn(h)
	var me struct{ Org struct{ ID int64 } }
	h.api.must("GET", "/api/me", nil, http.StatusOK, &me)
	var inv struct{ Token string }
	h.api.must("POST", fmt.Sprintf("/api/orgs/%d/invitations", me.Org.ID), map[string]any{"email": "ana@example.com", "password": h.password}, http.StatusCreated, &inv)
	b.do("open the invitation", chromedp.Navigate(h.base+"/invite.html#"+inv.Token))
	b.waitJS("signed in on the invitation", `!document.querySelector("#invite-signed-in").hidden`)
	b.waitJS("keep the private keys", keep)
	b.do("sign out", chromedp.Click(chromedp.ID("invite-signout")))
	b.waitJS("the invitation, signed out", `!document.querySelector("#invite-register").hidden`)
	b.waitJS("no private keys", cleared)
	signedOut("after signing out on the invitation")
}
