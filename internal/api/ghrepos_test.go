package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/klahr/dash/internal/gitops"
	"github.com/klahr/dash/internal/model"
	"github.com/klahr/dash/internal/testbin"
)

// fakeGh is a gh that answers the calls listing and creating repositories,
// and logs them to the returned file.
func fakeGh(t *testing.T) (bin, log string) {
	t.Helper()
	dir := t.TempDir()
	bin, log = filepath.Join(dir, "gh"), filepath.Join(dir, "calls")
	script := `#!/bin/sh
echo "$*" >> ` + log + `
case "$*" in
  "api user --jq .login") echo alice ;;
  "api user/orgs --jq .[].login") echo acme ;;
  "repo list --limit"*) echo '[{"name":"dash","nameWithOwner":"alice/dash","description":"A dashboard","isPrivate":true,"updatedAt":"2026-10-01T00:00:00Z","url":"https://github.com/alice/dash"},{"name":"bare","nameWithOwner":"alice/bare","description":null,"url":"https://github.com/alice/bare"}]' ;;
  "repo list acme --limit"*) echo '[{"name":"site","nameWithOwner":"acme/site","description":"","isArchived":true,"url":"https://github.com/acme/site"}]' ;;
  "repo view alice/new --json nameWithOwner,url")
    if [ -f ` + dir + `/created ]; then echo '{"nameWithOwner":"alice/new","url":"https://github.com/alice/new"}'; else echo "GraphQL: Could not resolve to a Repository" >&2; exit 1; fi ;;
  "repo create alice/new --private") touch ` + dir + `/created; echo https://github.com/alice/new ;;
  "api graphql -f query=` + gitops.GhOwnersQuery + `")
    if [ -f ` + dir + `/no-graphql ]; then echo "GraphQL: Resource not accessible" >&2; exit 1; fi
    echo '{"data":{"viewer":{"organizations":{"nodes":[{"login":"zeta","viewerCanCreateRepositories":false},{"login":"acme","viewerCanCreateRepositories":true},{"login":"Beta","viewerCanCreateRepositories":true}]}}}}' ;;
  "repo view acme/new --json nameWithOwner,url")
    if [ -f ` + dir + `/created-acme ]; then echo '{"nameWithOwner":"acme/new","url":"https://github.com/acme/new"}'; else echo "GraphQL: Could not resolve to a Repository" >&2; exit 1; fi ;;
  "repo create acme/new --private") touch ` + dir + `/created-acme; echo https://github.com/acme/new ;;
  "repo view zeta/new --json nameWithOwner,url") echo "GraphQL: Could not resolve to a Repository" >&2; exit 1 ;;
  "repo create zeta/new --private") echo "GraphQL: alice does not have the correct permissions to execute ` + "`CreateRepository`" + `" >&2; exit 1 ;;
  "repo view alice/dash --json nameWithOwner,url") echo '{"nameWithOwner":"alice/dash","url":"https://github.com/alice/dash"}' ;;
  *) echo "unexpected: $*" >&2; exit 1 ;;
esac
`
	testbin.Write(t, bin, script)
	return bin, log
}

// A runner lists its owner's GitHub repositories (with their
// organisations') and creates new ones with its gh, only for its owner.
func TestRunnerGitHubReposForItsOwner(t *testing.T) {
	parallel(t)

	s, h, _ := runnerSide(t, 7)
	s.HubUser = 42
	gh, log := fakeGh(t)
	s.Git.GhBin = gh

	for _, uid := range []string{"", "7"} {
		if w := ownerCall(h, "GET", "/api/hub/github-repos", "", uid); w.Code != http.StatusForbidden {
			t.Errorf("listing for user %q: %d", uid, w.Code)
		}
		if w := ownerCall(h, "POST", "/api/hub/github-repos", `{"name":"alice/new"}`, uid); w.Code != http.StatusForbidden {
			t.Errorf("creating for user %q: %d", uid, w.Code)
		}
	}
	if b, _ := os.ReadFile(log); len(b) != 0 {
		t.Fatalf("gh ran for someone else:\n%s", b)
	}

	w := ownerCall(h, "GET", "/api/hub/github-repos", "", "42")
	var list GitHubRepoList
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &list) != nil {
		t.Fatalf("list: %d %s", w.Code, w.Body)
	}
	if list.User != "alice" || len(list.Repos) != 3 {
		t.Fatalf("list %+v", list)
	}
	if r := list.Repos[0]; r.NameWithOwner != "alice/dash" || r.Description != "A dashboard" || !r.IsPrivate || r.Owner != "alice" {
		t.Errorf("first %+v", r)
	}
	if r := list.Repos[1]; r.NameWithOwner != "alice/bare" || r.Description != "" {
		t.Errorf("no description %+v", r)
	}
	if r := list.Repos[2]; r.Owner != "acme" || !r.IsArchived {
		t.Errorf("org repo %+v", r)
	}
	// The browser gets the owner-qualified name to make the project from.
	if !strings.Contains(w.Body.String(), `"nameWithOwner":"alice/bare"`) {
		t.Errorf("body %s", w.Body)
	}

	w = ownerCall(h, "POST", "/api/hub/github-repos", `{"name":"alice/dash"}`, "42")
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "already exists") {
		t.Errorf("creating an existing one: %d %s", w.Code, w.Body)
	}
	w = ownerCall(h, "POST", "/api/hub/github-repos", `{"name":"alice/new"}`, "42")
	var repo gitops.GitHubRepo
	if w.Code != http.StatusCreated || json.Unmarshal(w.Body.Bytes(), &repo) != nil || repo.Name != "alice/new" || repo.URL != "https://github.com/alice/new" {
		t.Errorf("create: %d %s", w.Code, w.Body)
	}
	// Nothing was cloned: creating a repository doesn't touch the disk.
	if ents, _ := os.ReadDir(s.ProjectRoot); len(ents) != 0 {
		t.Errorf("projects folder: %v", ents)
	}

	s.Git.GhBin = filepath.Join(t.TempDir(), "no-gh")
	if w := ownerCall(h, "GET", "/api/hub/github-repos", "", "42"); w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "gh") {
		t.Errorf("without gh: %d %s", w.Code, w.Body)
	}
}

// The hub marks the repositories it already has a project for, whichever
// URL form the project was made with.
func TestMarkLinked(t *testing.T) {
	parallel(t)

	repos := []GitHubRepoItem{
		{GitHubListing: gitops.GitHubListing{NameWithOwner: "alice/dash", URL: "https://github.com/alice/dash"}},
		{GitHubListing: gitops.GitHubListing{NameWithOwner: "alice/site", URL: "https://github.com/alice/site"}},
		{GitHubListing: gitops.GitHubListing{NameWithOwner: "acme/api"}},
		{GitHubListing: gitops.GitHubListing{NameWithOwner: "alice/other", URL: "https://github.com/alice/other"}},
	}
	markLinked(repos, []model.Project{
		{Name: "Dash", RemoteURL: "git@github.com:alice/dash.git"},
		{Name: "Site", RemoteURL: "https://github.com/Alice/site.git"},
		{Name: "API", RemoteURL: "ssh://git@ssh.github.com:443/acme/api.git"},
		{Name: "no remote"},
	})
	for i, want := range []string{"Dash", "Site", "API", ""} {
		if repos[i].Linked != want {
			t.Errorf("%s: linked %q, want %q", repos[i].NameWithOwner, repos[i].Linked, want)
		}
	}
}

// The runner lists where its owner's gh can create a repository: the user
// first, then each organisation alphabetically, also one with no
// repositories, marked with whether the user may create there. It creates
// a repository in an organisation, and refuses a bad owner or name without
// running gh.
func TestRunnerGitHubOwnersAndCreateInOrg(t *testing.T) {
	parallel(t)

	s, h, _ := runnerSide(t, 7)
	s.HubUser = 42
	gh, log := fakeGh(t)
	s.Git.GhBin = gh

	if w := ownerCall(h, "GET", "/api/hub/github-owners", "", "7"); w.Code != http.StatusForbidden {
		t.Errorf("owners for someone else: %d", w.Code)
	}
	w := ownerCall(h, "GET", "/api/hub/github-owners", "", "42")
	var list GitHubOwnerList
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &list) != nil {
		t.Fatalf("owners: %d %s", w.Code, w.Body)
	}
	var got []string
	for _, o := range list.Owners {
		got = append(got, fmt.Sprintf("%s org=%v can=%v", o.Login, o.Org, o.CanCreate != nil && *o.CanCreate))
	}
	// Beta and zeta have no repositories (the fake's repo list has none).
	want := []string{"alice org=false can=true", "acme org=true can=true", "Beta org=true can=true", "zeta org=true can=false"}
	if list.User != "alice" || strings.Join(got, "; ") != strings.Join(want, "; ") {
		t.Errorf("owners %s %q, want %q", list.User, got, want)
	}

	// Without GraphQL (no read:org for it), user/orgs, without canCreate.
	if err := os.WriteFile(filepath.Join(filepath.Dir(log), "no-graphql"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	w = ownerCall(h, "GET", "/api/hub/github-owners", "", "42")
	list = GitHubOwnerList{}
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &list) != nil || len(list.Owners) != 2 || list.Owners[1].Login != "acme" || list.Owners[1].CanCreate != nil {
		t.Errorf("owners without GraphQL: %d %s", w.Code, w.Body)
	}

	w = ownerCall(h, "POST", "/api/hub/github-repos", `{"name":"acme/new"}`, "42")
	var repo gitops.GitHubRepo
	if w.Code != http.StatusCreated || json.Unmarshal(w.Body.Bytes(), &repo) != nil || repo.Name != "acme/new" {
		t.Errorf("create in org: %d %s", w.Code, w.Body)
	}
	if b, _ := os.ReadFile(log); !strings.Contains(string(b), "repo create acme/new --private\n") {
		t.Errorf("gh calls:\n%s", b)
	}
	// GitHub's own reason when the org doesn't let the user create.
	w = ownerCall(h, "POST", "/api/hub/github-repos", `{"name":"zeta/new"}`, "42")
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "does not have the correct permissions") {
		t.Errorf("create where not allowed: %d %s", w.Code, w.Body)
	}

	before, _ := os.ReadFile(log)
	for _, name := range []string{"-acme/new", "ac me/new", "acme/new/x", "acme/", "acme/..", "acme/-x", "acme/a b", "acme/né"} {
		w := ownerCall(h, "POST", "/api/hub/github-repos", `{"name":"`+name+`"}`, "42")
		if w.Code != http.StatusBadRequest {
			t.Errorf("%q: %d %s", name, w.Code, w.Body)
		}
	}
	if after, _ := os.ReadFile(log); string(after) != string(before) {
		t.Errorf("gh ran for a bad name:\n%s", after[len(before):])
	}
}
