package api

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/klahr/dash/internal/ci"
	"github.com/klahr/dash/internal/gitops"
	"github.com/klahr/dash/internal/mcptools"
	"github.com/klahr/dash/internal/model"
	"github.com/klahr/dash/internal/release"
	"github.com/klahr/dash/internal/textutil"
)

// Releases: a release is an annotated tag, named in the project's tag format
// (model.Project.TagFormat), on a commit origin already has, pushed to origin
// so the repository's release workflow builds it. The History view's
// "Tag release…", POST /api/projects/{pid}/tags and the create_release tool
// all end in createRelease. The same POST with "ship_to" deploys it too (ship.go).

var (
	errForbidden = errors.New("forbidden")
	errConflict  = errors.New("conflict")
)

// tagTimeout bounds talking to origin while preparing or pushing a release.
const tagTimeout = 30 * time.Second

// canRelease reports why the caller may not tag releases: only those who may
// push, the org's owners and admins (and another Dash, which checked its own
// user's rights).
func (sv *service) canRelease() error {
	if err := sv.writable(); err != nil {
		return err
	}
	if sv.c.Machine || sv.c.PlatformAdmin || sv.s.orgAdmin(sv.c) {
		return nil
	}
	return fmt.Errorf("%w: only the organization's owners and admins can tag releases", errForbidden)
}

// tagFormat is the project's tag format, parsed.
func tagFormat(p model.Project) (release.Format, error) {
	f, err := release.ParseFormat(p.TagFormat)
	if err != nil {
		return f, fmt.Errorf("%w: the project's tag format %q is invalid: %v; fix it in the project settings", errBadRequest, p.TagFormat, err)
	}
	return f, nil
}

// checkTagFormat validates a tag format for saving: its placeholders, and
// that git accepts the tags it makes.
func (s *Server) checkTagFormat(ctx context.Context, format string) (release.Format, error) {
	f, err := release.ParseFormat(format)
	if err != nil {
		return f, fmt.Errorf("%w: %v", errBadRequest, err)
	}
	if s.Git != nil {
		if err := s.Git.CheckRefFormat(ctx, "refs/tags/"+f.Render(release.Version{Major: 1, Minor: 2, Patch: 3})); err != nil {
			return f, fmt.Errorf("%w: the tag format doesn't make a valid git tag name (git check-ref-format)", errBadRequest)
		}
	}
	return f, nil
}

// releaseCommit resolves sha ("" for the tip of origin's default branch) to
// a full commit id.
func (s *Server) releaseCommit(ctx context.Context, p model.Project, sha string) (string, error) {
	ref := strings.TrimSpace(sha)
	if ref == "" {
		ref = "refs/remotes/origin/" + p.DefaultBranch
	} else if strings.HasPrefix(ref, "-") {
		return "", fmt.Errorf("%w: %q isn't a commit", errBadRequest, sha)
	}
	full, err := s.Git.Commit(ctx, p.ID, p.Path, ref)
	if err != nil || full == "" {
		if sha == "" {
			return "", fmt.Errorf("%w: origin has no %s yet; push it first", errBadRequest, p.DefaultBranch)
		}
		return "", fmt.Errorf("%w: no commit %q in this repository", errBadRequest, sha)
	}
	return full, nil
}

// maxReleaseChanges caps releaseInfo.Changes.
const maxReleaseChanges = 50

// releaseChange is a commit a new release would add.
type releaseChange struct {
	SHA     string `json:"sha"`
	Subject string `json:"subject"`
}

// releaseInfo is what the "Tag release…" dialog shows for a commit.
type releaseInfo struct {
	SHA         string              `json:"sha"`
	Format      string              `json:"format"`
	Suggestions release.Suggestions `json:"suggestions"`
	Tags        []string            `json:"tags"`     // existing tags in the format, highest version first
	Previous    string              `json:"previous"` // the tag the notes start after ("" for the first release)
	// Since counts the commits sha has that Previous hasn't (nil: there is
	// no Previous, or git couldn't count); ShaTags are the release tags
	// already on sha, highest version first. Deploy's picker offers a new
	// release only when sha is ahead of the latest one and not tagged.
	Since   *int     `json:"since,omitempty"`
	ShaTags []string `json:"sha_tags"`
	// Changes are the newest commits sha has that Previous hasn't, newest
	// first, at most maxReleaseChanges (none without a Previous): what
	// Releases lists as waiting.
	Changes []releaseChange `json:"changes"`
	Notes   string          `json:"notes"`
	// FinalNotes are the notes of Suggestions.Final, when the latest tag
	// is a pre-release: from the tasks merged since the last final
	// release (Suggestions.LatestFinal), not since the pre-release.
	FinalNotes string `json:"final_notes,omitempty"`
	Pushed     bool   `json:"pushed"` // origin has the commit
	CI         struct {
		State string       `json:"state"`
		Runs  []gitops.Run `json:"runs"`
	} `json:"ci"`
	Running    int           `json:"running"` // tasks running or merging in the project
	Hint       *release.Hint `json:"hint,omitempty"`
	FetchError string        `json:"fetch_error,omitempty"` // origin's tags couldn't be fetched
	CanTag     bool          `json:"can_tag"`
	CantTag    string        `json:"cant_tag,omitempty"` // why not
	CommitURL  string        `json:"commit_url,omitempty"`
}

// prepareRelease fetches origin's tags and works out the dialog's suggestions,
// notes, CI status and warnings for tagging sha.
func (sv *service) prepareRelease(ctx context.Context, p model.Project, sha string) (releaseInfo, error) {
	var info releaseInfo
	f, err := tagFormat(p)
	if err != nil {
		return info, err
	}
	if p.RemoteURL == "" {
		return info, fmt.Errorf("%w: the project has no remote to push a release tag to", errBadRequest)
	}
	g := sv.s.Git
	fctx, cancel := context.WithTimeout(ctx, tagTimeout)
	if err := sv.s.withRemoteLock(fctx, p, func() error { return sv.s.fetchForRelease(fctx, p, sha) }); err != nil {
		info.FetchError = gitops.Gist(err)
	}
	cancel()
	if info.SHA, err = sv.s.releaseCommit(ctx, p, sha); err != nil {
		return info, err
	}
	tags, err := g.Tags(ctx, p.ID, p.Path)
	if err != nil {
		return info, err
	}
	info.Format = f.String()
	info.Suggestions = f.Suggest(tags)
	info.Tags = []string{}
	for _, t := range f.SortTags(tags) {
		info.Tags = append(info.Tags, t.Name)
	}
	info.Previous = info.Suggestions.Latest
	info.ShaTags = []string{}
	if refs, err := g.TagCommits(ctx, p.ID, p.Path); err == nil {
		if at := releaseTagsAt(f, refs, info.SHA); len(at) > 0 {
			info.ShaTags = at
		}
		for _, r := range refs {
			if r.Name == info.Previous && gitops.IsSHA(r.Commit) {
				if n, _, err := g.CommitsApart(ctx, p.ID, p.Path, r.Commit, info.SHA); err == nil {
					info.Since = &n
				}
			}
		}
	}
	info.Changes = []releaseChange{}
	if info.Previous != "" {
		if cs, err := g.CommitsBetween(ctx, p.ID, p.Path, "refs/tags/"+info.Previous, info.SHA, time.Time{}); err == nil {
			for _, c := range cs[:min(len(cs), maxReleaseChanges)] {
				info.Changes = append(info.Changes, releaseChange{SHA: c.SHA, Subject: c.Subject})
			}
		}
	}
	info.Notes = sv.releaseNotes(ctx, p, info.Previous, info.SHA)
	if info.Suggestions.Final != "" {
		info.FinalNotes = sv.releaseNotes(ctx, p, info.Suggestions.LatestFinal, info.SHA)
	}
	info.Pushed = g.OnRemote(ctx, p.ID, p.Path, info.SHA)
	info.CI.State, info.CI.Runs = ci.Unknown, []gitops.Run{}
	if sv.s.CI != nil && strings.Contains(p.RemoteURL, "github.com") {
		cctx, cancel := context.WithTimeout(ctx, tagTimeout)
		info.CI.State, info.CI.Runs = sv.s.CI.CommitRuns(cctx, p, info.SHA)
		cancel()
	}
	info.Running = len(sv.data.ListTodos(p.ID, model.StatusInProgress, model.StatusMerging))
	info.Hint = sv.s.workflowHint(ctx, p, f)
	info.CommitURL = gitops.CommitPage(p.RemoteURL, info.SHA)
	switch err := sv.canRelease(); {
	case err != nil:
		info.CantTag = plainErr(err)
	case !info.Pushed:
		info.CantTag = "Push first: origin doesn't have this commit yet."
	default:
		info.CanTag = true
	}
	return info, nil
}

// fetchForRelease fetches origin's tags before tagging sha, and origin's
// default branch too when sha is "" (its tip): the release is of the tip
// as origin has it now, not as of the last fetch.
func (s *Server) fetchForRelease(ctx context.Context, p model.Project, sha string) error {
	if strings.TrimSpace(sha) == "" {
		return s.Git.FetchBranch(ctx, p.ID, p.Path, p.DefaultBranch, false)
	}
	_, err := s.Git.FetchTags(ctx, p.ID, p.Path)
	return err
}

// workflowHint warns when the repository's tag-triggered workflows (on the
// default branch) won't run for tags in format f.
func (s *Server) workflowHint(ctx context.Context, p model.Project, f release.Format) *release.Hint {
	files, err := s.Git.WorkflowFiles(ctx, p.ID, p.Path, p.DefaultBranch)
	if err != nil || len(files) == 0 {
		return nil
	}
	return release.WorkflowHint(f, release.TagTriggers(files))
}

// releaseNotes lists the Dash tasks merged between the previous tag and sha
// (title, and Claude's summary), oldest first.
func (sv *service) releaseNotes(ctx context.Context, p model.Project, prev, sha string) string {
	var merged []model.Todo
	for _, t := range sv.data.ListTodos(p.ID, model.StatusMerged) {
		if t.Revert == nil {
			merged = append(merged, t)
		}
	}
	if len(merged) == 0 {
		return ""
	}
	from, since := "", time.Time{}
	if prev != "" {
		from = "refs/tags/" + prev
	} else {
		// No previous tag: rather than read the whole history, stop at the
		// oldest merged task, whose commit can't be older than the task (a
		// day's slack for clocks that disagree).
		since = merged[0].CreatedAt
		for _, t := range merged {
			if t.CreatedAt.Before(since) {
				since = t.CreatedAt
			}
		}
		if !since.IsZero() {
			since = since.Add(-24 * time.Hour)
		}
	}
	commits, err := sv.s.Git.CommitsBetween(ctx, p.ID, p.Path, from, sha, since)
	if err != nil {
		return ""
	}
	inRange, named := map[string]bool{}, map[string]int{}
	for i, c := range commits {
		inRange[c.SHA] = true
		for _, id := range c.Todos {
			named[id] = i
		}
	}
	type entry struct {
		at int // index in commits: newest first
		t  model.Todo
	}
	var es []entry
	for _, t := range merged {
		if i, ok := named[t.ID]; ok {
			es = append(es, entry{i, t})
		} else if t.MergedCommit != "" && inRange[t.MergedCommit] {
			es = append(es, entry{slices.IndexFunc(commits, func(c gitops.RangeCommit) bool { return c.SHA == t.MergedCommit }), t})
		}
	}
	slices.SortStableFunc(es, func(a, b entry) int { return b.at - a.at })
	var b strings.Builder
	for _, e := range es {
		title := strings.TrimSpace(e.t.Title)
		if title == "" {
			title = textutil.FirstLine(e.t.Prompt)
		}
		b.WriteString("- " + title)
		if s := strings.TrimSpace(e.t.Summary); s != "" {
			b.WriteString(" — " + textutil.FirstLine(s))
		}
		b.WriteString("\n")
	}
	return strings.TrimSpace(b.String())
}

// createRelease tags a commit and pushes the tag; see mcptools.NewRelease.
func (sv *service) createRelease(ctx context.Context, p model.Project, req mcptools.NewRelease) (mcptools.Release, error) {
	var out mcptools.Release
	if err := sv.canRelease(); err != nil {
		return out, err
	}
	f, err := tagFormat(p)
	if err != nil {
		return out, err
	}
	if p.RemoteURL == "" {
		return out, fmt.Errorf("%w: the project has no remote to push a release tag to", errBadRequest)
	}
	g := sv.s.Git
	tag := func() error {
		fctx, cancel := context.WithTimeout(ctx, tagTimeout)
		defer cancel()
		if err := sv.s.fetchForRelease(fctx, p, req.SHA); err != nil {
			return fmt.Errorf("can't fetch origin's tags: %w", err)
		}
		sha, err := sv.s.releaseCommit(ctx, p, req.SHA)
		if err != nil {
			return err
		}
		if !g.OnRemote(ctx, p.ID, p.Path, sha) {
			return fmt.Errorf("%w: push first: origin doesn't have commit %.8s yet", errBadRequest, sha)
		}
		tags, err := g.Tags(ctx, p.ID, p.Path)
		if err != nil {
			return err
		}
		t, err := f.Resolve(tags, req.Version, req.Bump)
		if err != nil {
			return fmt.Errorf("%w: %v", errBadRequest, err)
		}
		if err := release.CheckRefName(t.Name); err != nil {
			return fmt.Errorf("%w: %v", errBadRequest, err)
		}
		if g.HasTag(ctx, p.ID, p.Path, t.Name) {
			return fmt.Errorf("%w: tag %s already exists", errConflict, t.Name)
		}
		if remote, err := g.RemoteHasTag(fctx, p.ID, p.Path, t.Name); err != nil {
			return fmt.Errorf("can't ask origin for its tags: %w", err)
		} else if remote {
			return fmt.Errorf("%w: tag %s already exists on origin", errConflict, t.Name)
		}
		prev, _ := f.Previous(tags, t.Version)
		notes := strings.TrimSpace(req.Notes)
		if notes == "" {
			notes = sv.releaseNotes(ctx, p, prev.Name, sha)
		}
		msg := "Release " + t.Name
		if notes != "" {
			msg += "\n\n" + notes
		}
		if err := g.CreateTag(ctx, p.ID, p.Path, t.Name, sha, msg); err != nil {
			return err
		}
		pctx, pcancel := context.WithTimeout(ctx, 2*time.Minute)
		defer pcancel()
		if err := g.PushTag(pctx, p.ID, p.Path, t.Name); err != nil {
			_ = g.DeleteTag(ctx, p.ID, p.Path, t.Name) // try again later from a clean slate
			return err
		}
		out = mcptools.Release{Tag: t.Name, SHA: sha, Previous: prev.Name, Notes: notes,
			URL: gitops.ReleasePage(p.RemoteURL, t.Name)}
		return nil
	}
	if err := sv.s.withRemoteLock(ctx, p, tag); err != nil {
		return mcptools.Release{}, err
	}
	slog.Info("tagged a release", "project", p.Name, "tag", out.Tag, "sha", out.SHA)
	sv.s.watchRelease(p, &out)
	return out, nil
}

// watchRelease has the CI watcher follow the build of rel, a release tag of
// p just pushed (here, or on a runner for the hub), and says so in rel.Build.
func (s *Server) watchRelease(p model.Project, rel *mcptools.Release) {
	if rel.Tag == "" || !s.followsReleases(p) {
		return
	}
	s.CI.WatchRelease(p.ID, rel.Tag, rel.SHA)
	rel.Build = ci.ReleaseBuilding
}

// tagFetchEvery limits how often showing the History view fetches origin's tags.
const tagFetchEvery = time.Minute

var lastTagFetch sync.Map // project ID → time.Time

// fetchTagsSoon fetches origin's tags in the background, at most every
// tagFetchEvery, so tags pushed elsewhere show up in the graph: FetchTags
// publishes a git.op event when it brought something, and the graph reloads.
func (s *Server) fetchTagsSoon(p model.Project) {
	if p.RemoteURL == "" || s.Git == nil {
		return
	}
	now := time.Now()
	if last, ok := lastTagFetch.Load(p.ID); ok && now.Sub(last.(time.Time)) < tagFetchEvery {
		return
	}
	lastTagFetch.Store(p.ID, now)
	go func() {
		if s.Merges != nil && s.Merges.Remote != nil {
			unlock, ok := s.Merges.Remote.TryLock(p.ID)
			if !ok {
				lastTagFetch.Delete(p.ID) // origin is busy; next time
				return
			}
			defer unlock()
		}
		ctx, cancel := context.WithTimeout(context.Background(), tagTimeout)
		defer cancel()
		if _, err := s.Git.FetchTags(ctx, p.ID, p.Path); err != nil {
			slog.Debug("fetch tags", "project", p.Name, "err", err)
		}
	}()
}

// ---------------------------------------------------------------- handlers

// releaseProject is the request's project, refreshed with origin's URL.
func (s *Server) releaseProject(w http.ResponseWriter, r *http.Request) (*service, model.Project, bool) {
	sv, p, ok := s.project(w, r)
	if !ok {
		return nil, p, false
	}
	if url := s.Git.RemoteURL(r.Context(), p.ID, p.Path); url != "" && url != p.RemoteURL {
		p, _ = sv.data.UpdateProject(p.ID, func(x *model.Project) error { x.RemoteURL = url; return nil })
	}
	return sv, p, true
}

// getRelease handles GET /api/projects/{pid}/release?sha=: what tagging the
// commit as a release would look like.
func (s *Server) getRelease(w http.ResponseWriter, r *http.Request) {
	sv, p, ok := s.releaseProject(w, r)
	if !ok {
		return
	}
	info, err := sv.prepareRelease(r.Context(), p, r.URL.Query().Get("sha"))
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, info)
}

// tagRequest is POST /api/projects/{pid}/tags's body.
type tagRequest struct {
	SHA     string `json:"sha"`
	Version string `json:"version"` // "1.4.0" or a tag in the format
	Bump    string `json:"bump"`    // patch | minor | major, instead of version
	Notes   string `json:"notes"`
	// ShipTo is the environment to deploy the tag to as well (ship.go): with
	// SHA and Version, the commit and the version the caller was shown.
	// Without it, tagging only tags, and only the environments that deploy
	// each release on their own deploy it.
	ShipTo string `json:"ship_to,omitempty"`
	// Deploy was removed: it deployed without the checks ShipTo makes first.
	Deploy string `json:"deploy,omitempty"`
}

// errRemovedTagDeploy refuses a tag request with the removed field "deploy".
var errRemovedTagDeploy = fmt.Errorf(`%w: the field "deploy" was removed: send "ship_to" with the environment, "version" and "sha" to tag and deploy in one request; `+
	`without it, tagging only tags, and the environments that deploy each release on their own do`, errBadRequest)

// taggedRelease answers POST /api/projects/{pid}/tags: the release, and
// the deploys of it the environments that deploy each release on their
// own queued (each waiting for the release build; one refused is there,
// failed, with why). With ship_to, that environment's deploy comes first.
type taggedRelease struct {
	mcptools.Release
	Deploys []model.Deploy `json:"deploys,omitempty"`
	// ShipError says why the environment shipped to doesn't deploy it, though
	// the tag is pushed; ship_to only.
	ShipError string `json:"ship_error,omitempty"`
}

// releaseDeploys queues what release rel of p deploys on its own: to the
// environments with source releases that deploy on their own (a
// pre-release only where pre-releases are included), for sv's caller.
func (sv *service) releaseDeploys(p model.Project, rel mcptools.Release) taggedRelease {
	out := taggedRelease{Release: rel}
	started := sv.s.deployRelease(p, rel.Tag, rel.SHA, sv.c)
	for _, e := range p.Environments {
		if d, ok := started[e.Name]; ok {
			out.Deploys = append(out.Deploys, d)
		}
	}
	return out
}

// createTag handles POST /api/projects/{pid}/tags, the one way to tag a
// release: tag a commit and push the tag; the environments that deploy
// each release on their own then do (releaseDeploys). With ship_to it is
// deployed there too, or refused before anything is tagged (service.ship).
func (s *Server) createTag(w http.ResponseWriter, r *http.Request) {
	sv, p, ok := s.releaseProject(w, r)
	if !ok {
		return
	}
	var req tagRequest
	if err := decodeStrict(r, &req); err != nil {
		writeErr(w, err)
		return
	}
	if req.Deploy != "" {
		writeErr(w, errRemovedTagDeploy)
		return
	}
	if req.ShipTo != "" {
		out, err := sv.ship(r.Context(), p, req, func(ctx context.Context) (mcptools.Release, error) {
			return sv.createRelease(ctx, p, mcptools.NewRelease{SHA: req.SHA, Version: req.Version, Notes: req.Notes})
		})
		if err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, http.StatusCreated, out)
		return
	}
	out, err := sv.createRelease(r.Context(), p, mcptools.NewRelease{SHA: req.SHA, Version: req.Version, Bump: req.Bump, Notes: req.Notes})
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, sv.releaseDeploys(p, out))
}

// tagFormatInfo handles GET /api/projects/{pid}/tag-format?format=: whether a
// tag format is valid, an example tag, and whether the repository's release
// workflows would run for its tags. Without format, the project's own.
func (s *Server) tagFormatInfo(w http.ResponseWriter, r *http.Request) {
	_, p, ok := s.project(w, r)
	if !ok {
		return
	}
	format := p.TagFormat
	if r.URL.Query().Has("format") {
		format = strings.TrimSpace(r.URL.Query().Get("format"))
	}
	out := struct {
		Format  string        `json:"format"`
		Valid   bool          `json:"valid"`
		Error   string        `json:"error,omitempty"`
		Example string        `json:"example,omitempty"`
		Hint    *release.Hint `json:"hint,omitempty"`
	}{Format: format}
	f, err := s.checkTagFormat(r.Context(), format)
	if err != nil {
		out.Error = plainErr(err)
		writeJSON(w, http.StatusOK, out)
		return
	}
	out.Valid, out.Format, out.Example = true, f.String(), f.Render(release.Version{Major: 1, Minor: 2, Patch: 3})
	out.Hint = s.workflowHint(r.Context(), p, f)
	writeJSON(w, http.StatusOK, out)
}

// ---------------------------------------------------------------- MCP

func (b board) CreateRelease(projectID string, r mcptools.NewRelease) (mcptools.Release, error) {
	p, err := b.sv.data.GetProject(projectID)
	if err != nil {
		return mcptools.Release{}, fmt.Errorf("no project %q (see list_projects)", projectID)
	}
	var out mcptools.Release
	if b.sv.s.hub() {
		out, err = b.sv.releaseOnRunner(context.Background(), p, r)
	} else {
		out, err = b.sv.createRelease(context.Background(), p, r)
	}
	if err == nil {
		// The environments that deploy on release do, as Dash: an agent
		// may tag, but the trigger is the environment's own.
		s := b.sv.s
		s.deployRelease(p, out.Tag, out.SHA, Caller{Org: p.OrgID, User: b.sv.c.User})
	}
	return out, err
}

// releaseOnRunner tags a release of the hub's project p on a runner linked
// to it, which makes and pushes the tag in its clone. The hub checks the
// caller's rights itself: the runner sees the hub as a Machine, which it
// trusts to have done so.
func (sv *service) releaseOnRunner(ctx context.Context, p model.Project, r mcptools.NewRelease) (mcptools.Release, error) {
	var out mcptools.Release
	if err := sv.canRelease(); err != nil {
		return out, err
	}
	run, rpid, err := sv.pushRunner(ctx, p, "")
	if err != nil {
		return out, err
	}
	cctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	body := map[string]string{"sha": r.SHA, "version": r.Version, "bump": r.Bump, "notes": r.Notes}
	if err = sv.s.runnerCall(cctx, run.ID, http.MethodPost, "/api/projects/"+url.PathEscape(rpid)+"/tags", body, &out); err != nil {
		return out, err
	}
	sv.s.watchRelease(p, &out) // the runner follows it for itself; the hub's UI reads the hub's watcher
	return out, nil
}
