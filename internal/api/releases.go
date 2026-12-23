package api

// Releases: GET /api/releases, one summary per project the caller can see
// (as the all-projects board, alltodos.go): its default branch's build,
// the commits not released yet, what is live on each environment, and the
// one thing to do next. It is read on every change, so it reads only what
// Dash keeps already: the CI watcher's status (ci.Watcher.Status), the
// deploys in the store, and the git counts of releaseCounts, which are
// made in the background, never while a request waits. When they change,
// a releases.updated event (model.EvReleases) tells the browser to read
// the summary again; ci.updated and deploy.updated do the same for the
// rest.

import (
	"cmp"
	"context"
	"net/http"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/klahr/dash/internal/auth"
	"github.com/klahr/dash/internal/ci"
	"github.com/klahr/dash/internal/gitops"
	"github.com/klahr/dash/internal/model"
	"github.com/klahr/dash/internal/release"
)

// Build states in a release summary.
const (
	relBuildPassed  = "passed"
	relBuildFailed  = "failed"
	relBuildRunning = "running"
	relBuildNone    = "none"
	relBuildUnknown = "unknown" // gh can't read the builds now (Note says why)
)

// Environment states in a release summary, in the order they win when
// several hold.
const (
	relEnvAwaiting  = "awaiting_approval" // a deploy waits for an approval
	relEnvDeploying = "deploying"         // a deploy is queued or running
	relEnvWaitBuild = "waiting_build"     // a release tag's deploy waits for its build
	relEnvFailed    = "failed"            // the newest deploy failed
	relEnvBehind    = "behind"            // the environment before it in the chain has newer commits live
	relEnvUpToDate  = "up_to_date"
	relEnvNone      = "none" // nothing is live, and nothing before it to promote
)

// Next actions in a release summary, in their order of precedence.
const (
	relActFixBuild = "fix_build"
	relActApprove  = "approve"
	relActDeploy   = "deploy"
	relActPromote  = "promote"
	relActShip     = "ship"    // tag the unreleased commits and deploy them
	relActRelease  = "release" // only tag them: there is nowhere to ship to
	relActNone     = "none"
)

// releasesAnswer is GET /api/releases's answer.
type releasesAnswer struct {
	Projects []releaseSummary `json:"projects"`
}

// releaseSummary is a project's row on the Releases page.
type releaseSummary struct {
	ProjectID string `json:"project_id"`
	Name      string `json:"name"`
	Branch    string `json:"branch"`
	// Build is the default branch's build; nil when Dash doesn't follow
	// the project's builds (no GitHub remote).
	Build *releaseBuild `json:"build,omitempty"`
	// Unreleased are the commits on the default branch since the last
	// release tag; nil without a build to go by.
	Unreleased *releaseUnreleased `json:"unreleased,omitempty"`
	// ReleaseBuild is the build of the release tag pushed last, if Dash
	// followed one.
	ReleaseBuild *releaseTagBuild `json:"release_build,omitempty"`
	// Environments are in promote-chain order: each chain from its first
	// environment on, then any the chains leave out, in settings order.
	Environments []releaseEnv `json:"environments"`
	NextAction   releaseNext  `json:"next_action"`
}

// releaseBuild is the default branch's build.
type releaseBuild struct {
	State string `json:"state"` // passed, failed, running, none or unknown
	SHA   string `json:"sha,omitempty"`
	// Note says why the state is unknown: gh failed, or GitHub's rate
	// limit paused the polls.
	Note string `json:"note,omitempty"`
	// FailedJob names the workflow that failed (the first, when several did).
	FailedJob string `json:"failed_job,omitempty"`
	// At is when it finished (passed, failed) or started (running).
	At *time.Time `json:"at,omitempty"`
	// ETA is when a running build should end, from how long the same
	// workflows' earlier successful runs took (as buildeta.js works it
	// out); nil when there is nothing to go by.
	ETA *time.Time `json:"eta,omitempty"`
	URL string     `json:"url,omitempty"` // the run: the failed one, else a running one, else the newest
}

// releaseTagBuild is how a release tag's build went.
type releaseTagBuild struct {
	Tag   string `json:"tag"`
	State string `json:"state"` // building, published, failed or no_build
}

// releaseUnreleased is what is on the default branch and in no release yet.
type releaseUnreleased struct {
	// Tag is the last release tag ("" none yet, or not looked up yet).
	Tag string `json:"tag,omitempty"`
	// Counted: Tag was looked up, so "" means there is none yet.
	Counted bool `json:"counted,omitempty"`
	// Commits counts the build's commit's commits since Tag; nil until
	// counted (the count is made in the background).
	Commits *int `json:"commits"`
}

// releaseEnv is an environment in a release summary.
type releaseEnv struct {
	Name string `json:"name"`
	// Version is what is live: the deploy's version, else its release
	// tag, else its short commit ("" nothing is live).
	Version   string     `json:"version,omitempty"`
	Commit    string     `json:"commit,omitempty"`
	LiveSince *time.Time `json:"live_since,omitempty"`
	State     string     `json:"state"`
	// From is the environment before this one in the chain, Behind how
	// many commits live there aren't live here (state "behind"; nil when
	// not counted yet).
	From   string `json:"from,omitempty"`
	Behind *int   `json:"behind,omitempty"`
	// Deploy is the deploy the state is about (awaiting, deploying,
	// waiting for its build, failed), if any.
	Deploy        string `json:"deploy,omitempty"`
	DeployVersion string `json:"deploy_version,omitempty"` // what Deploy deploys
	// CanApprove: the caller may approve Deploy (awaiting_approval).
	CanApprove bool `json:"can_approve,omitempty"`
	// Approvers says who may approve it otherwise: "an admin (or owner)".
	Approvers string `json:"approvers,omitempty"`
}

// releaseNext is the one action a row suggests.
type releaseNext struct {
	Kind        string `json:"kind"`                  // fix_build, approve, deploy, promote, ship, release or none
	Environment string `json:"environment,omitempty"` // approve, deploy, promote, ship: where to
	From        string `json:"from,omitempty"`        // promote: the environment; ship, release: the last release tag
	Version     string `json:"version,omitempty"`     // approve, deploy, promote: what; ship, release: the next patch, as a tag
	Deploy      string `json:"deploy,omitempty"`      // approve: the deploy
	URL         string `json:"url,omitempty"`         // fix_build: the failed run
	// ship and release: Commit is what to tag; Also names the other
	// environments that deploy the release on their own; Approvers says who
	// must approve the deploy ("" nobody); Blocked why the caller can't do it
	// now (their role, a freeze, a missing requirement).
	Commit    string   `json:"commit,omitempty"`
	Also      []string `json:"also,omitempty"`
	Approvers string   `json:"approvers,omitempty"`
	Blocked   string   `json:"blocked,omitempty"`
}

// listReleases is GET /api/releases. ?hide= (ids, comma-separated or
// repeated) leaves projects out, as the all-projects board's Projects
// filter does.
func (s *Server) listReleases(w http.ResponseWriter, r *http.Request) {
	sv, ok := s.service(w, r)
	if !ok {
		return
	}
	hide := map[string]bool{}
	for _, v := range r.URL.Query()["hide"] {
		for id := range strings.SplitSeq(v, ",") {
			if id = strings.TrimSpace(id); id != "" {
				hide[id] = true
			}
		}
	}
	fromHub, now := auth.FromHub(r.Context()), time.Now()
	var projects []model.Project
	ids := map[string]bool{}
	for _, p := range sv.data.ListProjects() {
		if fromHub && p.LinkedFromHub() || hide[p.ID] {
			continue
		}
		projects = append(projects, p)
		ids[p.ID] = true
	}
	// One walk of the store's deploys for every project, not one each.
	deploys := sv.data.DeploysOfProjects(ids)
	out := releasesAnswer{Projects: []releaseSummary{}}
	for _, p := range projects {
		if sum, ok := s.releaseSummaryOf(sv, p, deploys[p.ID], now); ok {
			out.Projects = append(out.Projects, sum)
		}
	}
	writeJSON(w, http.StatusOK, out)
}

// releaseSummaryOf gathers p's summary for sv's caller from what Dash
// keeps (deploys are p's, newest first), and asks for its git counts in
// the background when they are missing or old. False: p has neither
// builds nor environments.
func (s *Server) releaseSummaryOf(sv *service, p model.Project, deploys []model.Deploy, now time.Time) (releaseSummary, bool) {
	in := releaseInput{Project: p, Now: now, Deploys: map[string][]model.Deploy{}}
	if s.CI != nil && s.CI.Watches(p) {
		st := s.CI.Status(p.ID)
		in.CI = &st
		in.History = slices.Clone(st.Runs)
		for _, h := range s.CI.ReleaseHistory(p.ID) {
			in.History = append(in.History, gitops.Run{ID: h.ID, Workflow: h.Workflow, Status: h.Status, Conclusion: h.Conclusion,
				CreatedAt: h.CreatedAt, StartedAt: h.StartedAt, UpdatedAt: h.UpdatedAt})
		}
	}
	if in.CI == nil && len(p.Environments) == 0 {
		return releaseSummary{}, false
	}
	for _, d := range deploys {
		in.Deploys[d.Environment] = append(in.Deploys[d.Environment], d)
	}
	in.MayApprove = func(d model.Deploy) bool {
		_, err := s.mayDecide(sv.c, p, d, true)
		return err == nil
	}
	in.Approvers = func(e model.Environment, by int64) string { return s.approvers(sv.c, e, by) }
	in.MayShip = func(e *model.Environment, sha string) string {
		err := sv.canRelease()
		if e != nil {
			err = sv.mayShip(p, *e, sha, now)
		}
		if err != nil {
			return plainErr(err)
		}
		return ""
	}
	in.Caller = sv.c.User
	ask := countsAsk{Pairs: livePairs(p, in.Deploys), Live: liveCommits(p, in.Deploys)}
	if in.CI != nil {
		ask.SHA = in.CI.SHA
		if in.CI.Release != nil {
			ask.Release = in.CI.Release.Tag
		}
	}
	in.Counts = s.relCounts.get(s, p, ask, now)
	return buildReleaseSummary(in), true
}

// releaseInput is what a release summary is made from.
type releaseInput struct {
	Project model.Project
	// CI is the default branch's build status; nil: Dash doesn't follow
	// the project's builds.
	CI *ci.Status
	// History are the runs a running build's ETA goes by: CI's and the
	// past release builds' (in any order).
	History []gitops.Run
	// Deploys are each environment's deploys, newest first.
	Deploys map[string][]model.Deploy
	// MayApprove says whether the caller may approve d (nil: nobody may).
	MayApprove func(d model.Deploy) bool
	// Approvers says who may approve a deploy to e that by started ("":
	// it needs no approval); MayShip why the caller can't ship commit sha to
	// e, or (nil) only tag it ("": they can). Both may be nil: nothing said.
	Approvers func(e model.Environment, by int64) string
	MayShip   func(e *model.Environment, sha string) string
	Caller    int64 // the caller's user id
	Counts    releaseGit
	Now       time.Time
}

// releaseGit are the git counts of a project's summary, as far as known.
type releaseGit struct {
	Tag       string // the last release tag ("" none, or unknown)
	TagCommit string // the commit Tag is on
	TagKnown  bool   // Tag was looked up
	// Since counts the commits of the build's commit since Tag (nil: unknown).
	Since *int
	// Pairs maps a commitPair to the commits Head has that Base hasn't.
	Pairs map[commitPair]int
}

// buildReleaseSummary makes a project's release summary of in.
func buildReleaseSummary(in releaseInput) releaseSummary {
	p := in.Project
	out := releaseSummary{ProjectID: p.ID, Name: p.Name, Branch: p.DefaultBranch, Environments: []releaseEnv{}}
	if in.CI != nil {
		b := summarizeBuild(*in.CI, in.History, in.Now)
		out.Build = &b
		if in.CI.SHA != "" {
			out.Unreleased = &releaseUnreleased{Tag: in.Counts.Tag, Counted: in.Counts.TagKnown, Commits: in.Counts.Since}
		}
		if rel := in.CI.Release; rel != nil {
			out.ReleaseBuild = &releaseTagBuild{Tag: rel.Tag, State: rel.State}
		}
	}
	live := map[string]*model.Deploy{}
	for _, e := range p.Environments {
		live[e.Name] = liveDeployOf(in.Deploys[e.Name])
	}
	for _, i := range chainOrder(p.Environments) {
		e := p.Environments[i]
		out.Environments = append(out.Environments, envSummary(in, e.Name, promoteSource(p.Environments, i), live))
	}
	out.NextAction = nextAction(out, deployNext(p, in.Counts, out.ReleaseBuild, live, out.Environments), shipNext(in, out))
	return out
}

// deployNext is the deploy of the latest release tag (counts.Tag) that a
// row suggests, if any: to the first environment, in chain order, that
// takes release tags or the default branch's commits, doesn't deploy on
// its own, takes this one (a pre-release only when it includes them, which
// one with source main never does), has nothing on its way, and runs
// something that doesn't contain the release yet: never a step backwards.
// nil: none, as when the release's own build failed (build).
func deployNext(p model.Project, counts releaseGit, build *releaseTagBuild, live map[string]*model.Deploy, envs []releaseEnv) *releaseNext {
	tag := counts.Tag
	if tag == "" || build != nil && build.Tag == tag && build.State == ci.ReleaseFailed {
		return nil
	}
	f, err := release.ParseFormat(p.TagFormat)
	pre := err == nil && f.IsPre(tag)
	for _, re := range envs {
		e, ok := p.Environment(re.Name)
		if !ok || e.PromotesFrom() != "" || e.AutoDeploy || pre && !(e.TakesReleasesOnly() && e.IncludePrereleases) {
			continue
		}
		if re.State != relEnvUpToDate && re.State != relEnvNone && re.State != relEnvFailed {
			continue
		}
		if l := live[e.Name]; l != nil && (l.Tag == tag || versionOf(*l) == tag || containsTag(counts, l.Commit, !e.TakesReleasesOnly())) {
			continue
		}
		return &releaseNext{Kind: relActDeploy, Environment: e.Name, Version: tag}
	}
	return nil
}

// containsTag reports whether commit has the last release tag's commit in
// its history. Not counted yet (or git couldn't), it is unknown.
func containsTag(counts releaseGit, commit string, unknown bool) bool {
	if commit != "" && commit == counts.TagCommit {
		return true
	}
	if n, ok := counts.Pairs[commitPair{Base: commit, Head: counts.TagCommit}]; ok && n >= 0 {
		return n == 0
	}
	return unknown
}

// liveDeployOf is the deploy live among deploys (newest first), if any.
func liveDeployOf(deploys []model.Deploy) *model.Deploy {
	for i, d := range deploys {
		if d.Status == model.DeployLive {
			return &deploys[i]
		}
	}
	return nil
}

// versionOf names what deploy d deploys: its version, else its release
// tag, else its short commit.
func versionOf(d model.Deploy) string {
	switch {
	case d.Version != "":
		return d.Version
	case d.Tag != "":
		return d.Tag
	case d.Commit != "":
		return gitops.ShortSHA(d.Commit)
	}
	return gitops.ShortSHA(d.Ref)
}

// envSummary is environment name's row; from is the environment before
// it in the chain ("" none), live what is live on each.
func envSummary(in releaseInput, name, from string, live map[string]*model.Deploy) releaseEnv {
	out := releaseEnv{Name: name, From: from}
	if l := live[name]; l != nil {
		out.Version, out.Commit = versionOf(*l), l.Commit
		if t := l.LiveSince(); !t.IsZero() {
			out.LiveSince = &t
		}
	}
	var awaiting, active, waiting, failed string
	finished := false // the newest finished deploy was seen
	versions := map[string]string{}
	for _, d := range in.Deploys[name] {
		versions[d.ID] = versionOf(d)
		switch {
		case d.Status == model.DeployAwaiting:
			// The newest one the caller may approve, else the newest.
			may := in.MayApprove != nil && in.MayApprove(d)
			if awaiting == "" || may && !out.CanApprove {
				awaiting, out.CanApprove = d.ID, may
			}
		case d.Status.Active() || d.Status == model.DeployQueued:
			active = cmp.Or(active, d.ID)
		case d.Status == model.DeployWaitingBuild:
			waiting = cmp.Or(waiting, d.ID)
		case d.Status.Done() && !finished:
			// Only the newest finished deploy counts: a failure the live
			// one came after is over. A cancelled one failed no one.
			finished = true
			if d.Status == model.DeployFailed && !d.Cancelled {
				failed = d.ID
			}
		}
	}
	behind, n := isBehind(in.Counts, live[name], live[from])
	switch {
	case awaiting != "":
		out.State, out.Deploy = relEnvAwaiting, awaiting
	case active != "":
		out.State, out.Deploy = relEnvDeploying, active
	case waiting != "":
		out.State, out.Deploy = relEnvWaitBuild, waiting
	case failed != "":
		out.State, out.Deploy = relEnvFailed, failed
	case behind:
		out.State, out.Behind = relEnvBehind, n
	case live[name] != nil:
		out.State = relEnvUpToDate
	default:
		out.State = relEnvNone
	}
	out.DeployVersion = versions[out.Deploy]
	if e, ok := in.Project.Environment(name); ok && out.State == relEnvAwaiting && !out.CanApprove && in.Approvers != nil {
		for _, d := range in.Deploys[name] {
			if d.ID == awaiting {
				out.Approvers = in.Approvers(e, d.By)
			}
		}
	}
	return out
}

// isBehind reports whether src (live on the environment before) has
// commits that cur (live here) hasn't, and how many when counted. With
// nothing live here, anything live there is ahead. Not counted yet, the
// newer of the two going live decides.
func isBehind(counts releaseGit, cur, src *model.Deploy) (bool, *int) {
	if src == nil || src.Commit == "" {
		return false, nil
	}
	if cur == nil || cur.Commit == "" {
		return true, nil
	}
	if cur.Commit == src.Commit {
		return false, nil
	}
	if n, ok := counts.Pairs[commitPair{Base: cur.Commit, Head: src.Commit}]; ok && n >= 0 {
		return n > 0, &n
	}
	return src.LiveSince().After(cur.LiveSince()), nil
}

// livePairs are the commit pairs p's summary counts: what is live on each
// environment against what is live on the one before it in the chain.
func livePairs(p model.Project, deploys map[string][]model.Deploy) []commitPair {
	var out []commitPair
	for i, e := range p.Environments {
		from := promoteSource(p.Environments, i)
		cur, src := liveDeployOf(deploys[e.Name]), liveDeployOf(deploys[from])
		if from != "" && cur != nil && src != nil && gitops.IsSHA(cur.Commit) && gitops.IsSHA(src.Commit) && cur.Commit != src.Commit {
			out = append(out, commitPair{Base: cur.Commit, Head: src.Commit})
		}
	}
	return out
}

// liveCommits are the commits live on p's environments that a deploy of
// the last release may be suggested to (deployNext): how far the release
// is ahead of each is counted.
func liveCommits(p model.Project, deploys map[string][]model.Deploy) []string {
	var out []string
	for _, e := range p.Environments {
		if e.PromotesFrom() != "" || e.AutoDeploy {
			continue
		}
		if l := liveDeployOf(deploys[e.Name]); l != nil && gitops.IsSHA(l.Commit) && !slices.Contains(out, l.Commit) {
			out = append(out, l.Commit)
		}
	}
	return out
}

// withTagPairs adds to pairs those of the release tag's commit against each
// of live, the commits environments run.
func withTagPairs(pairs []commitPair, live []string, tagCommit string) []commitPair {
	out := slices.Clone(pairs)
	if !gitops.IsSHA(tagCommit) {
		return out
	}
	for _, c := range live {
		if pr := (commitPair{Base: c, Head: tagCommit}); c != tagCommit && !slices.Contains(out, pr) {
			out = append(out, pr)
		}
	}
	return out
}

// chainOrder is the order of envs (indexes) along their promote chains:
// each chain from its first environment (one nothing promotes to) on, the
// chains in settings order, then any environment they leave out (a loop).
func chainOrder(envs []model.Environment) []int {
	seen := make([]bool, len(envs))
	var out []int
	idx := func(name string) int {
		return slices.IndexFunc(envs, func(e model.Environment) bool { return e.Name == name })
	}
	for i := range envs {
		if seen[i] || promoteSource(envs, i) != "" {
			continue
		}
		for j := i; j >= 0 && !seen[j]; j = idx(promoteTarget(envs, j)) {
			seen[j] = true
			out = append(out, j)
		}
	}
	for i := range envs {
		if !seen[i] {
			out = append(out, i)
		}
	}
	return out
}

// summarizeBuild is the default branch's build of st at now; history are
// the runs an ETA goes by.
func summarizeBuild(st ci.Status, history []gitops.Run, now time.Time) releaseBuild {
	head := st.HeadRuns()
	out := releaseBuild{SHA: st.SHA}
	switch st.State {
	case ci.Passing:
		out.State = relBuildPassed
	case ci.Failing:
		out.State = relBuildFailed
	case ci.Running:
		out.State = relBuildRunning
	default:
		// None, or Unknown: gh failed, GitHub's rate limit paused the
		// polls, or the branch wasn't polled yet.
		out.State, out.SHA = relBuildNone, ""
		if st.State == ci.Unknown {
			out.Note = buildNote(st)
		}
		if out.Note != "" {
			out.State = relBuildUnknown
		}
		return out
	}
	if len(head) > 0 {
		out.URL = head[0].URL
	}
	var ended, started, eta time.Time
	for _, r := range head {
		if r.Done() {
			ended = later(ended, r.UpdatedAt)
			if r.Failed() && out.FailedJob == "" {
				out.FailedJob = r.Workflow
				if out.State == relBuildFailed {
					out.URL = r.URL
				}
			}
			continue
		}
		start := r.StartedAt
		if start.IsZero() {
			start = r.CreatedAt
		}
		if started.IsZero() || start.Before(started) {
			started = start
			if out.State == relBuildRunning {
				out.URL = r.URL
			}
		}
		if typ := typicalRun(r, history); typ > 0 && !start.IsZero() {
			eta = later(eta, start.Add(typ))
		}
	}
	at := ended
	if out.State == relBuildRunning {
		at = started
	}
	if !at.IsZero() {
		out.At = &at
	}
	if out.State == relBuildRunning && !eta.IsZero() {
		if eta.Before(now) {
			eta = now // taking longer than usual
		}
		out.ETA = &eta
	}
	return out
}

// buildNote says why Dash can't tell how st's build went now, or "".
func buildNote(st ci.Status) string {
	if rl := st.RateLimit; rl != nil {
		if rl.NoLogin {
			return "gh isn't logged in, so GitHub's rate limit paused the checks"
		}
		return "GitHub's rate limit paused the checks"
	}
	return st.Error
}

func later(a, b time.Time) time.Time {
	if b.After(a) {
		return b
	}
	return a
}

// buildSamples is how many earlier runs an ETA goes by (eta.js's SAMPLES).
const buildSamples = 10

// typicalRun is the median time of the newest buildSamples successful
// runs of r's workflow in history (0: none), as buildeta.js's typicalRun.
func typicalRun(r gitops.Run, history []gitops.Run) time.Duration {
	runs := slices.Clone(history)
	sort.SliceStable(runs, func(i, j int) bool { return runs[i].CreatedAt.After(runs[j].CreatedAt) })
	seen := map[int64]bool{}
	var took []time.Duration
	for _, x := range runs {
		if len(took) >= buildSamples {
			break
		}
		if x.ID == r.ID || x.Workflow != r.Workflow || seen[x.ID] || !x.Done() || x.Conclusion != "success" || x.StartedAt.IsZero() {
			continue
		}
		seen[x.ID] = true
		if d := x.UpdatedAt.Sub(x.StartedAt); d > 0 {
			took = append(took, d)
		}
	}
	if len(took) == 0 {
		return 0
	}
	slices.Sort(took)
	mid := len(took) / 2
	if len(took)%2 == 1 {
		return took[mid]
	}
	return (took[mid-1] + took[mid]) / 2
}

// nextAction is the one thing sum suggests doing, in this order: fix a
// failed build, approve a deploy the caller may approve, deploy the latest
// release (deploy: deployNext's, nil none), promote to the first
// environment behind the one before it (not while a newer deploy is on its
// way there), ship or release the unreleased commits that built (ship:
// shipNext's, nil none).
func nextAction(sum releaseSummary, deploy, ship *releaseNext) releaseNext {
	if sum.Build != nil && sum.Build.State == relBuildFailed {
		return releaseNext{Kind: relActFixBuild, URL: sum.Build.URL}
	}
	byName := map[string]releaseEnv{}
	for _, e := range sum.Environments {
		byName[e.Name] = e
	}
	for _, e := range sum.Environments {
		if e.State == relEnvAwaiting && e.CanApprove {
			return releaseNext{Kind: relActApprove, Environment: e.Name, Deploy: e.Deploy, Version: e.DeployVersion}
		}
	}
	if deploy != nil {
		return *deploy
	}
	for _, e := range sum.Environments {
		if e.State == relEnvBehind && !onItsWay(byName[e.From]) {
			return releaseNext{Kind: relActPromote, Environment: e.Name, From: e.From, Version: byName[e.From].Version}
		}
	}
	if ship != nil {
		return *ship
	}
	return releaseNext{Kind: relActNone}
}

// onItsWay reports whether a deploy to e runs, is queued, or waits for its
// release build.
func onItsWay(e releaseEnv) bool { return e.State == relEnvDeploying || e.State == relEnvWaitBuild }

// shipNext is the release of sum's unreleased commits that a row suggests
// (nil: none, or they haven't built): the next patch, shipped to the first
// environment that takes it (shipTargets), or only tagged when none does.
// While a deploy is on its way there, that comes first.
func shipNext(in releaseInput, sum releaseSummary) *releaseNext {
	p, u := in.Project, sum.Unreleased
	if u == nil || u.Commits == nil || *u.Commits <= 0 || sum.Build.State != relBuildPassed {
		return nil
	}
	f, err := release.ParseFormat(p.TagFormat)
	if err != nil {
		return nil
	}
	var tags []string
	if u.Tag != "" {
		tags = []string{u.Tag}
	}
	t, err := f.Resolve(tags, "", release.Patch)
	if err != nil {
		return nil
	}
	out := &releaseNext{Kind: relActRelease, From: u.Tag, Version: t.Name, Commit: sum.Build.SHA}
	var target *model.Environment
	for i, e := range shipTargets(p, false) {
		if i > 0 {
			out.Also = append(out.Also, e.Name)
			continue
		}
		target = &e
		out.Kind, out.Environment = relActShip, e.Name
		if in.Approvers != nil {
			out.Approvers = in.Approvers(e, in.Caller)
		}
	}
	if target != nil && slices.ContainsFunc(sum.Environments, func(e releaseEnv) bool { return e.Name == target.Name && onItsWay(e) }) {
		return nil
	}
	if in.MayShip != nil {
		out.Blocked = in.MayShip(target, out.Commit)
	}
	return out
}

// ---- the git counts, made in the background ----

// releaseCountsTTL is how long a project's release tag count is kept
// before it is counted again (a tag pushed from elsewhere). Counts
// between two commits never change: they are kept while still asked for.
const releaseCountsTTL = 5 * time.Minute

// releaseCounts keeps each project's git counts for GET /api/releases.
type releaseCounts struct {
	mu   sync.Mutex
	m    map[string]releaseGitEntry // project id →
	busy map[string]bool            // projects being counted
}

type releaseGitEntry struct {
	key  string // the countsAsk.key Tag and Since are of
	at   time.Time
	git  releaseGit
	done bool // Tag and Since were counted for key
}

// countsAsk is what a project's summary needs counted.
type countsAsk struct {
	SHA string // the build's commit
	// Release is the release tag Dash follows the build of: a new one means
	// the last release tag is another now.
	Release string
	Pairs   []commitPair
	// Live are commits to count the last release tag against.
	Live []string
}

// key is what the last release tag, and the commits since, depend on.
func (a countsAsk) key(p model.Project) string {
	return strings.Join([]string{a.SHA, p.TagFormat, a.Release}, " ")
}

// get is what is known of p's counts; whatever ask needs that is missing
// or old is counted in the background, and a releases.updated event says
// when it changed.
func (c *releaseCounts) get(s *Server, p model.Project, ask countsAsk, now time.Time) releaseGit {
	key := ask.key(p)
	c.mu.Lock()
	defer c.mu.Unlock()
	e := c.m[p.ID]
	out := releaseGit{Pairs: map[commitPair]int{}}
	if e.done && e.key == key {
		out.Tag, out.TagCommit, out.TagKnown, out.Since = e.git.Tag, e.git.TagCommit, e.git.TagKnown, e.git.Since
	}
	var missing []commitPair
	for _, pr := range withTagPairs(ask.Pairs, ask.Live, out.TagCommit) {
		if n, ok := e.git.Pairs[pr]; ok {
			out.Pairs[pr] = n
		} else {
			missing = append(missing, pr)
		}
	}
	stale := gitops.IsSHA(ask.SHA) && (!e.done || e.key != key || now.Sub(e.at) > releaseCountsTTL)
	if (stale || len(missing) > 0) && !c.busy[p.ID] && (s.hub() || s.Git != nil) {
		if c.busy == nil {
			c.busy = map[string]bool{}
		}
		c.busy[p.ID] = true
		go c.count(s, p, ask, out.TagCommit, stale)
	}
	return out
}

// count makes p's counts (the tag ones only when tags, else the tag stays
// on tagCommit) and keeps them.
func (c *releaseCounts) count(s *Server, p model.Project, ask countsAsk, tagCommit string, tags bool) {
	defer func() {
		c.mu.Lock()
		delete(c.busy, p.ID)
		c.mu.Unlock()
	}()
	ctx, cancel := context.WithTimeout(context.Background(), tagsTimeout)
	defer cancel()
	sv := s.as(Caller{Org: p.OrgID})
	key := ask.key(p)
	fresh := releaseGit{Pairs: map[commitPair]int{}}
	counted := false
	if tags {
		format := p.TagFormat
		if format == "" {
			format = release.DefaultFormat
		}
		if got, err := sv.releaseTagsOf(ctx, p, tagsQuery{Format: format, List: true, Live: ask.SHA}); err == nil {
			counted, fresh.TagKnown, tagCommit = true, true, ""
			if len(got.Tags) > 0 {
				t := got.Tags[0] // the highest version
				fresh.Tag, fresh.TagCommit, tagCommit = t.Tag, t.Commit, t.Commit
				if t.Compared {
					n := t.Behind // the commits ask.SHA has that the tag hasn't
					fresh.Since = &n
				}
			}
		}
	}
	pairs := withTagPairs(ask.Pairs, ask.Live, tagCommit)
	if len(pairs) > 0 {
		counts := s.comparePairs(ctx, sv, p, pairs)
		for i, n := range counts {
			if i < len(pairs) && n >= 0 {
				fresh.Pairs[pairs[i]] = n
			}
		}
	}
	c.mu.Lock()
	if c.m == nil {
		c.m = map[string]releaseGitEntry{}
	}
	old := c.m[p.ID]
	e := releaseGitEntry{key: old.key, at: old.at, git: releaseGit{Tag: old.git.Tag, TagCommit: old.git.TagCommit, TagKnown: old.git.TagKnown, Since: old.git.Since, Pairs: fresh.Pairs}, done: old.done}
	if counted {
		e.key, e.at, e.done = key, time.Now(), true
		e.git.Tag, e.git.TagCommit, e.git.TagKnown, e.git.Since = fresh.Tag, fresh.TagCommit, fresh.TagKnown, fresh.Since
	} else if tags {
		e.at = time.Now() // couldn't count: wait the TTL before trying again
		if old.key != key {
			e.key, e.done, e.git.Tag, e.git.TagCommit, e.git.TagKnown, e.git.Since = key, true, "", "", false, nil
		}
	}
	for pr, n := range old.git.Pairs { // keep what was asked again but not counted now
		if _, ok := e.git.Pairs[pr]; !ok && slices.Contains(pairs, pr) {
			e.git.Pairs[pr] = n
		}
	}
	changed := e.git.Tag != old.git.Tag || e.git.TagCommit != old.git.TagCommit || !sameCount(e.git.Since, old.git.Since) || len(e.git.Pairs) != len(old.git.Pairs)
	for pr, n := range e.git.Pairs {
		if m, ok := old.git.Pairs[pr]; !ok || m != n {
			changed = true
		}
	}
	c.m[p.ID] = e
	c.mu.Unlock()
	if changed && s.Hub != nil {
		s.Hub.Publish(model.Event{Type: model.EvReleases, ProjectID: p.ID, OrgID: p.OrgID, Time: time.Now()})
	}
}

// expire has project id's tags counted again at the next look: a release
// was refused because of a tag Dash hadn't counted yet, perhaps.
func (c *releaseCounts) expire(id string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if e, ok := c.m[id]; ok {
		e.at = time.Time{}
		c.m[id] = e
	}
}

func sameCount(a, b *int) bool {
	return a == nil && b == nil || a != nil && b != nil && *a == *b
}
