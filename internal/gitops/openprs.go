package gitops

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// OpenPR is an open pull request of a repository, as gh pr list has it:
// what the build watcher needs to draft a task for it (see ci.draftPRs).
type OpenPR struct {
	Number    int       `json:"number"`
	Title     string    `json:"title"`
	URL       string    `json:"url"`
	Body      string    `json:"body"`
	Author    PRAuthor  `json:"author"`
	HeadRef   string    `json:"headRefName"`
	BaseRef   string    `json:"baseRefName"`
	IsDraft   bool      `json:"isDraft"`
	CrossRepo bool      `json:"isCrossRepository"`
	Labels    []PRLabel `json:"labels"`
	CreatedAt time.Time `json:"createdAt"`
	Additions int       `json:"additions"`
	Deletions int       `json:"deletions"`
	Changed   int       `json:"changedFiles"`
}

// PRAuthor is a pull request's author as gh pr list gives it. An app's
// login is "app/<name>" there (e.g. "app/dependabot").
type PRAuthor struct {
	Login string `json:"login"`
	IsBot bool   `json:"is_bot"`
}

// PRLabel is one of a pull request's labels.
type PRLabel struct {
	Name string `json:"name"`
}

// Bot reports an app's account, such as Dependabot or Renovate.
func (a PRAuthor) Bot() bool {
	return a.IsBot || strings.HasPrefix(a.Login, "app/") || strings.HasSuffix(a.Login, "[bot]")
}

// Name is the author's login without gh's "app/" or GitHub's "[bot]".
func (a PRAuthor) Name() string {
	n := strings.TrimPrefix(a.Login, "app/")
	return strings.TrimSuffix(n, "[bot]")
}

// DependencyBot reports a pull request by a dependency update bot:
// Dependabot or Renovate.
func (pr OpenPR) DependencyBot() bool {
	if !pr.Author.Bot() {
		return false
	}
	switch strings.ToLower(pr.Author.Name()) {
	case "dependabot", "dependabot-preview", "renovate", "renovate-bot":
		return true
	}
	return false
}

// openPRFields are what OpenPRs asks gh pr list of each pull request.
const openPRFields = "number,title,url,body,author,headRefName,baseRefName,isDraft,isCrossRepository,labels,createdAt,additions,deletions,changedFiles"

// OpenPRs lists the repository's open pull requests, newest first, at most
// limit of them.
func (g *Git) OpenPRs(ctx context.Context, projectID, dir string, limit int) ([]OpenPR, error) {
	out, err := g.ghQuiet(ctx, projectID, dir, "pr", "list", "--state", "open",
		"--limit", strconv.Itoa(max(limit, 1)), "--json", openPRFields)
	if err != nil {
		return nil, err
	}
	var prs []OpenPR
	if err := json.Unmarshal([]byte(jsonPart(out)), &prs); err != nil {
		return nil, fmt.Errorf("gh pr list: %w", err)
	}
	return prs, nil
}
