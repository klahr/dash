package gitops

import (
	"context"
	"encoding/json"
	"fmt"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

// SameRemote reports whether two origin URLs name the same repository:
// https and ssh forms of one GitHub repository are the same (as RepoName
// sees them, ignoring case, credentials and a trailing .git), and anything
// else (a local path) must match once cleaned.
func SameRemote(a, b string) bool {
	a, b = strings.TrimSpace(a), strings.TrimSpace(b)
	if a == "" || b == "" {
		return false
	}
	if na, nb := RepoName(a), RepoName(b); na != "" || nb != "" {
		return na != "" && strings.EqualFold(na, nb)
	}
	clean := func(s string) string {
		s = strings.TrimPrefix(s, "file://")
		return strings.TrimSuffix(filepath.Clean(strings.TrimSuffix(strings.TrimSuffix(s, "/"), ".git")), "/")
	}
	return clean(a) == clean(b)
}

// RemoteRepo is the last part of a remote's path, without .git: the folder
// name `git clone` would pick ("" when there is none). A local path may
// use '\' as Windows does.
func RemoteRepo(remote string) string {
	r := strings.TrimRight(strings.TrimSpace(remote), `/\`)
	if i := strings.LastIndexAny(r, `/:\`); i >= 0 {
		r = r[i+1:]
	}
	r = strings.TrimSuffix(r, ".git")
	if r == "." || r == ".." {
		return ""
	}
	return path.Base(r)
}

// GitHubListing is one repository in the signed-in user's `gh repo list`
// (or one of their organisations').
type GitHubListing struct {
	Name          string    `json:"name"`
	NameWithOwner string    `json:"nameWithOwner"`
	Owner         string    `json:"owner"` // from NameWithOwner
	Description   string    `json:"description"`
	IsPrivate     bool      `json:"isPrivate"`
	IsFork        bool      `json:"isFork"`
	IsArchived    bool      `json:"isArchived"`
	UpdatedAt     time.Time `json:"updatedAt"`
	URL           string    `json:"url"`
}

// ghListFields are the fields one `gh repo list` call asks for.
const ghListFields = "name,nameWithOwner,description,isPrivate,isFork,isArchived,updatedAt,url"

// maxGitHubRepos caps one owner's listing; maxGitHubOrgs how many of the
// user's organisations are listed too.
const (
	maxGitHubRepos = 400
	maxGitHubOrgs  = 20
)

var ghOwnerRe = regexp.MustCompile(`^[A-Za-z0-9](?:[A-Za-z0-9-]{0,38})$`)

// ParseGitHubRepos reads `gh repo list --json …` output. Description may
// be null or missing; Owner is filled in from NameWithOwner.
func ParseGitHubRepos(out string) ([]GitHubListing, error) {
	out = strings.TrimSpace(out)
	if out == "" {
		return []GitHubListing{}, nil
	}
	var raw []struct {
		GitHubListing
		Description *string `json:"description"`
	}
	if err := json.Unmarshal([]byte(jsonPart(out)), &raw); err != nil {
		return nil, fmt.Errorf("gh repo list: %w", err)
	}
	repos := make([]GitHubListing, 0, len(raw))
	for _, r := range raw {
		x := r.GitHubListing
		if r.Description != nil {
			x.Description = strings.TrimSpace(*r.Description)
		}
		if x.NameWithOwner == "" {
			continue
		}
		x.Owner, _, _ = strings.Cut(x.NameWithOwner, "/")
		repos = append(repos, x)
	}
	return repos, nil
}

// GitHubRepos lists the repositories of gh's signed-in user and of the
// organisations they belong to: one `gh repo list` per owner. user is the
// login; the user's own repositories come first, then each organisation's,
// most recently updated first within each. An organisation that can't be
// listed (gh without the read:org scope) is skipped.
func (g *Git) GitHubRepos(ctx context.Context) (user string, repos []GitHubListing, err error) {
	user, err = g.ghQuiet(ctx, "", "", "api", "user", "--jq", ".login")
	if err != nil {
		return "", nil, fmt.Errorf("gh isn't signed in (gh auth login): %w", err)
	}
	user = strings.TrimSpace(user)
	list := func(owner string) ([]GitHubListing, error) {
		args := []string{"repo", "list"}
		if owner != "" {
			args = append(args, owner)
		}
		args = append(args, "--limit", fmt.Sprint(maxGitHubRepos), "--json", ghListFields)
		out, err := g.ghQuiet(ctx, "", "", args...)
		if err != nil {
			return nil, err
		}
		return ParseGitHubRepos(out)
	}
	if repos, err = list(""); err != nil {
		return user, nil, fmt.Errorf("gh repo list: %w", err)
	}
	byTime := func(rs []GitHubListing) {
		sort.SliceStable(rs, func(i, j int) bool { return rs[i].UpdatedAt.After(rs[j].UpdatedAt) })
	}
	byTime(repos)
	orgs, _ := g.ghQuiet(ctx, "", "", "api", "user/orgs", "--jq", ".[].login")
	n := 0
	for _, org := range strings.Fields(orgs) {
		if !ghOwnerRe.MatchString(org) || strings.EqualFold(org, user) {
			continue
		}
		if n++; n > maxGitHubOrgs {
			break
		}
		rs, err := list(org)
		if err != nil {
			continue
		}
		byTime(rs)
		repos = append(repos, rs...)
	}
	return user, repos, nil
}

// GitHubOwner is an account a new repository can be created in: gh's
// signed-in user, or one of their organisations. CanCreate is whether
// GitHub lets the user create repositories there (nil when gh couldn't say).
type GitHubOwner struct {
	Login     string `json:"login"`
	Org       bool   `json:"org"`
	CanCreate *bool  `json:"canCreate,omitempty"`
}

// GhOwnersQuery asks for the user's organisations, and whether their role
// and the organisation's policy let them create repositories in each, in
// one call.
const GhOwnersQuery = `query{viewer{organizations(first:100){nodes{login viewerCanCreateRepositories}}}}`

// GitHubOwners lists where gh's signed-in user can create a repository:
// themselves first, then their organisations alphabetically (each also
// one with no repositories yet). When GraphQL can't list the
// organisations it falls back to `gh api user/orgs`, without CanCreate.
func (g *Git) GitHubOwners(ctx context.Context) ([]GitHubOwner, error) {
	user, err := g.ghQuiet(ctx, "", "", "api", "user", "--jq", ".login")
	if err != nil {
		return nil, fmt.Errorf("gh isn't signed in (gh auth login): %w", err)
	}
	user = strings.TrimSpace(user)
	yes := true
	owners := []GitHubOwner{{Login: user, CanCreate: &yes}}
	var orgs []GitHubOwner
	if out, err := g.ghQuiet(ctx, "", "", "api", "graphql", "-f", "query="+GhOwnersQuery); err == nil {
		var raw struct {
			Data struct {
				Viewer struct {
					Organizations struct {
						Nodes []struct {
							Login     string `json:"login"`
							CanCreate *bool  `json:"viewerCanCreateRepositories"`
						} `json:"nodes"`
					} `json:"organizations"`
				} `json:"viewer"`
			} `json:"data"`
		}
		if err := json.Unmarshal([]byte(jsonPart(out)), &raw); err == nil {
			orgs = []GitHubOwner{}
			for _, n := range raw.Data.Viewer.Organizations.Nodes {
				orgs = append(orgs, GitHubOwner{Login: n.Login, Org: true, CanCreate: n.CanCreate})
			}
		}
	}
	if orgs == nil {
		out, err := g.ghQuiet(ctx, "", "", "api", "user/orgs", "--jq", ".[].login")
		if err != nil {
			return nil, fmt.Errorf("gh can't list your organizations (gh auth refresh -s read:org): %w", err)
		}
		for _, o := range strings.Fields(out) {
			orgs = append(orgs, GitHubOwner{Login: o, Org: true})
		}
	}
	seen := map[string]bool{strings.ToLower(user): true}
	for _, o := range orgs {
		if !ghOwnerRe.MatchString(o.Login) || seen[strings.ToLower(o.Login)] {
			continue
		}
		seen[strings.ToLower(o.Login)] = true
		owners = append(owners, o)
	}
	sort.SliceStable(owners[1:], func(i, j int) bool {
		return strings.ToLower(owners[1+i].Login) < strings.ToLower(owners[1+j].Login)
	})
	return owners, nil
}

var ghRepoNameRe = regexp.MustCompile(`^[A-Za-z0-9._-]{1,100}$`)

// ValidGitHubOwner reports whether owner can be a GitHub user or
// organisation login.
func ValidGitHubOwner(owner string) bool { return ghOwnerRe.MatchString(owner) }

// ValidGitHubRepoName reports whether name can be a GitHub repository's
// name (without its owner).
func ValidGitHubRepoName(name string) bool {
	return ghRepoNameRe.MatchString(name) && name != "." && name != ".." && !strings.HasPrefix(name, "-")
}

// CreateEmptyGitHubRepo creates the repository name (REPO for the signed-in
// user, or OWNER/REPO) on GitHub with gh, with nothing in it, and returns it.
func (g *Git) CreateEmptyGitHubRepo(ctx context.Context, name string, private bool) (GitHubRepo, error) {
	name = strings.TrimSpace(name)
	owner, short, hasOwner := strings.Cut(name, "/")
	if !hasOwner {
		owner, short = "", owner
	}
	if !ValidGitHubRepoName(short) || (hasOwner && !ValidGitHubOwner(owner)) {
		return GitHubRepo{}, fmt.Errorf("%q isn't a repository name", name)
	}
	vis := "--public"
	if private {
		vis = "--private"
	}
	if _, err := g.gh(ctx, "", "", "repo", "create", name, vis); err != nil {
		return GitHubRepo{}, err
	}
	repo, ok, err := g.LookupGitHubRepo(ctx, name)
	if err == nil && !ok {
		err = fmt.Errorf("gh created %s but can't find it", name)
	}
	return repo, err
}

// CheckoutChanges lists the files with uncommitted changes to tracked files
// (staged or not) in dir's checkout: what a merge moving its branch could
// clash with. Untracked files aren't listed.
func (g *Git) CheckoutChanges(ctx context.Context, projectID, dir string) ([]string, error) {
	out, err := g.gitQuiet(ctx, projectID, dir, "diff", "HEAD", "--name-only", "-z", "--no-renames", "--")
	if err != nil {
		return nil, err
	}
	var files []string
	for _, f := range strings.Split(out, "\x00") {
		if f != "" {
			files = append(files, f)
		}
	}
	return files, nil
}

// CheckedOut is the branch checked out in dir, or "" (detached, or not a
// repository).
func (g *Git) CheckedOut(ctx context.Context, projectID, dir string) string {
	out, err := g.gitQuiet(ctx, projectID, dir, "symbolic-ref", "-q", "--short", "HEAD")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(out)
}
