// Package applink is the web app's addresses: the paths that open a view of
// a project, a task, a goal, a commit, a deploy or a Planning card. The
// server serves the app's page at each of them (internal/api/static.go), the
// sign-in comes back to them (internal/auth), and links Dash sends out
// (notifications) are built here. web/static/app/router.js reads and writes
// the same paths in the browser; keep the two in step.
//
//	/p/{project}                     the project's board
//	/p/{project}/{view}              board, goals, history, code (Code's Files tab), shell
//	                                 and try (Code's Shell tab, at main and at a commit),
//	                                 preview (a web project's running preview; the app falls
//	                                 back to the project's page when none runs), releases
//	                                 (Releases of that one project)
//	/p/{project}/files, /run         Code's Files and Shell tabs (their old addresses)
//	/p/{project}/deploys             its pipeline on Releases (History's old Deploys tab)
//	/p/{project}/scans               the board, with the Scans sheet (Scans' old page)
//	/p/{project}/checklist           the board (an old view's address, kept for bookmarks)
//	/p/{project}/issues              the board (issues are draft tasks there now)
//	/p/{project}/tasks/{id}          a task, open over the board
//	/p/{project}/goals/{id}          a goal, open on Goals
//	/p/{project}/history/{sha}       a commit, open on History
//	/p/{project}/deploys/{id}        a deploy, open over its pipeline on Releases
//	/p/{project}/issues/{id}         the draft task an issue became, over the board
//	/p/{project}/releases/pipeline   its pipeline, open on its Releases
//	/planning                        Planning (the org's)
//	/planning/cards/{id}             a Planning card, open
//	/needs                           Needs you: what waits on the user, across projects
//	/needs/{id}                      an item of it, open
//	/all                             the board of every project the user can see
//	/all/tasks/{id}                  a task, open over it
//	/releases                        Releases: every project's builds, releases and deploys
//	/releases/{project}              a project's pipeline, open on it
//	/releases/{project}/deploys/{id} a deploy, open over that pipeline
//
// {project} is the project's id for a project of this Dash, or
// {id}@{computer} for one on another computer of a hub (platform admins).
package applink

import (
	"net/url"
	"strings"
)

// Views are the project views a path may name.
var Views = map[string]bool{
	"board": true, "code": true, "shell": true, "try": true,
	"history": true, "goals": true, "preview": true, "releases": true,
}

// oldViews are views Dash no longer has, or old names of views. Their paths
// still serve the app's page, which opens the place they moved to (the
// board, Code's tabs, the Scans sheet), so old links still work.
var oldViews = map[string]bool{"checklist": true, "issues": true, "scans": true, "files": true, "run": true, "deploys": true}

// items are the kinds of thing /p/{project}/{kind}/{id} opens.
var items = map[string]bool{"tasks": true, "goals": true, "history": true, "issues": true, "deploys": true}

// Project is the path of project id's board.
func Project(id string) string { return "/p/" + url.PathEscape(id) }

// Task is the path that opens task id of project pid.
func Task(pid, id string) string { return Project(pid) + "/tasks/" + url.PathEscape(id) }

// Goal is the path that opens goal id of project pid.
func Goal(pid, id string) string { return Project(pid) + "/goals/" + url.PathEscape(id) }

// Deploy is the path that opens deploy id of project pid.
func Deploy(pid, id string) string { return Project(pid) + "/deploys/" + url.PathEscape(id) }

// Card is the path that opens Planning card id.
func Card(id string) string { return "/planning/cards/" + url.PathEscape(id) }

// Is reports whether path is one of the app's own paths (above), which
// serve the app's page. Anything else under /p/ or /planning/ is not.
func Is(path string) bool {
	if path == "/planning" || path == "/needs" || path == "/all" || path == "/releases" {
		return true
	}
	if id, ok := strings.CutPrefix(path, "/needs/"); ok {
		return !strings.Contains(id, "/") && segment(id)
	}
	if rest, ok := strings.CutPrefix(path, "/releases/"); ok {
		parts := strings.Split(rest, "/")
		switch len(parts) {
		case 1:
			return segment(parts[0])
		case 3:
			return segment(parts[0]) && parts[1] == "deploys" && segment(parts[2])
		}
		return false
	}
	if id, ok := strings.CutPrefix(path, "/all/tasks/"); ok {
		return !strings.Contains(id, "/") && segment(id)
	}
	if _, ok := CardID(path); ok {
		return true
	}
	rest, ok := strings.CutPrefix(path, "/p/")
	if !ok {
		return false
	}
	parts := strings.Split(rest, "/")
	if len(parts) > 3 {
		return false
	}
	for _, s := range parts {
		if !segment(s) {
			return false
		}
	}
	switch len(parts) {
	case 1:
		return true
	case 2:
		return Views[parts[1]] || oldViews[parts[1]]
	case 3:
		return items[parts[1]] || parts[1] == "releases" && parts[2] == "pipeline"
	}
	return false
}

// CardID is the card a /planning/cards/{id} path opens.
func CardID(path string) (string, bool) {
	id, ok := strings.CutPrefix(path, "/planning/cards/")
	if !ok || strings.Contains(id, "/") || !segment(id) {
		return "", false
	}
	return id, true
}

// segment reports whether s (decoded) is a usable path segment: not empty,
// not a dot segment, no control characters or backslashes. A computer's
// name may have spaces.
func segment(s string) bool {
	if s == "" || s == "." || s == ".." || len(s) > 200 {
		return false
	}
	for _, c := range s {
		if c < 0x20 || c == 0x7f || c == '\\' {
			return false
		}
	}
	return true
}
