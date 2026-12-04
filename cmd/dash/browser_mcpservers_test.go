package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"testing"

	"github.com/chromedp/chromedp"
)

// fakeOAuthMCP is a remote MCP server with its own OAuth server: metadata,
// dynamic registration, an authorize page that signs in at once, tokens and
// revocation. revoked counts the tokens Dash revoked.
func fakeOAuthMCP(t *testing.T) (*httptest.Server, func() int) {
	var mu sync.Mutex
	revoked := 0
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		js := func(v any) { w.Header().Set("Content-Type", "application/json"); _ = json.NewEncoder(w).Encode(v) }
		switch r.URL.Path {
		case "/mcp":
			if r.Header.Get("Authorization") != "Bearer at-1" {
				w.Header().Set("WWW-Authenticate", `Bearer resource_metadata="`+srv.URL+`/.well-known/oauth-protected-resource/mcp"`)
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			js(map[string]any{"jsonrpc": "2.0", "id": 1, "result": map[string]any{}})
		case "/.well-known/oauth-protected-resource/mcp":
			js(map[string]any{"resource": srv.URL + "/mcp", "authorization_servers": []string{srv.URL}})
		case "/.well-known/oauth-authorization-server":
			js(map[string]any{"issuer": srv.URL, "authorization_endpoint": srv.URL + "/authorize", "token_endpoint": srv.URL + "/token",
				"registration_endpoint": srv.URL + "/register", "revocation_endpoint": srv.URL + "/revoke", "code_challenge_methods_supported": []string{"S256"}})
		case "/register":
			w.WriteHeader(http.StatusCreated)
			js(map[string]any{"client_id": "dash-client"})
		case "/authorize":
			q := r.URL.Query()
			http.Redirect(w, r, q.Get("redirect_uri")+"?code=c1&state="+url.QueryEscape(q.Get("state")), http.StatusFound)
		case "/token":
			js(map[string]any{"access_token": "at-1", "token_type": "Bearer", "refresh_token": "rt-1", "expires_in": 3600})
		case "/revoke":
			mu.Lock()
			revoked++
			mu.Unlock()
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv, func() int { mu.Lock(); defer mu.Unlock(); return revoked }
}

// Account → MCP servers (docs/mcp-servers.md): Connect signs in at the
// server and comes back to the section, which lists it as connected, on a
// wide screen and a phone's; Remove revokes its sign-in and takes it off.
func TestBrowserMCPServers(t *testing.T) {
	endToEnd(t)
	chrome := needChrome(t)
	mcp, revoked := fakeOAuthMCP(t)
	h := startRunnerHubWith(t, []string{"DASH_MCP_PRIVATE=on"})
	b := newBrowser(t, chrome)
	b.signIn(h)

	section := `#account-sheet [data-section=mcp]`
	b.until("open the account menu", `document.querySelector("#foot-menu").open`, chromedp.Click(chromedp.CSS(`#foot-menu summary`)))
	b.until("open Account", `document.querySelector("#account-sheet").open`, chromedp.Click(chromedp.CSS(`#account-open`)))
	b.until("the MCP servers section", `document.querySelector(`+jsq(section)+`).classList.contains("current")`,
		chromedp.Click(chromedp.CSS(`#account-sheet .rail-item[data-rail=mcp]`)))
	b.waitJS("none yet", `document.querySelector("#mcp-list").textContent.includes("No MCP servers")`)
	b.typeInto("the server's URL", `#mcp-url`, mcp.URL+"/mcp")
	b.typeInto("its name", `#mcp-name`, "Tracker")
	listed := `[...document.querySelectorAll("#mcp-list .mcp-row")].some((r) => r.textContent.includes("Tracker") && r.textContent.includes("Connected"))`
	b.until("connect, sign in and come back", `document.querySelector("#account-sheet").open && `+listed,
		chromedp.Click(chromedp.CSS(`#mcp-connect`)))

	fits := `(() => { const s = document.querySelector(` + jsq(section) + `); const r = s.getBoundingClientRect();
		return [...s.querySelectorAll(".mcp-row, #mcp-url, #mcp-connect")].every((e) => { const x = e.getBoundingClientRect(); return x.width > 0 && x.left >= r.left - 1 && x.right <= r.right + 1; }); })()`
	b.do("a wide screen", chromedp.EmulateViewport(1600, 1000))
	b.waitJS("the section fits a wide screen", fits)
	b.do("a phone's screen", chromedp.EmulateViewport(390, 844, chromedp.EmulatePortrait, chromedp.EmulateMobile, chromedp.EmulateTouch))
	b.waitJS("the section fits a phone", fits)
	b.do("a wide screen again", chromedp.EmulateViewport(1600, 1000))
	b.waitJS("the server's token is nowhere on the page", `!document.documentElement.outerHTML.includes("at-1")`)

	b.until("ask to remove", `document.querySelector("#ask-sheet").open`,
		chromedp.Click(chromedp.CSS(`#mcp-list .mcp-row .btn.danger`)))
	b.until("remove it", `document.querySelector("#mcp-list").textContent.includes("No MCP servers")`,
		chromedp.Click(chromedp.ID("ask-ok")))
	if n := revoked(); n != 2 {
		t.Errorf("revoked %d tokens, want the refresh and access tokens", n)
	}
}
