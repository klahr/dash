package api

// Deploys and what they deploy: each environment takes the candidates of
// its source (GET /api/projects/{pid}/environments/{env}/candidates):
// commits on the default branch (source main), release tags, pre-releases
// only where included (source releases), or what is live on the
// environment it promotes from (source promote). The deploy endpoint and
// the deploy tool refuse anything else (checkCandidate); rollbacks to a
// commit without a release tag are refused where the source is releases
// (tagsOnlyCheck). Each deploy records the release tag on its commit
// (model.Deploy.Tag). A release tag's own deploy (model.DeployByRelease)
// always may.
//
// Tags live in the project's clone, where its code is: on a hub, a runner
// answers (POST /api/hub/projects/{hpid}/deploys/tags); elsewhere, this
// computer. The runner that runs a deploy checks again when it starts it,
// so a deploy queued before the setting was turned on doesn't slip through.

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/klahr/dash/internal/gitops"
	"github.com/klahr/dash/internal/model"
	"github.com/klahr/dash/internal/release"
	"github.com/klahr/dash/internal/store"
	"github.com/klahr/dash/internal/tunnel"
)

// maxPickTags caps the tags Deploy's picker lists (the newest ones).
const maxPickTags = 30

// tagsTimeout bounds asking for tags (fetching origin's first, if need be).
const tagsTimeout = 30 * time.Second

// tagsQuery asks, where the project's code is, for its release tags: those
// in Format (the project's tag format).
type tagsQuery struct {
	Format string `json:"format"`
	// List: list the tags, newest first (at most maxPickTags), each
	// compared with Live (a commit id, "" none): how far ahead or behind.
	List bool   `json:"list,omitempty"`
	Live string `json:"live,omitempty"`
	// Commit: resolve this commit too, and name the release tags on it.
	Commit string `json:"commit,omitempty"`
	// Branch: with Commit, say whether the commit is on origin's Branch
	// (deployTags.OnBranch); with Commits, list that many of Branch's
	// newest commits (deployTags.BranchCommits). A runner from before
	// leaves both out.
	Branch  string `json:"branch,omitempty"`
	Commits int    `json:"commits,omitempty"`
}

// releaseTag is a release tag in Deploy's picker.
type releaseTag struct {
	Tag    string `json:"tag"`
	Commit string `json:"commit"`
	// Compared: Ahead and Behind are known (there is a live commit, and git
	// could count): the commits the tag has that the live one hasn't, and
	// the other way round.
	Compared bool `json:"compared"`
	Ahead    int  `json:"ahead"`
	Behind   int  `json:"behind"`
	// Build is how the tag's release build went, as this Dash (the hub,
	// on a hub) follows it; the hub fills it in (addTagBuilds).
	Build *tagBuild `json:"build,omitempty"`
}

// deployTags answers a tagsQuery.
type deployTags struct {
	Tags []releaseTag `json:"tags"`
	// Live is the commit the tags were compared with, if any.
	Live string `json:"live,omitempty"`
	// Commit is the full id of the commit asked about, CommitTags the
	// release tags on it (highest version first).
	Commit     string   `json:"commit,omitempty"`
	CommitTags []string `json:"commit_tags,omitempty"`
	// CommitBuild is the build of CommitTags[0], if it has any.
	CommitBuild *tagBuild `json:"commit_build,omitempty"`
	// Format is the project's tag format.
	Format string `json:"format"`
	// OnBranch says whether Commit is on origin's branch asked about (nil:
	// not asked, or a runner that doesn't say).
	OnBranch *bool `json:"on_branch,omitempty"`
	// BranchCommits are the branch's newest commits, newest first.
	BranchCommits []model.CommitInfo `json:"branch_commits,omitempty"`
}

// releaseTagsOf answers q for p where its code is: a runner of a hub's
// project, else this computer.
func (sv *service) releaseTagsOf(ctx context.Context, p model.Project, q tagsQuery) (deployTags, error) {
	s := sv.s
	if !s.hub() {
		return s.tagsHere(ctx, p, q)
	}
	run, _, err := sv.projectRunner(ctx, p, "")
	if err != nil {
		return deployTags{}, err
	}
	var out deployTags
	err = s.runnerCall(ctx, run.ID, http.MethodPost, deployPath(p.ID, "tags"), q, &out)
	return out, err
}

// errNoCommit: the commit a tagsQuery asks about isn't in the project's
// clone, even after fetching origin's.
var errNoCommit = errors.New("no commit")

// isNoCommit says err is tagsHere's errNoCommit, here or from a runner
// (which answers it 400, "bad request: no commit …").
func isNoCommit(err error) bool {
	if errors.Is(err, errNoCommit) {
		return true
	}
	var ce *tunnel.CallError
	return errors.As(err, &ce) && ce.Status == http.StatusBadRequest && strings.Contains(ce.Reply, ": "+errNoCommit.Error()+" ")
}

// tagsHere answers q in p's clone here. When the commit asked about has no
// release tag here, origin's tags are fetched and it is looked at again.
func (s *Server) tagsHere(ctx context.Context, p model.Project, q tagsQuery) (deployTags, error) {
	f, err := release.ParseFormat(q.Format)
	if err != nil {
		return deployTags{}, fmt.Errorf("%w: the project's tag format %q is invalid: %v; fix it in the project settings", errBadRequest, q.Format, err)
	}
	out := deployTags{Tags: []releaseTag{}, Format: f.String()}
	if s.Git == nil {
		return out, fmt.Errorf("%w: this Dash can't read the project's git tags", errBadRequest)
	}
	if q.List {
		s.fetchTagsNow(ctx, p) // the picker lists what origin has
	}
	refs, err := s.Git.TagCommits(ctx, p.ID, p.Path)
	if err != nil {
		return out, err
	}
	if c := strings.TrimSpace(q.Commit); c != "" {
		if gitops.CheckRev(c) != nil {
			return out, fmt.Errorf("%w: %q isn't a commit", errBadRequest, c)
		}
		full, err := s.Git.Commit(ctx, p.ID, p.Path, c)
		if err != nil || full == "" {
			// Not fetched yet, perhaps: fetch the branch asked about (else
			// the tags) and look again.
			b := strings.TrimSpace(q.Branch)
			if b != "" && gitops.CheckRev(b) == nil && s.fetchBranchNow(ctx, p, b) || b == "" && s.fetchTagsNow(ctx, p) {
				full, err = s.Git.Commit(ctx, p.ID, p.Path, c)
			}
		}
		if err != nil || full == "" {
			return out, fmt.Errorf("%w: %w %s in %s", errBadRequest, errNoCommit, c, p.Name)
		}
		out.Commit = full
		out.CommitTags = releaseTagsAt(f, refs, full)
		if len(out.CommitTags) == 0 && !q.List && s.fetchTagsNow(ctx, p) {
			if refs, err = s.Git.TagCommits(ctx, p.ID, p.Path); err == nil {
				out.CommitTags = releaseTagsAt(f, refs, full)
			}
		}
		if b := strings.TrimSpace(q.Branch); b != "" {
			if gitops.CheckRev(b) != nil {
				return out, fmt.Errorf("%w: %q isn't a branch", errBadRequest, b)
			}
			if ref := s.branchRef(ctx, p, b); ref != "" {
				on := s.Git.Contains(ctx, p.ID, p.Path, full, ref)
				if !on && s.fetchBranchNow(ctx, p, b) {
					on = s.Git.Contains(ctx, p.ID, p.Path, full, ref)
				}
				out.OnBranch = &on
			}
		}
	}
	if b := strings.TrimSpace(q.Branch); b != "" && q.Commits > 0 && gitops.CheckRev(b) == nil {
		s.fetchBranchNow(ctx, p, b)
		n := min(q.Commits, maxPickTags)
		if ref := s.branchRef(ctx, p, b); ref != "" {
			if cs, err := s.Git.Commits(ctx, p.ID, p.Path, ref, "", n, n); err == nil {
				out.BranchCommits = cs
			}
		}
	}
	if !q.List {
		return out, nil
	}
	if gitops.IsSHA(q.Live) {
		out.Live = q.Live
	}
	byName := map[string]string{}
	names := make([]string, 0, len(refs))
	for _, r := range refs {
		byName[r.Name] = r.Commit
		names = append(names, r.Name)
	}
	for _, t := range f.SortTags(names) {
		if len(out.Tags) >= maxPickTags {
			break
		}
		rt := releaseTag{Tag: t.Name, Commit: byName[t.Name]}
		switch {
		case out.Live == "":
		case rt.Commit == out.Live:
			rt.Compared = true
		default:
			if a, b, err := s.Git.CommitsApart(ctx, p.ID, p.Path, out.Live, rt.Commit); err == nil {
				rt.Ahead, rt.Behind, rt.Compared = a, b, true
			}
		}
		out.Tags = append(out.Tags, rt)
	}
	return out, nil
}

// releaseTagsAt are the tags among refs in format f on commit full,
// highest version first.
func releaseTagsAt(f release.Format, refs []gitops.TagRef, full string) []string {
	var names []string
	for _, r := range refs {
		if r.Commit == full {
			names = append(names, r.Name)
		}
	}
	var out []string
	for _, t := range f.SortTags(names) {
		out = append(out, t.Name)
	}
	return out
}

// fetchTagsNow fetches origin's tags into p's clone here, waiting a little
// at most; it reports whether it could.
func (s *Server) fetchTagsNow(ctx context.Context, p model.Project) bool {
	if p.RemoteURL == "" && s.Git.RemoteURL(ctx, p.ID, p.Path) == "" {
		return false
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	err := s.withRemote(ctx, p.ID, func() error {
		_, err := s.Git.FetchTags(ctx, p.ID, p.Path)
		return err
	})
	return err == nil
}

// fetchBranchNow fetches origin's branch into p's clone here, waiting a
// little at most; it reports whether it could.
func (s *Server) fetchBranchNow(ctx context.Context, p model.Project, branch string) bool {
	if p.RemoteURL == "" && s.Git.RemoteURL(ctx, p.ID, p.Path) == "" {
		return false
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	return s.withRemote(ctx, p.ID, func() error { return s.Git.FetchBranch(ctx, p.ID, p.Path, branch, false) }) == nil
}

// branchRef is the ref of branch that deploys go by in p's clone here:
// origin's, else (a repository without origin) the local branch; "" when
// neither is there.
func (s *Server) branchRef(ctx context.Context, p model.Project, branch string) string {
	for _, ref := range []string{"refs/remotes/origin/" + branch, "refs/heads/" + branch} {
		if c, err := s.Git.Commit(ctx, p.ID, p.Path, ref); err == nil && c != "" {
			return ref
		}
	}
	return ""
}

// candidateWord names what e's source deploys: "a commit on main", "a
// release tag", "what is live on staging".
func candidateWord(e model.Environment) string {
	switch e.SourceKind() {
	case model.SourceReleases:
		if e.IncludePrereleases {
			return "a release tag"
		}
		return "a final release tag"
	case model.SourcePromote:
		return "what is live on " + e.PromotesFrom()
	}
	return "a commit on the default branch"
}

// checkCandidate refuses a deploy of ref ("": the branch's tip) to e of p
// (whose source isn't promote) that isn't one of e's candidates: with
// source releases, a commit without a release tag, or with pre-release
// tags only where pre-releases aren't included; with source main, a commit
// origin's default branch doesn't have (checked when onBranch). It returns
// ref pinned to its full commit id where p's code is, so the checks
// (deployBlocks), the approver and the runner all see the same commit (a
// tag or branch named like a commit id that is another commit is refused:
// git would deploy that one), and the release tag on it, if any. A commit
// neither the clone nor origin has is refused when onBranch. When the
// code can't be asked now, a commit for source main goes as it is: the
// runner that starts the deploy refuses a commit that ref doesn't begin
// (deployCommitOf).
func (sv *service) checkCandidate(p model.Project, e model.Environment, ref string, onBranch bool) (string, string, error) {
	releases := e.TakesReleasesOnly()
	if ref == "" {
		if releases {
			return "", "", fmt.Errorf("%w: %s only deploys release tags: pick a release tag to deploy, not the tip of %s", errConflict, e.Name, p.DefaultBranch)
		}
		return "", "", nil
	}
	q := tagsQuery{Format: p.TagFormat, Commit: ref}
	if onBranch && !releases {
		q.Branch = p.DefaultBranch
	}
	if !releases && q.Branch == "" && !gitops.IsSHA(ref) {
		return ref, "", nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), tagsTimeout)
	defer cancel()
	got, err := sv.releaseTagsOf(ctx, p, q)
	if err != nil {
		if releases {
			return "", "", fmt.Errorf("%w: %s only deploys release tags, and Dash couldn't tell whether %s is tagged: %v", errConflict, e.Name, gitops.ShortSHA(ref), err)
		}
		if q.Branch != "" && isNoCommit(err) {
			return "", "", fmt.Errorf("%w: %s deploys commits on %s, and neither the project's clone nor origin has %s", errConflict, e.Name, p.DefaultBranch, gitops.ShortSHA(ref))
		}
		return ref, "", nil
	}
	full := ref
	if gitops.IsSHA(ref) && got.Commit != "" {
		if !strings.HasPrefix(got.Commit, ref) {
			return "", "", fmt.Errorf("%w: %s names a tag or branch (commit %s), not a commit with that id; deploy it by its full commit id", errConflict, ref, gitops.ShortSHA(got.Commit))
		}
		full = got.Commit
	}
	tags := got.CommitTags
	if releases {
		if len(tags) == 0 {
			return "", "", untaggedErr(e, ref, "")
		}
		if !e.IncludePrereleases {
			f, _ := release.ParseFormat(p.TagFormat)
			if tags = slices.DeleteFunc(slices.Clone(tags), f.IsPre); len(tags) == 0 {
				return "", "", fmt.Errorf("%w: %s takes final releases only, and %s is a pre-release; deploy a final release, or turn on Include pre-releases (Project settings → Deploy)",
					errConflict, e.Name, got.CommitTags[0])
			}
		}
		return full, tags[0], nil
	}
	if got.OnBranch != nil && !*got.OnBranch {
		return "", "", fmt.Errorf("%w: %s deploys commits on %s, and origin/%s doesn't have %s: merge it first", errConflict, e.Name, p.DefaultBranch, p.DefaultBranch, gitops.ShortSHA(full))
	}
	tag := ""
	if len(tags) > 0 {
		tag = tags[0]
	}
	return full, tag, nil
}

// tagsOnlyCheck refuses a rollback to ref of e of p when e deploys release
// tags only and ref has none (one deployed before e's source was
// releases); what names ref in the error ("the deploy to roll back to").
// It returns the release tag on ref, if it looked. A rollback may go back
// to a pre-release: it was live there.
func (sv *service) tagsOnlyCheck(p model.Project, e model.Environment, ref, what string) (string, error) {
	if !e.TakesReleasesOnly() {
		return "", nil
	}
	if ref == "" {
		return "", fmt.Errorf("%w: %s only deploys release tags: pick a release tag to deploy, not the tip of %s", errConflict, e.Name, p.DefaultBranch)
	}
	ctx, cancel := context.WithTimeout(context.Background(), tagsTimeout)
	defer cancel()
	got, err := sv.releaseTagsOf(ctx, p, tagsQuery{Format: p.TagFormat, Commit: ref})
	if err != nil {
		return "", fmt.Errorf("%w: %s only deploys release tags, and Dash couldn't tell whether %s is tagged: %v", errConflict, e.Name, gitops.ShortSHA(ref), err)
	}
	if len(got.CommitTags) == 0 {
		return "", untaggedErr(e, ref, what)
	}
	return got.CommitTags[0], nil
}

// untaggedError is why an environment that deploys release tags only
// refuses a commit: it has none. It is a conflict (errConflict).
type untaggedError struct{ msg string }

func (e untaggedError) Error() string { return errConflict.Error() + ": " + e.msg }
func (e untaggedError) Unwrap() error { return errConflict }

// untaggedErr says e refuses commit, which has no release tag.
func untaggedErr(e model.Environment, commit, what string) error {
	name := gitops.ShortSHA(commit)
	if what != "" {
		name += " (" + what + ")"
	}
	return untaggedError{fmt.Sprintf("%s only deploys release tags; %s isn't tagged", e.Name, name)}
}

// errRemovedCommitTags refuses GET …/deploys/tags?commit=, the lookup
// History's "Deploy to…" made: a deploy starts from its environment now.
var errRemovedCommitTags = fmt.Errorf("%w: ?commit= was removed (History's Deploy to… is gone): deploy from the environment, "+
	"whose candidates GET /api/projects/{pid}/environments/{env}/candidates lists", errBadRequest)

// deployTagsRoute handles GET /api/projects/{pid}/deploys/tags
// ?environment=: the project's release tags, newest first, each compared
// with what the environment runs now, with its release build
// (addTagBuilds). With an environment, only the tags it takes: none with
// source promote, no pre-releases with source releases unless included.
func (s *Server) deployTagsRoute(w http.ResponseWriter, r *http.Request) {
	sv, p, ok := s.project(w, r)
	if !ok {
		return
	}
	if r.URL.Query().Has("commit") {
		writeErr(w, errRemovedCommitTags)
		return
	}
	q := tagsQuery{Format: p.TagFormat, List: true}
	var e model.Environment
	if env := r.URL.Query().Get("environment"); env != "" {
		if e, ok = p.Environment(env); !ok {
			writeErr(w, fmt.Errorf("%w: the project has no environment %q", errBadRequest, env))
			return
		}
		if live, ok := sv.data.LiveDeploy(p.ID, e.Name); ok {
			q.Live = live.Commit
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), tagsTimeout)
	defer cancel()
	out, err := sv.releaseTagsOf(ctx, p, q)
	if err != nil {
		writeErr(w, err)
		return
	}
	if e.Name != "" {
		out.Tags = tagsTaken(p, e, out.Tags)
	}
	s.addTagBuilds(p, &out)
	writeJSON(w, http.StatusOK, out)
}

// tagsTaken are the tags of tags that e takes, by its source: none with
// source promote, and no pre-releases with source releases unless it
// includes them.
func tagsTaken(p model.Project, e model.Environment, tags []releaseTag) []releaseTag {
	switch {
	case e.PromotesFrom() != "":
		return []releaseTag{}
	case e.TakesReleasesOnly() && !e.IncludePrereleases:
		f, _ := release.ParseFormat(p.TagFormat)
		return slices.DeleteFunc(tags, func(t releaseTag) bool { return f.IsPre(t.Tag) })
	}
	return tags
}

// maxCandidateCommits is how many of the default branch's newest commits
// an environment with source main lists as its candidates.
const maxCandidateCommits = 20

// deployCandidate is one thing an environment may deploy.
type deployCandidate struct {
	Commit  string `json:"commit"`
	Subject string `json:"subject,omitempty"`
	// Tag is the release tag on Commit (the highest), if any; Prerelease
	// says it is a pre-release.
	Tag        string `json:"tag,omitempty"`
	Prerelease bool   `json:"prerelease,omitempty"`
	// Build is how Tag's release build went: a deploy of it waits while
	// it runs, and is refused when it failed, unless deployed anyway.
	Build *tagBuild `json:"build,omitempty"`
	// Compared, Ahead and Behind: as releaseTag's, against Live.
	Compared bool `json:"compared"`
	Ahead    int  `json:"ahead"`
	Behind   int  `json:"behind"`
	// Live: it is what the environment runs now.
	Live bool `json:"live,omitempty"`
	// Promote is, with source promote, the deploy live on the environment
	// promoted from: a deploy without a commit deploys it as it is.
	Promote *model.Deploy `json:"promote,omitempty"`
}

// envCandidates answers GET …/environments/{env}/candidates.
type envCandidates struct {
	Environment        string `json:"environment"`
	Source             string `json:"source"`
	PromoteFrom        string `json:"promote_from,omitempty"`
	IncludePrereleases bool   `json:"include_prereleases,omitempty"`
	// Live is the commit live on the environment, if any.
	Live       string            `json:"live,omitempty"`
	Format     string            `json:"format"`
	Candidates []deployCandidate `json:"candidates"`
}

// envCandidatesRoute handles GET /api/projects/{pid}/environments/{env}
// /candidates: what POST /api/projects/{pid}/deploys may deploy to the
// environment, by its source, newest first. With source main, the default
// branch's newest commits (each with its release tag, if any); with source
// releases, the release tags (pre-releases only when included); with
// source promote, what is live on the environment it promotes from.
func (s *Server) envCandidatesRoute(w http.ResponseWriter, r *http.Request) {
	sv, p, ok := s.project(w, r)
	if !ok {
		return
	}
	e, ok := p.Environment(r.PathValue("env"))
	if !ok {
		writeErr(w, fmt.Errorf("%w: the project has no environment %q", store.ErrNotFound, r.PathValue("env")))
		return
	}
	out := envCandidates{Environment: e.Name, Source: e.SourceKind(), PromoteFrom: e.PromotesFrom(),
		IncludePrereleases: e.TakesReleasesOnly() && e.IncludePrereleases, Format: p.TagFormat, Candidates: []deployCandidate{}}
	if out.Format == "" {
		out.Format = release.DefaultFormat
	}
	if live, ok := sv.data.LiveDeploy(p.ID, e.Name); ok {
		out.Live = live.Commit
	}
	if src := e.PromotesFrom(); src != "" {
		if d, ok := sv.data.LiveDeploy(p.ID, src); ok && d.Commit != "" {
			out.Candidates = append(out.Candidates, deployCandidate{Commit: d.Commit, Subject: d.Subject, Tag: d.Tag,
				Live: d.Commit == out.Live, Promote: &d})
		}
		writeJSON(w, http.StatusOK, out)
		return
	}
	q := tagsQuery{Format: out.Format, List: true, Live: out.Live}
	if !e.TakesReleasesOnly() {
		q.Branch, q.Commits = p.DefaultBranch, maxCandidateCommits
	}
	ctx, cancel := context.WithTimeout(r.Context(), tagsTimeout)
	defer cancel()
	got, err := sv.releaseTagsOf(ctx, p, q)
	if err != nil {
		writeErr(w, err)
		return
	}
	s.addTagBuilds(p, &got)
	f, _ := release.ParseFormat(out.Format)
	if e.TakesReleasesOnly() {
		for _, t := range tagsTaken(p, e, got.Tags) {
			out.Candidates = append(out.Candidates, deployCandidate{Commit: t.Commit, Tag: t.Tag, Prerelease: f.IsPre(t.Tag), Build: t.Build,
				Compared: t.Compared, Ahead: t.Ahead, Behind: t.Behind, Live: t.Commit == out.Live && out.Live != ""})
		}
		writeJSON(w, http.StatusOK, out)
		return
	}
	for _, c := range got.BranchCommits {
		dc := deployCandidate{Commit: c.SHA, Subject: c.Subject, Live: c.SHA == out.Live && out.Live != ""}
		// The tags are highest version first: the first on the commit names it.
		if i := slices.IndexFunc(got.Tags, func(t releaseTag) bool { return t.Commit == c.SHA }); i >= 0 {
			t := got.Tags[i]
			dc.Tag, dc.Prerelease, dc.Build = t.Tag, f.IsPre(t.Tag), t.Build
		}
		out.Candidates = append(out.Candidates, dc)
	}
	writeJSON(w, http.StatusOK, out)
}

// hubDeployTags handles POST /api/hub/projects/{hpid}/deploys/tags on a
// runner: a tagsQuery, answered with deployTags.
func (s *Server) hubDeployTags(w http.ResponseWriter, r *http.Request) {
	_, p, ok := s.deployHubProject(w, r, "")
	if !ok {
		return
	}
	var q tagsQuery
	if err := decode(r, &q); err != nil {
		writeErr(w, err)
		return
	}
	out, err := s.tagsHere(r.Context(), p, q)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}
