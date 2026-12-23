package api

// Ship: one request that tags a release and deploys it (POST
// /api/projects/{pid}/tags with "ship_to", an environment). Everything that
// can be checked is checked before the tag is pushed (planShip): one who may
// not ship, a freeze, an environment that doesn't take the tag, a version or
// commit that no longer holds. A refusal tags nothing.
//
// Then the deploys are recorded, before the push: waiting for the release
// build (model.DeployWaitingBuild), and marked model.Deploy.Tagging, so
// neither a closed tab nor a restart of Dash between the tag and the deploy
// loses them. Once the tag is pushed the mark goes and the wait takes over
// (deploywait.go): the build, then the role, requirements, freezes, an
// approval and the queue, as any deploy. A restart in between finds the
// marked deploys and asks origin whether the tag got there (settleTagging).
//
// The environments that deploy each release on their own deploy this one
// too, by their own trigger and rules, each once.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/klahr/dash/internal/gitops"
	"github.com/klahr/dash/internal/mcptools"
	"github.com/klahr/dash/internal/model"
	"github.com/klahr/dash/internal/release"
)

// shipTimeout bounds tagging a release on a runner while shipping it;
// shipGrace is how long after a restart (or a lost runner) the tag of an
// interrupted Ship may still turn up on origin: longer than shipTimeout.
const (
	shipTimeout = 2 * time.Minute
	shipGrace   = 3 * time.Minute
)

// shipping are the projects a release is being shipped of now: one at a
// time each, so a double click, or two people, can't tag or deploy twice.
type shipping struct {
	mu   sync.Mutex
	busy map[string]bool
}

// begin takes project id, unless it is taken.
func (x *shipping) begin(id string) bool {
	x.mu.Lock()
	defer x.mu.Unlock()
	if x.busy[id] {
		return false
	}
	if x.busy == nil {
		x.busy = map[string]bool{}
	}
	x.busy[id] = true
	return true
}

func (x *shipping) end(id string) {
	x.mu.Lock()
	defer x.mu.Unlock()
	delete(x.busy, id)
}

func (x *shipping) is(id string) bool {
	x.mu.Lock()
	defer x.mu.Unlock()
	return x.busy[id]
}

// takesShip says why a release tag (pre: a pre-release) can't be shipped
// to e ("": it can): e must take the default branch's commits or releases,
// not promote, nor deploy each merge on its own (it has the commit already).
// A pre-release goes only where they are included.
func takesShip(e model.Environment, pre bool) string {
	switch {
	case e.PromotesFrom() != "":
		return fmt.Sprintf("%s promotes what is live on %s: ship there, then promote", e.Name, e.PromotesFrom())
	case e.DeploysOnMerge():
		return e.Name + " deploys each merge on its own, so there is nothing to ship to it"
	case pre && !(e.TakesReleasesOnly() && e.IncludePrereleases):
		return e.Name + " doesn't take pre-releases: ship a final release, or turn on Include pre-releases (Project settings → Deploy)"
	}
	return ""
}

// shipTargets are the environments shipping a release of p deploys to: the
// target first (the first in promote order that takes it; every chain
// starts at one that doesn't promote, so settings order will do), then the
// others that deploy each release on their own. None: there is nowhere to
// ship to, and a release is only tagged. releaselogic.js's shipPlan is the
// same for the form.
func shipTargets(p model.Project, pre bool) []model.Environment {
	i := slices.IndexFunc(p.Environments, func(e model.Environment) bool { return takesShip(e, pre) == "" })
	if i < 0 || p.LinkedFromHub() {
		return nil
	}
	return withAutoReleases(p, p.Environments[i], pre)
}

// withAutoReleases is target, then p's other environments that deploy each
// release (pre: a pre-release) on their own.
func withAutoReleases(p model.Project, target model.Environment, pre bool) []model.Environment {
	out := []model.Environment{target}
	for _, e := range p.Environments {
		if e.Name != target.Name && e.DeploysRelease(pre) {
			out = append(out, e)
		}
	}
	return out
}

// mayShip says why sv's caller may not ship commit sha of p to e now (nil:
// they may), as far as it can be told without asking git: they must be
// allowed to tag, and to deploy there (unless e deploys each release on its
// own, whoever tags), and nothing may block the deploy.
func (sv *service) mayShip(p model.Project, e model.Environment, sha string, now time.Time) error {
	s := sv.s
	if sv.c.Agent {
		return fmt.Errorf("%w: Claude can't ship a release: a person does", errForbidden)
	}
	if err := sv.canRelease(); err != nil {
		return err
	}
	if !e.AutoDeploy {
		if err := s.mayDeploy(sv.c, e); err != nil {
			return err
		}
	}
	if whys := s.deployBlocks(p, e, sha, now); len(whys) > 0 {
		return blockedErr(whys)
	}
	if strings.TrimSpace(e.DeployCommand) == "" {
		return fmt.Errorf("%w: %s has no deploy script (Project settings → Deploy)", errConflict, e.Name)
	}
	if s.hub() {
		if on, why := s.envRunners(p, e); len(on) == 0 {
			return fmt.Errorf("%w: %s", errConflict, strings.TrimSuffix(why, "."))
		}
	}
	return nil
}

// approvers names who may approve a deploy to e that by starts, for c to
// read ("": it needs no approval): "an admin (or owner)", "another admin …"
// when it is c's own deploy and someone else must.
func (s *Server) approvers(c Caller, e model.Environment, by int64) string {
	role := e.WhoApproves()
	if role == "" {
		return ""
	}
	who := roleWord(role)
	if by != 0 && by == c.User && s.hasRole(c, role) && s.orgAdmins(c.Org) > 1 {
		_, rest, _ := strings.Cut(who, " ")
		who = "another " + rest
	}
	return who
}

// shipPlan is a Ship that was checked: tag on commit sha, deployed to envs
// (the environment asked for first).
type shipPlan struct {
	tag, sha string
	envs     []model.Environment
}

// planShip checks everything about shipping req that can be checked before
// the tag is pushed. The request must name the commit and the version the
// caller saw: they no longer hold when the tag exists, or a release has the
// commit already, or a later version is out.
func (sv *service) planShip(ctx context.Context, p model.Project, req tagRequest) (shipPlan, error) {
	var plan shipPlan
	if err := sv.canRelease(); err != nil {
		return plan, err
	}
	if p.LinkedFromHub() {
		return plan, fmt.Errorf("%w: this project's deploys run from its hub: ship it there", errConflict)
	}
	if p.RemoteURL == "" {
		return plan, fmt.Errorf("%w: the project has no remote to push a release tag to", errBadRequest)
	}
	sha, version := strings.TrimSpace(req.SHA), strings.TrimSpace(req.Version)
	if !gitops.IsSHA(sha) || version == "" || req.Bump != "" {
		return plan, fmt.Errorf(`%w: "ship_to" needs the "version" and the full commit id ("sha") to ship`, errBadRequest)
	}
	f, err := tagFormat(p)
	if err != nil {
		return plan, err
	}
	t, err := f.Resolve(nil, version, "")
	if err != nil {
		return plan, fmt.Errorf("%w: %v", errBadRequest, err)
	}
	name := strings.ToLower(strings.TrimSpace(req.ShipTo))
	e, ok := p.Environment(name)
	if !ok {
		return plan, fmt.Errorf("%w: the project has no environment %q (Project settings → Deploy)", errBadRequest, req.ShipTo)
	}
	pre := t.Version.IsPre()
	if why := takesShip(e, pre); why != "" {
		return plan, fmt.Errorf("%w: %s", errConflict, why)
	}
	if err := sv.mayShip(p, e, sha, time.Now()); err != nil {
		return plan, err
	}

	ctx, cancel := context.WithTimeout(ctx, tagsTimeout)
	defer cancel()
	got, err := sv.releaseTagsOf(ctx, p, tagsQuery{Format: f.String(), List: true, Live: sha, Commit: sha, Branch: p.DefaultBranch})
	if err != nil {
		return plan, err
	}
	if got.Commit != sha {
		return plan, fmt.Errorf("%w: send the full id of the commit to ship, not %s", errBadRequest, sha)
	}
	if !e.TakesReleasesOnly() && got.OnBranch != nil && !*got.OnBranch {
		return plan, fmt.Errorf("%w: %s deploys commits on %s, and origin/%s doesn't have %s", errConflict, e.Name, p.DefaultBranch, p.DefaultBranch, gitops.ShortSHA(sha))
	}
	if !sv.s.hub() && !sv.s.Git.OnRemote(ctx, p.ID, p.Path, sha) {
		return plan, fmt.Errorf("%w: push first: origin doesn't have commit %.8s yet", errBadRequest, sha)
	}
	for _, x := range got.Tags {
		if x.Tag == t.Name {
			return plan, fmt.Errorf("%w: tag %s already exists", errConflict, t.Name)
		}
		v, ok := f.Parse(x.Tag)
		if !ok || v.IsPre() && !pre {
			continue // a final release of what a pre-release tried
		}
		if x.Compared && x.Behind == 0 {
			return plan, fmt.Errorf("%w: %s already has commit %s, so there is nothing new to ship", errConflict, x.Tag, gitops.ShortSHA(sha))
		}
		if t.Version.Less(v) {
			return plan, fmt.Errorf("%w: %s is released already, and %s is lower", errConflict, x.Tag, t.Name)
		}
	}
	return shipPlan{tag: t.Name, sha: sha, envs: withAutoReleases(p, e, pre)}, nil
}

// errTagUnknown: a runner was asked to tag, and what came of it is unknown
// (the connection was lost). The deploys wait to see (settleTagging).
var errTagUnknown = errors.New("lost touch with the runner while it tagged")

// ship tags req with push and deploys the tag to req.ShipTo, and to the
// environments that deploy each release on their own. An error means no
// tag was pushed (but for errTagUnknown). Once it was, the answer has the
// release and its deploys; ShipError says why the one asked for doesn't go.
func (sv *service) ship(ctx context.Context, p model.Project, req tagRequest, push func(context.Context) (mcptools.Release, error)) (taggedRelease, error) {
	s := sv.s
	if !s.shipping.begin(p.ID) {
		return taggedRelease{}, fmt.Errorf("%w: a release of %s is being shipped already", errConflict, p.Name)
	}
	defer s.shipping.end(p.ID)
	ctx = context.WithoutCancel(ctx) // a closed tab stops nothing
	plan, err := sv.planShip(ctx, p, req)
	if err != nil {
		s.relCounts.expire(p.ID) // what the button showed may be old
		return taggedRelease{}, err
	}

	var ids []string
	untag := func(why string) {
		for _, id := range ids {
			_, _ = s.Store.UpdateDeploy(id, func(x *model.Deploy) error {
				if x.Status != model.DeployWaitingBuild {
					return errUnchanged
				}
				x.Tagging, x.Cancelled, x.Error = false, true, why
				x.SetStatus(model.DeployFailed, time.Now())
				return nil
			})
		}
	}
	for _, e := range plan.envs {
		d := model.Deploy{ProjectID: p.ID, Environment: e.Name, Ref: plan.sha, Tag: plan.tag, Tagging: true, Trigger: model.DeployByUser}
		if e.AutoDeploy {
			d.Trigger, d.TriggerRef = model.DeployByRelease, plan.tag
		}
		d, err := s.queueWaiting(sv.c, d)
		if err != nil {
			untag("not deployed: " + plan.tag + " wasn't tagged")
			return taggedRelease{}, fmt.Errorf("can't record the deploy to %s, so nothing was tagged: %w", e.Name, err)
		}
		ids = append(ids, d.ID)
	}

	rel, err := push(ctx)
	switch {
	case errors.Is(err, errTagUnknown):
		return taggedRelease{}, fmt.Errorf("%w; if %s reached origin, it deploys once Dash sees it there", err, plan.tag)
	case err != nil:
		untag(fmt.Sprintf("not deployed: %s wasn't tagged: %s", plan.tag, plainErr(err)))
		s.relCounts.expire(p.ID)
		return taggedRelease{}, err
	}

	// Tagged: whatever goes wrong from here on, the tag stays.
	out := taggedRelease{Release: rel}
	for i, id := range ids {
		if _, err := s.Store.UpdateDeploy(id, func(x *model.Deploy) error {
			x.Tagging, x.Tag, x.Ref = false, rel.Tag, rel.SHA
			return nil
		}); err != nil {
			slog.Error("ship: the deploy can't go on", "project", p.Name, "tag", rel.Tag, "id", id, "err", err)
			if i == 0 {
				out.ShipError = plainErr(err)
			}
		}
	}
	// With no build to wait for, it goes at once.
	s.checkWaits(time.Now(), p.ID, func(d model.Deploy) bool { return slices.Contains(ids, d.ID) })
	for i, id := range ids {
		d, err := s.Store.GetDeploy(id)
		if err != nil {
			continue
		}
		d.Log = ""
		out.Deploys = append(out.Deploys, d)
		if i == 0 && d.Status == model.DeployFailed {
			out.ShipError = d.Error
		}
	}
	slog.Info("shipped a release", "project", p.Name, "tag", rel.Tag, "environment", plan.envs[0].Name, "err", out.ShipError)
	return out, nil
}

// shipOnRunner is ship for the hub's project p: a runner tags it, asked
// only to tag. It answers r.
func (s *Server) shipOnRunner(w http.ResponseWriter, r *http.Request, sv *service, p model.Project, req tagRequest) {
	var refused *forwarded // the runner's own answer, passed on as it is
	out, err := sv.ship(r.Context(), p, req, func(ctx context.Context) (mcptools.Release, error) {
		var rel mcptools.Release
		ctx, cancel := context.WithTimeout(ctx, shipTimeout)
		defer cancel()
		body, _ := json.Marshal(tagRequest{SHA: req.SHA, Version: req.Version, Notes: req.Notes})
		res, err := sv.forward(r.WithContext(ctx), p, "", body)
		switch {
		case errors.Is(err, errNoRunnerOnline) || errors.Is(err, errNoRunnerLinked):
			return rel, err
		case err != nil:
			return rel, fmt.Errorf("%w: %v", errTagUnknown, err)
		case !res.ok():
			refused = &res
			var why struct {
				Error string `json:"error"`
			}
			_ = json.Unmarshal(res.body, &why)
			return rel, errors.New(why.Error)
		}
		if err := json.Unmarshal(res.body, &rel); err != nil || rel.Tag == "" || rel.SHA == "" {
			return rel, fmt.Errorf("%w: it didn't say what it tagged", errTagUnknown)
		}
		s.watchRelease(p, &rel)
		return rel, nil
	})
	switch {
	case refused != nil:
		refused.write(w)
	case err != nil:
		writeErr(w, err)
	default:
		writeJSON(w, http.StatusCreated, out)
	}
}

// settleTagging looks at d, whose Ship was cut short while it tagged (Dash
// restarted, or lost touch with the runner): once its tag is on origin it
// waits for the release build as it would have; when the tag didn't get
// there, it fails, saying so. It returns d as it is now, and whether it
// goes on.
func (s *Server) settleTagging(p model.Project, d model.Deploy, now time.Time) (model.Deploy, bool) {
	if s.shipping.is(p.ID) {
		return d, false // it is being tagged now
	}
	pushed, err := s.tagPushed(p, d.Tag, d.Ref)
	waited := now.Sub(d.CreatedAt)
	switch {
	case err != nil && waited < waitBuildFor, err == nil && !pushed && waited < shipGrace:
		return d, false // can't tell yet
	case err != nil:
		s.failWaiting(p, d, fmt.Sprintf("it was cut short while tagging %s, and Dash couldn't tell whether the tag was pushed: %s", d.Tag, plainErr(err)))
		return d, false
	case !pushed:
		s.failWaiting(p, d, fmt.Sprintf("it was cut short before %s was pushed, so nothing was released or deployed", d.Tag))
		return d, false
	}
	s.watchRelease(p, &mcptools.Release{Tag: d.Tag, SHA: d.Ref})
	out, err := s.Store.UpdateDeploy(d.ID, func(x *model.Deploy) error { x.Tagging = false; return nil })
	return out, err == nil
}

// tagPushed reports whether origin has tag of p on commit sha.
func (s *Server) tagPushed(p model.Project, tag, sha string) (bool, error) {
	ctx, cancel := context.WithTimeout(context.Background(), tagsTimeout)
	defer cancel()
	if !s.hub() { // a tag made here may not have been pushed
		if on, err := s.Git.RemoteHasTag(ctx, p.ID, p.Path, tag); err != nil || !on {
			return false, err
		}
	}
	f, err := release.ParseFormat(p.TagFormat)
	if err != nil {
		return false, err
	}
	got, err := s.as(Caller{Org: p.OrgID}).releaseTagsOf(ctx, p, tagsQuery{Format: f.String(), List: true})
	if err != nil {
		return false, err
	}
	return slices.ContainsFunc(got.Tags, func(t releaseTag) bool { return t.Tag == tag && t.Commit == sha }), nil
}

// followsReleases reports whether Dash follows the builds of p's release
// tags: otherwise there is none to wait for.
func (s *Server) followsReleases(p model.Project) bool {
	return s.CI != nil && strings.Contains(p.RemoteURL, "github.com")
}
