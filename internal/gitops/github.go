package gitops

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/klahr/dash/internal/model"
)

var prURLRe = regexp.MustCompile(`https://\S+/pull/(\d+)`)

// FindPR returns head's open pull request into base, if there is one.
func (g *Git) FindPR(ctx context.Context, projectID, dir, base, head string) (number int, url string, ok bool, err error) {
	var found []struct {
		Number int    `json:"number"`
		URL    string `json:"url"`
	}
	if err := g.ghJSON(ctx, true, projectID, dir, &found, "pr", "list", "--head", head, "--base", base, "--state", "open", "--json", "number,url"); err != nil {
		return 0, "", false, err
	}
	if len(found) == 0 {
		return 0, "", false, nil
	}
	return found[0].Number, found[0].URL, true, nil
}

// OpenPR returns head's open pull request into base, creating one if there is none.
func (g *Git) OpenPR(ctx context.Context, projectID, dir, base, head, title, body string) (number int, url string, err error) {
	return g.openPR(ctx, projectID, dir, base, head, title, body, false)
}

// OpenDraftPR is OpenPR, creating the pull request as a draft. Where GitHub
// has no draft pull requests (a private repository on a free plan), it is
// created ready for review instead.
func (g *Git) OpenDraftPR(ctx context.Context, projectID, dir, base, head, title, body string) (number int, url string, err error) {
	return g.openPR(ctx, projectID, dir, base, head, title, body, true)
}

func (g *Git) openPR(ctx context.Context, projectID, dir, base, head, title, body string, draft bool) (number int, url string, err error) {
	if number, url, ok, err := g.FindPR(ctx, projectID, dir, base, head); err != nil || ok {
		return number, url, err
	}
	args := []string{"pr", "create", "--base", base, "--head", head, "--title", title, "--body", body}
	var out string
	if draft {
		out, err = g.gh(ctx, projectID, dir, append(args, "--draft")...)
		var ce *CmdError
		if errors.As(err, &ce) && strings.Contains(strings.ToLower(ce.Output), "draft") {
			out, err = g.gh(ctx, projectID, dir, args...)
		}
	} else {
		out, err = g.gh(ctx, projectID, dir, args...)
	}
	if err != nil {
		return 0, "", err
	}
	m := prURLRe.FindStringSubmatch(out)
	if m == nil {
		return 0, "", fmt.Errorf("gh pr create: no pull request URL in output: %s", strings.TrimSpace(out))
	}
	n, _ := strconv.Atoi(m[1])
	return n, m[0], nil
}

// ReadyPR marks draft pull request number ready for review.
func (g *Git) ReadyPR(ctx context.Context, projectID, dir string, number int) error {
	_, err := g.gh(ctx, projectID, dir, "pr", "ready", strconv.Itoa(number))
	return err
}

// ClosePR closes pull request number without merging it, saying why in a
// comment (optional).
func (g *Git) ClosePR(ctx context.Context, projectID, dir string, number int, comment string) error {
	args := []string{"pr", "close", strconv.Itoa(number)}
	if comment != "" {
		args = append(args, "--comment", comment)
	}
	_, err := g.gh(ctx, projectID, dir, args...)
	return err
}

// How a pull request is merged (model.Project.MergeMethod, gh pr merge's
// flags).
const (
	MergeSquash = "squash"
	MergeCommit = "merge"
	MergeRebase = "rebase"
)

// ValidMergeMethod reports a method gh pr merge takes ("" is not one).
func ValidMergeMethod(m string) bool {
	return m == MergeSquash || m == MergeCommit || m == MergeRebase
}

// MergePR merges pull request number with method (MergeSquash,
// MergeCommit or MergeRebase), with the gh account signed in here. It
// never passes --admin, so branch protection always applies, nor
// --delete-branch (Dash deletes the branch on GitHub once it sees the
// merge). When the base branch merges through a merge queue the pull
// request is added to it instead (gh pr merge --auto), and queued is true.
// A pull request GitHub won't merge (a conflict, a failing required check,
// a missing review) is a *CmdError with GitHub's message.
func (g *Git) MergePR(ctx context.Context, projectID, dir string, number int, method string) (queued bool, err error) {
	if !ValidMergeMethod(method) {
		return false, fmt.Errorf("unknown merge method %q", method)
	}
	args := []string{"pr", "merge", strconv.Itoa(number), "--" + method}
	out, err := g.gh(ctx, projectID, dir, args...)
	var ce *CmdError
	if errors.As(err, &ce) && mentionsMergeQueue(ce.Output) {
		// Older gh: a branch with a merge queue takes the pull request
		// only through --auto.
		out, err = g.gh(ctx, projectID, dir, append(args, "--auto")...)
		if err == nil {
			return true, nil
		}
	}
	if err != nil {
		return false, err
	}
	return mentionsMergeQueue(out), nil
}

func mentionsMergeQueue(s string) bool { return strings.Contains(strings.ToLower(s), "merge queue") }

// DefaultMergeMethod is how the repository of the checkout in dir merges
// pull requests when the project doesn't say: the signed-in user's default
// on GitHub (the method last used there) when the repository allows it,
// else the first it allows of squash, merge commit and rebase.
func (g *Git) DefaultMergeMethod(ctx context.Context, projectID, dir string) (string, error) {
	out, err := g.ghQuiet(ctx, projectID, dir, "repo", "view", "--json", "viewerDefaultMergeMethod,squashMergeAllowed,mergeCommitAllowed,rebaseMergeAllowed")
	if err != nil {
		return "", err
	}
	return parseMergeMethod(out)
}

func parseMergeMethod(out string) (string, error) {
	var r struct {
		Default string `json:"viewerDefaultMergeMethod"` // MERGE | SQUASH | REBASE
		Squash  bool   `json:"squashMergeAllowed"`
		Merge   bool   `json:"mergeCommitAllowed"`
		Rebase  bool   `json:"rebaseMergeAllowed"`
	}
	if err := json.Unmarshal([]byte(jsonPart(strings.TrimSpace(out))), &r); err != nil {
		return "", fmt.Errorf("gh repo view: %w", err)
	}
	allowed := map[string]bool{MergeSquash: r.Squash, MergeCommit: r.Merge, MergeRebase: r.Rebase}
	if d := strings.ToLower(r.Default); allowed[d] {
		return d, nil
	}
	for _, m := range []string{MergeSquash, MergeCommit, MergeRebase} {
		if allowed[m] {
			return m, nil
		}
	}
	return "", errors.New("the repository allows no merge method")
}

// GitHubLogin is the login of the gh account signed in here.
func (g *Git) GitHubLogin(ctx context.Context) (string, error) {
	out, err := g.ghQuiet(ctx, "", "", "api", "user", "--jq", ".login")
	if err != nil {
		return "", fmt.Errorf("gh isn't signed in (gh auth login): %w", err)
	}
	return strings.TrimSpace(out), nil
}

// PRStatus is what Dash needs to know about a pull request.
type PRStatus struct {
	State       string `json:"state"`     // OPEN | MERGED | CLOSED
	Mergeable   string `json:"mergeable"` // MERGEABLE | CONFLICTING | UNKNOWN
	HeadRefOid  string `json:"headRefOid"`
	MergeCommit *struct {
		Oid string `json:"oid"`
	} `json:"mergeCommit"`
	Checks  []PRCheck `json:"statusCheckRollup"`
	IsDraft bool      `json:"isDraft"`
	// ReviewDecision is GitHub's verdict when the base branch requires
	// reviews: APPROVED | CHANGES_REQUESTED | REVIEW_REQUIRED, else "".
	ReviewDecision string `json:"reviewDecision"`
	// UpdatedAt is when anything on it last changed (a push, a review, a
	// comment…), as GitHub says it.
	UpdatedAt string `json:"updatedAt,omitempty"`
}

// PRReview is a review submitted on a pull request (GitHub's REST shape).
type PRReview struct {
	ID          int64     `json:"id"`
	User        GHUser    `json:"user"`
	Body        string    `json:"body"`
	State       string    `json:"state"` // APPROVED | CHANGES_REQUESTED | COMMENTED | DISMISSED | PENDING
	SubmittedAt time.Time `json:"submitted_at"`
	CommitID    string    `json:"commit_id"`
	HTMLURL     string    `json:"html_url"`
	Association string    `json:"author_association"`
}

// PRComment is a review comment on a line of a pull request's diff.
type PRComment struct {
	ID       int64  `json:"id"`
	ReviewID int64  `json:"pull_request_review_id"`
	User     GHUser `json:"user"`
	Body     string `json:"body"`
	Path     string `json:"path"`
	Line     int    `json:"line"`
	// OriginalLine is where it was made, for a comment on code changed since.
	OriginalLine int    `json:"original_line"`
	InReplyTo    int64  `json:"in_reply_to_id"`
	HTMLURL      string `json:"html_url"`
	Association  string `json:"author_association"`
}

// IssueComment is a comment in a pull request's conversation tab (GitHub's
// issue comments), not on a line of its diff.
type IssueComment struct {
	ID          int64  `json:"id"`
	User        GHUser `json:"user"`
	Body        string `json:"body"`
	HTMLURL     string `json:"html_url"`
	Association string `json:"author_association"`
}

// Trusted reports an author_association of someone who can push to the
// repository: its owner, a member of the organization owning it, or a
// collaborator. Anyone else on GitHub can comment on a public repository's
// pull requests, so what they write must never reach Claude, which runs
// with the shell allowed.
func Trusted(association string) bool {
	switch association {
	case "OWNER", "MEMBER", "COLLABORATOR":
		return true
	}
	return false
}

// GHUser is a GitHub account as the REST API gives it.
type GHUser struct {
	Login string `json:"login"`
	Type  string `json:"type"` // User | Bot | Organization
}

// Bot reports an app's account (GitHub Actions, Dependabot, a CI or CLA bot).
func (u GHUser) Bot() bool { return u.Type == "Bot" || strings.HasSuffix(u.Login, "[bot]") }

// PRReviews returns the reviews submitted on pull request number, oldest first.
func (g *Git) PRReviews(ctx context.Context, projectID, dir string, number int) ([]PRReview, error) {
	var out []PRReview
	return out, g.ghPages(ctx, projectID, dir, fmt.Sprintf("repos/{owner}/{repo}/pulls/%d/reviews", number), &out)
}

// PRComments returns the review comments on the lines of pull request
// number, oldest first.
func (g *Git) PRComments(ctx context.Context, projectID, dir string, number int) ([]PRComment, error) {
	var out []PRComment
	return out, g.ghPages(ctx, projectID, dir, fmt.Sprintf("repos/{owner}/{repo}/pulls/%d/comments", number), &out)
}

// PRIssueComments returns the comments in the conversation tab of pull
// request number, oldest first.
func (g *Git) PRIssueComments(ctx context.Context, projectID, dir string, number int) ([]IssueComment, error) {
	var out []IssueComment
	return out, g.ghPages(ctx, projectID, dir, fmt.Sprintf("repos/{owner}/{repo}/issues/%d/comments", number), &out)
}

// CommentPR posts body as a comment in pull request number's conversation.
func (g *Git) CommentPR(ctx context.Context, projectID, dir string, number int, body string) error {
	_, err := g.gh(ctx, projectID, dir, "pr", "comment", strconv.Itoa(number), "--body", body)
	return err
}

// ReplyToReviewComment replies to the thread of line comment commentID (the
// thread's first comment: GitHub doesn't take replies to replies) on pull
// request number.
func (g *Git) ReplyToReviewComment(ctx context.Context, projectID, dir string, number int, commentID int64, body string) error {
	_, err := g.gh(ctx, projectID, dir, "api", "-X", "POST",
		fmt.Sprintf("repos/{owner}/{repo}/pulls/%d/comments/%d/replies", number, commentID), "-f", "body="+body)
	return err
}

// LineComment is a new line comment on a pull request (PostLineComment).
type LineComment struct {
	Commit string // the commit it is on: the pull request's head
	Path   string
	// Old: the lines are removed ones, numbered as the file was before (the
	// diff's left side); else as the file is at Commit.
	Old       bool
	StartLine int // the range's first line; 0 or Line for one line
	Line      int
	Body      string
}

// ErrNotInDiff is GitHub refusing a line comment on lines that aren't in
// the pull request's diff (e.g. its head is behind the task's branch).
var ErrNotInDiff = errors.New("the lines aren't in the pull request's diff")

// PostLineComment posts c as a single line comment on pull request number
// (GitHub holds it in a review of its own, ReviewID). Lines GitHub can't
// place in the diff are ErrNotInDiff.
func (g *Git) PostLineComment(ctx context.Context, projectID, dir string, number int, c LineComment) (PRComment, error) {
	side := "RIGHT"
	if c.Old {
		side = "LEFT"
	}
	args := []string{"api", "-X", "POST", fmt.Sprintf("repos/{owner}/{repo}/pulls/%d/comments", number),
		"-f", "body=" + c.Body, "-f", "commit_id=" + c.Commit, "-f", "path=" + c.Path,
		"-F", "line=" + strconv.Itoa(c.Line), "-f", "side=" + side}
	if c.StartLine > 0 && c.StartLine < c.Line {
		args = append(args, "-F", "start_line="+strconv.Itoa(c.StartLine), "-f", "start_side="+side)
	}
	out, err := g.gh(ctx, projectID, dir, args...)
	var ce *CmdError
	if errors.As(err, &ce) && strings.Contains(ce.Output, "HTTP 422") {
		return PRComment{}, fmt.Errorf("%w: %w", ErrNotInDiff, err)
	}
	if err != nil {
		return PRComment{}, err
	}
	var pc PRComment
	if err := json.Unmarshal([]byte(jsonPart(out)), &pc); err != nil || pc.ID == 0 {
		return PRComment{}, fmt.Errorf("gh api: no comment in the answer: %s", strings.TrimSpace(out))
	}
	return pc, nil
}

// PostIssueComment posts body in pull request number's conversation and
// returns the comment (CommentPR doesn't say which it is).
func (g *Git) PostIssueComment(ctx context.Context, projectID, dir string, number int, body string) (IssueComment, error) {
	out, err := g.gh(ctx, projectID, dir, "api", "-X", "POST",
		fmt.Sprintf("repos/{owner}/{repo}/issues/%d/comments", number), "-f", "body="+body)
	if err != nil {
		return IssueComment{}, err
	}
	var ic IssueComment
	if err := json.Unmarshal([]byte(jsonPart(out)), &ic); err != nil || ic.ID == 0 {
		return IssueComment{}, fmt.Errorf("gh api: no comment in the answer: %s", strings.TrimSpace(out))
	}
	return ic, nil
}

// commentPath is the REST path of line comment (issue false) or
// conversation comment (issue true) id.
func commentPath(id int64, issue bool) string {
	if issue {
		return fmt.Sprintf("repos/{owner}/{repo}/issues/comments/%d", id)
	}
	return fmt.Sprintf("repos/{owner}/{repo}/pulls/comments/%d", id)
}

// EditComment replaces the text of a line comment (issue false) or a
// conversation comment (issue true).
func (g *Git) EditComment(ctx context.Context, projectID, dir string, id int64, issue bool, body string) error {
	_, err := g.gh(ctx, projectID, dir, "api", "-X", "PATCH", commentPath(id, issue), "-f", "body="+body)
	return err
}

// DeleteComment deletes a line comment (issue false) or a conversation
// comment (issue true). One already gone is no error.
func (g *Git) DeleteComment(ctx context.Context, projectID, dir string, id int64, issue bool) error {
	_, err := g.gh(ctx, projectID, dir, "api", "-X", "DELETE", commentPath(id, issue))
	var ce *CmdError
	if errors.As(err, &ce) && strings.Contains(ce.Output, "HTTP 404") {
		return nil
	}
	return err
}

// RequestReview asks logins to review pull request number (again).
func (g *Git) RequestReview(ctx context.Context, projectID, dir string, number int, logins []string) error {
	if len(logins) == 0 {
		return nil
	}
	args := []string{"api", "-X", "POST", fmt.Sprintf("repos/{owner}/{repo}/pulls/%d/requested_reviewers", number)}
	for _, l := range logins {
		args = append(args, "-f", "reviewers[]="+l)
	}
	_, err := g.gh(ctx, projectID, dir, args...)
	return err
}

// ReviewThread is a thread of line comments on a pull request.
type ReviewThread struct {
	ID       string // GraphQL node ID, for ResolveReviewThread
	Resolved bool
}

const reviewThreadsQuery = `query($owner:String!,$repo:String!,$n:Int!,$endCursor:String){repository(owner:$owner,name:$repo){pullRequest(number:$n){` +
	`reviewThreads(first:100,after:$endCursor){pageInfo{hasNextPage endCursor}nodes{id isResolved comments(first:1){nodes{databaseId}}}}}}}`

// ReviewThreads returns pull request number's review threads by the REST ID
// of each thread's first comment.
func (g *Git) ReviewThreads(ctx context.Context, projectID, dir string, number int) (map[int64]ReviewThread, error) {
	out, err := g.ghQuiet(ctx, projectID, dir, "api", "graphql", "--paginate",
		"-F", "owner={owner}", "-F", "repo={repo}", "-F", "n="+strconv.Itoa(number), "-f", "query="+reviewThreadsQuery)
	if err != nil {
		return nil, err
	}
	type page struct {
		Data struct {
			Repository struct {
				PullRequest struct {
					ReviewThreads struct {
						Nodes []struct {
							ID         string `json:"id"`
							IsResolved bool   `json:"isResolved"`
							Comments   struct {
								Nodes []struct {
									DatabaseID int64 `json:"databaseId"`
								} `json:"nodes"`
							} `json:"comments"`
						} `json:"nodes"`
					} `json:"reviewThreads"`
				} `json:"pullRequest"`
			} `json:"repository"`
		} `json:"data"`
	}
	threads := map[int64]ReviewThread{}
	err = decodePages(out, "gh api graphql", func(p page) {
		for _, n := range p.Data.Repository.PullRequest.ReviewThreads.Nodes {
			if len(n.Comments.Nodes) > 0 {
				threads[n.Comments.Nodes[0].DatabaseID] = ReviewThread{ID: n.ID, Resolved: n.IsResolved}
			}
		}
	})
	if err != nil {
		return nil, err
	}
	return threads, nil
}

// ResolveReviewThread marks a review thread resolved.
func (g *Git) ResolveReviewThread(ctx context.Context, projectID, dir, threadID string) error {
	_, err := g.gh(ctx, projectID, dir, "api", "graphql",
		"-f", "query=mutation($id:ID!){resolveReviewThread(input:{threadId:$id}){thread{isResolved}}}", "-f", "id="+threadID)
	return err
}

// ghPages GETs every page of a REST list into out (a pointer to a slice).
// gh fills in {owner}/{repo} from dir's remote and prints one JSON array per
// page.
func (g *Git) ghPages(ctx context.Context, projectID, dir, path string, out any) error {
	raw, err := g.ghQuiet(ctx, projectID, dir, "api", "--paginate", path+"?per_page=100")
	if err != nil {
		return err
	}
	var all []json.RawMessage
	if err := decodePages(raw, "gh api "+path, func(page []json.RawMessage) { all = append(all, page...) }); err != nil {
		return err
	}
	b, _ := json.Marshal(all)
	return json.Unmarshal(b, out)
}

// PRCheck is a check run (GitHub Actions etc.) or a commit status.
type PRCheck struct {
	Name       string `json:"name"`       // check run
	Context    string `json:"context"`    // commit status
	Status     string `json:"status"`     // check run: QUEUED | IN_PROGRESS | COMPLETED
	Conclusion string `json:"conclusion"` // check run: SUCCESS | FAILURE | …
	State      string `json:"state"`      // commit status: SUCCESS | FAILURE | ERROR | PENDING
	DetailsURL string `json:"detailsUrl"`
	TargetURL  string `json:"targetUrl"`
}

func (c PRCheck) Label() string {
	if c.Name != "" {
		return c.Name
	}
	return c.Context
}

func (c PRCheck) URL() string {
	if c.DetailsURL != "" {
		return c.DetailsURL
	}
	return c.TargetURL
}

// Failed reports a finished check that didn't pass.
func (c PRCheck) Failed() bool {
	switch c.Conclusion {
	case "FAILURE", "TIMED_OUT", "STARTUP_FAILURE", "ACTION_REQUIRED":
		return true
	}
	return c.State == "FAILURE" || c.State == "ERROR"
}

// Pending reports a check that hasn't finished.
func (c PRCheck) Pending() bool {
	if c.Name != "" {
		return c.Status != "COMPLETED"
	}
	return c.State == "PENDING" || c.State == "EXPECTED"
}

func (g *Git) PRStatus(ctx context.Context, projectID, dir string, number int) (PRStatus, error) {
	var st PRStatus
	err := g.ghJSON(ctx, true, projectID, dir, &st, "pr", "view", strconv.Itoa(number),
		"--json", "state,mergeable,headRefOid,mergeCommit,statusCheckRollup,isDraft,reviewDecision,updatedAt")
	return st, err
}

// prBatch is how many pull requests one PRStatuses query asks about.
const prBatch = 25

// prStatusFields is what PRStatuses asks of each pull request: PRStatus's
// fields, with the checks of its head commit as gh pr view's
// statusCheckRollup has them.
const prStatusFields = `fragment f on PullRequest{state mergeable headRefOid isDraft reviewDecision updatedAt mergeCommit{oid} ` +
	`commits(last:1){nodes{commit{statusCheckRollup{contexts(first:100){pageInfo{hasNextPage}nodes{__typename ` +
	`...on CheckRun{name status conclusion detailsUrl}...on StatusContext{context state targetUrl}}}}}}}}`

// PRStatuses returns the status of each of pull requests numbers in one
// GraphQL query per 25 of them, rather than a gh pr view each, with
// UpdatedAt set. A pull request it couldn't get whole (a query that failed,
// one GitHub didn't return, more than 100 checks) is missing from the map:
// ask PRStatus for it.
func (g *Git) PRStatuses(ctx context.Context, projectID, dir string, numbers []int) map[int]PRStatus {
	out := map[int]PRStatus{}
	for chunk := range slices.Chunk(numbers, prBatch) {
		var q strings.Builder
		q.WriteString("query($owner:String!,$repo:String!){repository(owner:$owner,name:$repo){")
		for _, n := range chunk {
			fmt.Fprintf(&q, "p%d:pullRequest(number:%d){...f}", n, n)
		}
		q.WriteString("}}" + prStatusFields)
		raw, err := g.ghQuiet(ctx, projectID, dir, "api", "graphql",
			"-F", "owner={owner}", "-F", "repo={repo}", "-f", "query="+q.String())
		if err != nil && !strings.Contains(raw, `"data"`) {
			continue // no answer at all: PRStatus for each
		}
		// An error with data (e.g. a pull request that doesn't exist) still
		// gives the others.
		for n, st := range parsePRStatuses(raw) {
			out[n] = st
		}
	}
	return out
}

// parsePRStatuses reads PRStatuses' GraphQL answer, by pull request number.
func parsePRStatuses(raw string) map[int]PRStatus {
	var resp struct {
		Data struct {
			Repository map[string]*struct {
				PRStatus
				Commits struct {
					Nodes []struct {
						Commit struct {
							Rollup *struct {
								Contexts struct {
									PageInfo struct {
										HasNextPage bool `json:"hasNextPage"`
									} `json:"pageInfo"`
									Nodes []PRCheck `json:"nodes"`
								} `json:"contexts"`
							} `json:"statusCheckRollup"`
						} `json:"commit"`
					} `json:"nodes"`
				} `json:"commits"`
			} `json:"repository"`
		} `json:"data"`
	}
	if json.Unmarshal([]byte(jsonPart(raw)), &resp) != nil {
		return nil
	}
	out := map[int]PRStatus{}
	for alias, pr := range resp.Data.Repository {
		n, err := strconv.Atoi(strings.TrimPrefix(alias, "p"))
		if err != nil || pr == nil || pr.State == "" {
			continue
		}
		st := pr.PRStatus
		st.Checks = nil
		if c := pr.Commits.Nodes; len(c) > 0 && c[0].Commit.Rollup != nil {
			if c[0].Commit.Rollup.Contexts.PageInfo.HasNextPage {
				continue // more checks than one page: PRStatus gets them all
			}
			st.Checks = c[0].Commit.Rollup.Contexts.Nodes
		}
		out[n] = st
	}
	return out
}

// RequiredChecks returns the names of the checks the base branch requires
// before pull request number can merge. It is empty when none are required
// or gh can't tell (no branch protection, no permission, an old gh).
func (g *Git) RequiredChecks(ctx context.Context, projectID, dir string, number int) map[string]bool {
	var checks []struct {
		Name string `json:"name"`
	}
	if g.ghJSON(ctx, true, projectID, dir, &checks, "pr", "checks", strconv.Itoa(number), "--required", "--json", "name") != nil {
		return nil // also "no required checks reported", which exits non-zero
	}
	req := make(map[string]bool, len(checks))
	for _, c := range checks {
		req[c.Name] = true
	}
	return req
}

// notCodeRe matches checks that are about the contributor, not the code:
// a contributor licence agreement or a Developer Certificate of Origin.
var notCodeRe = regexp.MustCompile(`(?i)(^|[^a-z])(cla|dco)([^a-z]|$)|license/cla|contributor license|signed[- ]off`)

// NotAboutCode reports a check no change to the code can fix, such as an
// unsigned CLA: sending it to Claude as "fix the code" would only waste a
// fix pass.
func NotAboutCode(c PRCheck) bool {
	return notCodeRe.MatchString(c.Label())
}

// CheckEvents returns, by check name, the event that triggered each check of
// pull request number, e.g. pull_request or pull_request_target ("" for
// commit statuses). It is nil when gh can't tell.
func (g *Git) CheckEvents(ctx context.Context, projectID, dir string, number int) map[string]string {
	// With --json gh exits 0 whatever the checks' state.
	var checks []struct {
		Name  string `json:"name"`
		Event string `json:"event"`
	}
	if g.ghJSON(ctx, true, projectID, dir, &checks, "pr", "checks", strconv.Itoa(number), "--json", "name,event") != nil {
		return nil
	}
	events := make(map[string]string, len(checks))
	for _, c := range checks {
		// Of same-named checks, one the branch triggers wins.
		if e, seen := events[c.Name]; !seen || e == "pull_request_target" {
			events[c.Name] = c.Event
		}
	}
	return events
}

// RunsFromBase reports a check whose workflow runs from the base branch
// (pull_request_target), so no change to the pull request's branch affects it.
func RunsFromBase(event string) bool {
	return event == "pull_request_target"
}

var runIDRe = regexp.MustCompile(`/actions/runs/(\d+)`)

// FailedLog returns the tail of a failed GitHub Actions run's log, or ""
// when the check isn't an Actions run.
func (g *Git) FailedLog(ctx context.Context, projectID, dir string, c PRCheck, lines int) string {
	m := runIDRe.FindStringSubmatch(c.URL())
	if m == nil {
		return ""
	}
	id, _ := strconv.ParseInt(m[1], 10, 64)
	return g.RunFailedLog(ctx, projectID, dir, id, lines)
}

// ghJSON runs gh (without an activity event when quiet) and decodes the
// JSON it prints into v. A decode error names the gh command.
func (g *Git) ghJSON(ctx context.Context, quiet bool, projectID, dir string, v any, args ...string) error {
	out, err := g.ghRun(ctx, !quiet, projectID, dir, args...)
	if err != nil {
		return err
	}
	if err := json.Unmarshal([]byte(jsonPart(out)), v); err != nil {
		return fmt.Errorf("gh %s: %w", strings.Join(args[:min(2, len(args))], " "), err)
	}
	return nil
}

// decodePages decodes each JSON value in raw (gh --paginate prints one per
// page) and passes it to each. A decode error is wrapped with what.
func decodePages[T any](raw, what string, each func(T)) error {
	dec := json.NewDecoder(strings.NewReader(jsonPart(raw)))
	for {
		var page T
		if err := dec.Decode(&page); err == io.EOF {
			return nil
		} else if err != nil {
			return fmt.Errorf("%s: %w", what, err)
		}
		each(page)
	}
}

// jsonPart skips anything gh printed before its JSON (e.g. update notices).
func jsonPart(s string) string {
	if i := strings.IndexAny(s, "[{"); i > 0 {
		return s[i:]
	}
	return s
}

// Run is a GitHub Actions workflow run.
type Run = model.CIRun

// Runs lists the newest workflow runs on branch (or of a tag), newest first.
func (g *Git) Runs(ctx context.Context, projectID, dir, branch string, limit int) ([]Run, error) {
	return g.runList(ctx, projectID, dir, []string{"--branch", branch}, limit)
}

// PushRuns lists the newest workflow runs that pushes started, on any
// branch or tag, newest first: how runs of tags pushed from anywhere are found.
func (g *Git) PushRuns(ctx context.Context, projectID, dir string, limit int) ([]Run, error) {
	return g.runList(ctx, projectID, dir, []string{"--event", "push"}, limit)
}

// RerunRun starts a finished workflow run again: only its failed jobs when
// failedOnly, else all of them.
func (g *Git) RerunRun(ctx context.Context, projectID, dir string, runID int64, failedOnly bool) error {
	args := []string{"run", "rerun", strconv.FormatInt(runID, 10)}
	if failedOnly {
		args = append(args, "--failed")
	}
	_, err := g.gh(ctx, projectID, dir, args...)
	return err
}

// RunFailedLog returns the tail of the failed steps' log of a run.
// The log can run to hundreds of MB, so only its last bytes are kept as gh
// writes it.
func (g *Git) RunFailedLog(ctx context.Context, projectID, dir string, runID int64, lines int) string {
	out := &tailBuffer{max: failedLogKeep}
	err := g.runTo(ctx, true, nil, nil, out, io.Discard, nil, projectID, dir, g.ghBin(), "run", "view", strconv.FormatInt(runID, 10), "--log-failed")
	if err != nil {
		return ""
	}
	return lastLines(strings.TrimSpace(string(out.Bytes())), lines)
}

// failedLogKeep is how many of a failed log's last bytes RunFailedLog keeps
// to take its last lines from.
const failedLogKeep = 1 << 20

// lastLines returns s's last n lines.
func lastLines(s string, n int) string {
	all := strings.Split(strings.TrimRight(s, "\n"), "\n")
	if len(all) > n {
		all = all[len(all)-n:]
	}
	return strings.Join(all, "\n")
}

// tailBuffer is an io.Writer that keeps only about the last max bytes
// written to it, in at most twice that much memory.
type tailBuffer struct {
	max int
	buf []byte
	cut bool // bytes were dropped
}

func (t *tailBuffer) Write(p []byte) (int, error) {
	n := len(p)
	if len(p) >= t.max {
		t.buf = append(t.buf[:0], p[len(p)-t.max:]...)
		t.cut = true
		return n, nil
	}
	if len(t.buf)+len(p) > 2*t.max {
		drop := len(t.buf) + len(p) - t.max
		t.buf = t.buf[:copy(t.buf, t.buf[drop:])]
		t.cut = true
	}
	t.buf = append(t.buf, p...)
	return n, nil
}

// Bytes returns the bytes kept, from the start of a line if any were
// dropped.
func (t *tailBuffer) Bytes() []byte {
	b := t.buf
	if len(b) > t.max {
		b, t.cut = b[len(b)-t.max:], true
	}
	if t.cut {
		if i := bytes.IndexByte(b, '\n'); i >= 0 {
			b = b[i+1:]
		}
	}
	return b
}
