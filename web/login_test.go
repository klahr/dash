package web

import (
	"encoding/json"
	"io/fs"
	"os/exec"
	"regexp"
	"strings"
	"testing"

	"github.com/klahr/dash/internal/applink"
)

// Sign-in comes back to ?next= only when login.js's APP lets it: every app
// path the server sends to sign-in (internal/applink) must pass, and a
// planner's /planning.html?card= too; other sites must not. It is skipped
// where Node isn't installed.
func TestLoginNextApp(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not installed")
	}
	b, err := fs.ReadFile(Static, "login.js")
	if err != nil {
		t.Fatal(err)
	}
	var defs []string
	for _, name := range []string{"SEG", "APP"} {
		m := regexp.MustCompile(`(?m)^const ` + name + ` = .*;$`).FindString(string(b))
		if m == "" {
			t.Fatalf("no const %s in login.js", name)
		}
		defs = append(defs, m)
	}

	good := []string{
		"/", "/?x=1",
		applink.Project("p1"), applink.Project("p1") + "/board", applink.Project("p1") + "/history",
		applink.Task("p1", "t1"), applink.Goal("p1", "g1"), applink.Deploy("p1", "d1"),
		applink.Project("p1@mac mini") + "/history/abc123",
		"/planning", applink.Card("c1"), "/needs", "/needs/n1",
		"/all", "/all/tasks/t1", "/releases", "/releases/p1", "/releases/p1/deploys/d1",
	}
	for _, p := range good {
		path, _, _ := strings.Cut(p, "?")
		if path != "/" && !applink.Is(path) {
			t.Fatalf("%s isn't an applink path: fix the test", p)
		}
	}
	good = append(good, "/needs/n1?from=push", "/planning.html", "/planning.html?card=c1&board=b1")
	bad := []string{"//example.com", "/\\example.com", "https://example.com", "/p/a/b/c/d", "/needs/a/b", "/needs/a#x", "/planning.htmlx", "/login.html",
		"/all/x", "/all/tasks/a/b", "/allx", "/releases/a/b", "/releases/a/deploys", "/releases/a/deploys/b/c"}

	paths, _ := json.Marshal(map[string][]string{"good": good, "bad": bad})
	script := strings.Join(defs, "\n") + `
const { good, bad } = ` + string(paths) + `;
const wrong = [...good.filter((p) => !APP.test(p)).map((p) => "refused " + p), ...bad.filter((p) => APP.test(p)).map((p) => "allowed " + p)];
if (wrong.length) { console.log(wrong.join("\n")); process.exit(1); }
`
	if out, err := exec.Command(node, "-e", script).CombinedOutput(); err != nil {
		t.Fatalf("login.js APP: %v\n%s", err, out)
	}
}
