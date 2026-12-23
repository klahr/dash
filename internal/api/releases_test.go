package api

import (
	"encoding/json"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/klahr/dash/internal/ci"
	"github.com/klahr/dash/internal/gitops"
	"github.com/klahr/dash/internal/model"
)

const (
	relA = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	relB = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
)

var relNow = time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)

// relLive is a deploy of commit to env, live since ago before relNow.
func relLive(id, env, commit, version string, ago time.Duration) model.Deploy {
	at := relNow.Add(-ago)
	return model.Deploy{ID: id, Environment: env, Commit: commit, Version: version, Status: model.DeployLive, CreatedAt: at,
		Phases: []model.DeployPhase{{Status: model.DeployLive, At: at}}}
}

// relCI is a CI status of commit relB whose one workflow, "test", ended as conclusion
// ("" still running).
func relCI(conclusion string) *ci.Status {
	r := gitops.Run{ID: 1, Workflow: "test", SHA: relB, URL: "https://github.example.com/run/1", Status: "completed", Conclusion: conclusion,
		CreatedAt: relNow.Add(-10 * time.Minute), StartedAt: relNow.Add(-10 * time.Minute), UpdatedAt: relNow.Add(-5 * time.Minute)}
	state := ci.Passing
	switch conclusion {
	case "failure":
		state = ci.Failing
	case "":
		r.Status, state = "in_progress", ci.Running
	}
	return &ci.Status{State: state, SHA: relB, Runs: []gitops.Run{r}}
}

// relProject has staging, then production, which needs it live on staging
// first: listed the other way round, so the chain order shows.
func relProject() model.Project {
	return model.Project{ID: "p1", Name: "shop", DefaultBranch: "main", Environments: []model.Environment{
		{Name: "production", Source: model.SourcePromote, PromoteFrom: "staging"},
		{Name: "staging"},
	}}
}

func intp(n int) *int { return &n }

// relInput is relProject with staging ahead of production (relB live
// there, relA on production, 3 commits apart), and 4 unreleased commits.
func relInput(build *ci.Status) releaseInput {
	return releaseInput{Project: relProject(), CI: build, Now: relNow,
		Deploys: map[string][]model.Deploy{
			"staging":    {relLive("d2", "staging", relB, "1.2.0", time.Hour)},
			"production": {relLive("d1", "production", relA, "1.1.0", 24*time.Hour)},
		},
		Counts: releaseGit{Tag: "1.2.0", TagKnown: true, Since: intp(4), Pairs: map[commitPair]int{{Base: relA, Head: relB}: 3}},
	}
}

// awaitOn adds a deploy to env waiting for an approval, which the caller
// may approve when may.
func awaitOn(in *releaseInput, env string, may bool) {
	d := model.Deploy{ID: "d9", Environment: env, Ref: relB, Version: "1.2.0", Status: model.DeployAwaiting, CreatedAt: relNow}
	in.Deploys[env] = append([]model.Deploy{d}, in.Deploys[env]...)
	in.MayApprove = func(x model.Deploy) bool { return may && x.ID == d.ID }
}

// mainInput is a project whose one environment, production, takes the
// default branch's commits and doesn't deploy on its own (Dash's own is
// one): relA live there, the latest release 1.2.0 on relB, and pairs the
// commits counted between them.
func mainInput(pairs map[commitPair]int) releaseInput {
	in := relInput(relCI("success"))
	in.Project.Environments = []model.Environment{{Name: "production", Source: model.SourceMain}}
	in.Counts.TagCommit, in.Counts.Pairs = relB, pairs
	return in
}

func envNamedIn(t *testing.T, sum releaseSummary, name string) releaseEnv {
	t.Helper()
	for _, e := range sum.Environments {
		if e.Name == name {
			return e
		}
	}
	t.Fatalf("no environment %s in %+v", name, sum.Environments)
	return releaseEnv{}
}

// relShip is the next action that ships version, the next after from, to env.
func relShip(env, from, version string) releaseNext {
	return releaseNext{Kind: relActShip, Environment: env, From: from, Version: version, Commit: relB}
}

// next_action goes, in order: a failed build, an approval the caller may
// give, a deploy of the latest release, a promotion to an environment
// behind, shipping the commits that built (only tagging them, where nothing
// takes a release); else none.
func TestReleaseNextActionPrecedence(t *testing.T) {
	cases := []struct {
		name  string
		input func() releaseInput
		want  releaseNext
	}{
		{"failed build first", func() releaseInput {
			in := relInput(relCI("failure"))
			awaitOn(&in, "production", true)
			return in
		}, releaseNext{Kind: relActFixBuild, URL: "https://github.example.com/run/1"}},
		{"then an approval", func() releaseInput {
			in := relInput(relCI("success"))
			awaitOn(&in, "production", true)
			return in
		}, releaseNext{Kind: relActApprove, Environment: "production", Deploy: "d9", Version: "1.2.0"}},
		{"not one the caller may give", func() releaseInput {
			in := relInput(relCI("success"))
			awaitOn(&in, "staging", false)
			return in
		}, releaseNext{Kind: relActPromote, Environment: "production", From: "staging", Version: "1.2.0"}},
		{"then a deploy of the latest release", func() releaseInput {
			in := relInput(relCI("success"))
			in.Project.Environments = append(in.Project.Environments, model.Environment{Name: "beta", Source: model.SourceReleases})
			in.Deploys["beta"] = []model.Deploy{relLive("d3", "beta", relA, "1.1.0", time.Hour)}
			return in
		}, releaseNext{Kind: relActDeploy, Environment: "beta", Version: "1.2.0"}},
		{"not where it deploys on its own, or runs already", func() releaseInput {
			in := relInput(relCI("success"))
			in.Project.Environments = append(in.Project.Environments,
				model.Environment{Name: "beta", Source: model.SourceReleases, AutoDeploy: true},
				model.Environment{Name: "qa", Source: model.SourceReleases})
			in.Deploys["qa"] = []model.Deploy{relLive("d3", "qa", relB, "1.2.0", time.Hour)}
			return in
		}, releaseNext{Kind: relActPromote, Environment: "production", From: "staging", Version: "1.2.0"}},
		{"not a pre-release where they aren't included", func() releaseInput {
			in := relInput(relCI("success"))
			in.Project.TagFormat = "X.Y.Z"
			in.Project.Environments = append(in.Project.Environments, model.Environment{Name: "beta", Source: model.SourceReleases})
			in.Deploys["beta"] = []model.Deploy{relLive("d3", "beta", relA, "1.1.0", time.Hour)}
			in.Counts.Tag = "1.3.0-rc.1"
			return in
		}, releaseNext{Kind: relActPromote, Environment: "production", From: "staging", Version: "1.2.0"}},
		{"a pre-release where they are", func() releaseInput {
			in := relInput(relCI("success"))
			in.Project.TagFormat = "X.Y.Z"
			in.Project.Environments = append(in.Project.Environments, model.Environment{Name: "beta", Source: model.SourceReleases, IncludePrereleases: true})
			in.Deploys["beta"] = []model.Deploy{relLive("d3", "beta", relA, "1.1.0", time.Hour)}
			in.Counts.Tag = "1.3.0-rc.1"
			return in
		}, releaseNext{Kind: relActDeploy, Environment: "beta", Version: "1.3.0-rc.1"}},
		{"not where a deploy is on its way", func() releaseInput {
			in := relInput(relCI("success"))
			in.Project.Environments = append(in.Project.Environments, model.Environment{Name: "beta", Source: model.SourceReleases})
			in.Deploys["beta"] = []model.Deploy{
				{ID: "d4", Environment: "beta", Ref: relB, Status: model.DeployQueued, CreatedAt: relNow},
				relLive("d3", "beta", relA, "1.1.0", time.Hour)}
			return in
		}, releaseNext{Kind: relActPromote, Environment: "production", From: "staging", Version: "1.2.0"}},
		{"to an environment on Main that doesn't deploy on its own", func() releaseInput {
			return mainInput(map[commitPair]int{{Base: relA, Head: relB}: 2})
		}, releaseNext{Kind: relActDeploy, Environment: "production", Version: "1.2.0"}},
		{"not on Main when a newer commit is live: it has the release", func() releaseInput {
			return mainInput(map[commitPair]int{{Base: relA, Head: relB}: 0})
		}, relShip("production", "1.2.0", "1.2.1")},
		{"not on Main until it is counted", func() releaseInput { return mainInput(nil) },
			relShip("production", "1.2.0", "1.2.1")},
		{"not on Main when the release's commit is live, untagged", func() releaseInput {
			in := mainInput(nil)
			in.Deploys["production"] = []model.Deploy{relLive("d1", "production", relB, "", time.Hour)}
			return in
		}, relShip("production", "1.2.0", "1.2.1")},
		{"on Main with nothing live yet", func() releaseInput {
			in := mainInput(nil)
			delete(in.Deploys, "production")
			return in
		}, releaseNext{Kind: relActDeploy, Environment: "production", Version: "1.2.0"}},
		{"not on Main when it deploys on its own", func() releaseInput {
			in := mainInput(map[commitPair]int{{Base: relA, Head: relB}: 2})
			in.Project.Environments[0].AutoDeploy = true
			return in
		}, releaseNext{Kind: relActRelease, From: "1.2.0", Version: "1.2.1", Commit: relB}},
		{"not a pre-release on Main", func() releaseInput {
			in := mainInput(map[commitPair]int{{Base: relA, Head: relB}: 2})
			in.Counts.Tag = "1.3.0-rc.1"
			return in
		}, relShip("production", "1.3.0-rc.1", "1.3.0")},
		{"not a release whose build failed", func() releaseInput {
			in := mainInput(map[commitPair]int{{Base: relA, Head: relB}: 2})
			in.CI.Release = &ci.Release{Tag: "1.2.0", State: ci.ReleaseFailed}
			return in
		}, relShip("production", "1.2.0", "1.2.1")},
		{"never backwards where releases go either", func() releaseInput {
			in := mainInput(map[commitPair]int{{Base: relA, Head: relB}: 0})
			in.Project.Environments[0].Source = model.SourceReleases
			return in
		}, relShip("production", "1.2.0", "1.2.1")},
		{"then a promotion", func() releaseInput { return relInput(relCI("success")) },
			releaseNext{Kind: relActPromote, Environment: "production", From: "staging", Version: "1.2.0"}},
		{"then Ship", func() releaseInput {
			in := relInput(relCI("success"))
			in.Deploys["production"] = []model.Deploy{relLive("d1", "production", relB, "1.2.0", time.Minute)}
			return in
		}, relShip("staging", "1.2.0", "1.2.1")},
		{"Ship names the others that deploy releases on their own", func() releaseInput {
			in := mainInput(map[commitPair]int{{Base: relA, Head: relB}: 0})
			in.Project.Environments = append(in.Project.Environments, model.Environment{Name: "beta", Source: model.SourceReleases, AutoDeploy: true})
			in.Approvers = func(e model.Environment, _ int64) string { return "whoever for " + e.Name }
			in.MayShip = func(e *model.Environment, sha string) string { return e.Name + " is frozen" }
			return in
		}, releaseNext{Kind: relActShip, Environment: "production", From: "1.2.0", Version: "1.2.1", Commit: relB, Also: []string{"beta"},
			Approvers: "whoever for production", Blocked: "production is frozen"}},
		{"not where each merge deploys on its own: the next that takes it", func() releaseInput {
			in := mainInput(map[commitPair]int{{Base: relA, Head: relB}: 0})
			in.Project.Environments = append([]model.Environment{{Name: "dev", Source: model.SourceMain, AutoDeploy: true}}, in.Project.Environments...)
			return in
		}, relShip("production", "1.2.0", "1.2.1")},
		{"no Ship while a deploy is on its way there", func() releaseInput {
			in := mainInput(map[commitPair]int{{Base: relA, Head: relB}: 0})
			in.Deploys["production"] = append([]model.Deploy{{ID: "d4", Environment: "production", Ref: relB, Status: model.DeployWaitingBuild, CreatedAt: relNow}}, in.Deploys["production"]...)
			return in
		}, releaseNext{Kind: relActNone}},
		{"no promotion of what a deploy on its way replaces", func() releaseInput {
			in := relInput(relCI("success"))
			in.Deploys["staging"] = append([]model.Deploy{{ID: "d4", Environment: "staging", Ref: relB, Status: model.DeployDeploying, CreatedAt: relNow}}, in.Deploys["staging"]...)
			return in
		}, releaseNext{Kind: relActNone}},
		{"no release while it builds", func() releaseInput {
			in := relInput(relCI(""))
			in.Deploys["production"] = []model.Deploy{relLive("d1", "production", relB, "1.2.0", time.Minute)}
			return in
		}, releaseNext{Kind: relActNone}},
		{"nothing unreleased", func() releaseInput {
			in := relInput(relCI("success"))
			in.Deploys["production"] = []model.Deploy{relLive("d1", "production", relB, "1.2.0", time.Minute)}
			in.Counts.Since = intp(0)
			return in
		}, releaseNext{Kind: relActNone}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := buildReleaseSummary(c.input()).NextAction; !reflect.DeepEqual(got, c.want) {
				t.Errorf("next_action = %+v, want %+v", got, c.want)
			}
		})
	}
}

// A project with builds and no environments has a row with none; one
// with neither has no row (releaseSummaryOf).
func TestReleaseSummaryCIOnly(t *testing.T) {
	in := releaseInput{Project: model.Project{ID: "p2", Name: "lib", DefaultBranch: "main"}, CI: relCI("success"), Now: relNow,
		Counts: releaseGit{Tag: "0.3.0", TagKnown: true, Since: intp(2)}}
	sum := buildReleaseSummary(in)
	if sum.Environments == nil || len(sum.Environments) != 0 {
		t.Errorf("environments = %#v, want an empty list", sum.Environments)
	}
	if sum.Build == nil || sum.Build.State != relBuildPassed || sum.Build.At == nil || !sum.Build.At.Equal(relNow.Add(-5*time.Minute)) {
		t.Errorf("build = %+v, want passed 5 minutes ago", sum.Build)
	}
	if sum.Unreleased == nil || sum.Unreleased.Tag != "0.3.0" || sum.Unreleased.Commits == nil || *sum.Unreleased.Commits != 2 {
		t.Errorf("unreleased = %+v, want 2 since 0.3.0", sum.Unreleased)
	}
	if sum.NextAction.Kind != relActRelease {
		t.Errorf("next_action = %+v, want release", sum.NextAction)
	}
	b, _ := json.Marshal(sum)
	if !strings.Contains(string(b), `"environments":[]`) {
		t.Errorf("JSON %s: want an empty environments list", b)
	}

	// Not counted yet: no release suggested, and commits is null.
	in.Counts = releaseGit{}
	sum = buildReleaseSummary(in)
	if sum.Unreleased == nil || sum.Unreleased.Commits != nil || sum.NextAction.Kind != relActNone {
		t.Errorf("uncounted: unreleased %+v, next %+v", sum.Unreleased, sum.NextAction)
	}
}

// An environment behind the one before it in the chain says by how much,
// once counted; before that, the one that went live later is ahead.
func TestReleaseSummaryBehind(t *testing.T) {
	sum := buildReleaseSummary(relInput(relCI("success")))
	if len(sum.Environments) != 2 || sum.Environments[0].Name != "staging" || sum.Environments[1].Name != "production" {
		t.Fatalf("environments = %+v, want staging then production", sum.Environments)
	}
	st := envNamedIn(t, sum, "staging")
	if st.State != relEnvUpToDate || st.Version != "1.2.0" || st.LiveSince == nil || !st.LiveSince.Equal(relNow.Add(-time.Hour)) {
		t.Errorf("staging = %+v, want 1.2.0 up to date, live an hour ago", st)
	}
	prod := envNamedIn(t, sum, "production")
	if prod.State != relEnvBehind || prod.From != "staging" || prod.Behind == nil || *prod.Behind != 3 || prod.Version != "1.1.0" {
		t.Errorf("production = %+v, want 3 behind staging", prod)
	}

	in := relInput(relCI("success"))
	in.Counts.Pairs = nil
	if prod := envNamedIn(t, buildReleaseSummary(in), "production"); prod.State != relEnvBehind || prod.Behind != nil {
		t.Errorf("uncounted production = %+v, want behind, by a count not known", prod)
	}
	in.Counts.Pairs = map[commitPair]int{{Base: relA, Head: relB}: 0}
	if prod := envNamedIn(t, buildReleaseSummary(in), "production"); prod.State != relEnvUpToDate {
		t.Errorf("production with nothing to promote = %+v, want up to date", prod)
	}

	// Nothing live on production yet: anything on staging is ahead.
	in = relInput(relCI("success"))
	delete(in.Deploys, "production")
	if prod := envNamedIn(t, buildReleaseSummary(in), "production"); prod.State != relEnvBehind || prod.Version != "" {
		t.Errorf("empty production = %+v, want behind", prod)
	}
}

// A deploy awaiting an approval shows on its environment, with whether the
// caller may approve it; it outweighs the environment being behind.
func TestReleaseSummaryAwaitingApproval(t *testing.T) {
	for _, may := range []bool{true, false} {
		in := relInput(relCI("success"))
		awaitOn(&in, "production", may)
		sum := buildReleaseSummary(in)
		prod := envNamedIn(t, sum, "production")
		if prod.State != relEnvAwaiting || prod.Deploy != "d9" || prod.DeployVersion != "1.2.0" || prod.CanApprove != may {
			t.Errorf("may %v: production = %+v", may, prod)
		}
		if want := map[bool]string{true: relActApprove, false: relActShip}[may]; sum.NextAction.Kind != want {
			// Not theirs to approve, and nothing else behind: what is
			// left is shipping the 4 unreleased commits.
			t.Errorf("may %v: next_action = %+v, want %s", may, sum.NextAction, want)
		}
	}
}

// The other states: a deploy running or queued, one waiting for its
// build, and the newest deploy having failed (but not when cancelled, or
// when a newer one went live).
func TestReleaseSummaryEnvStates(t *testing.T) {
	cases := []struct {
		name string
		add  []model.Deploy // to staging, newest first
		want string
	}{
		{"deploying", []model.Deploy{{ID: "x", Status: model.DeployTesting}}, relEnvDeploying},
		{"queued", []model.Deploy{{ID: "x", Status: model.DeployQueued}}, relEnvDeploying},
		{"waiting for its build", []model.Deploy{{ID: "x", Status: model.DeployWaitingBuild}}, relEnvWaitBuild},
		{"failed", []model.Deploy{{ID: "x", Status: model.DeployFailed}}, relEnvFailed},
		{"cancelled", []model.Deploy{{ID: "x", Status: model.DeployFailed, Cancelled: true}}, relEnvUpToDate},
	}
	for _, c := range cases {
		in := relInput(relCI("success"))
		in.Deploys["staging"] = append(c.add, in.Deploys["staging"]...)
		st := envNamedIn(t, buildReleaseSummary(in), "staging")
		if st.State != c.want || st.State != relEnvUpToDate && st.Deploy != "x" {
			t.Errorf("%s: staging = %+v, want %s", c.name, st, c.want)
		}
	}
	in := relInput(relCI("success"))
	in.Deploys["staging"] = append(in.Deploys["staging"], model.Deploy{ID: "old", Status: model.DeployFailed})
	if st := envNamedIn(t, buildReleaseSummary(in), "staging"); st.State != relEnvUpToDate {
		t.Errorf("a failure before the live deploy: staging = %+v, want up to date", st)
	}
}

// A running build's ETA goes by the median of the workflow's earlier
// successful runs; a failed one names the workflow that failed.
func TestReleaseSummaryBuild(t *testing.T) {
	st := relCI("")
	var history []gitops.Run
	for i, took := range []time.Duration{4, 6, 8} {
		start := relNow.Add(-time.Duration(i+1) * time.Hour)
		history = append(history, gitops.Run{ID: int64(10 + i), Workflow: "test", Status: "completed", Conclusion: "success",
			CreatedAt: start, StartedAt: start, UpdatedAt: start.Add(took * time.Minute)})
	}
	history = append(history, gitops.Run{ID: 20, Workflow: "lint", Status: "completed", Conclusion: "success",
		CreatedAt: relNow.Add(-time.Hour), StartedAt: relNow.Add(-time.Hour), UpdatedAt: relNow})
	b := summarizeBuild(*st, history, relNow)
	if b.State != relBuildRunning || b.At == nil || !b.At.Equal(relNow.Add(-10*time.Minute)) {
		t.Errorf("running build = %+v, want started 10 minutes ago", b)
	}
	// Started 10 minutes ago, typically 6: over time, so the ETA is now.
	if b.ETA == nil || !b.ETA.Equal(relNow) {
		t.Errorf("ETA = %v, want now", b.ETA)
	}
	st.Runs[0].StartedAt = relNow.Add(-2 * time.Minute)
	if b := summarizeBuild(*st, history, relNow); b.ETA == nil || !b.ETA.Equal(relNow.Add(4*time.Minute)) {
		t.Errorf("ETA = %v, want in 4 minutes", b.ETA)
	}
	if b := summarizeBuild(*st, nil, relNow); b.ETA != nil {
		t.Errorf("ETA with nothing to go by = %v, want none", b.ETA)
	}

	if b := summarizeBuild(*relCI("failure"), nil, relNow); b.State != relBuildFailed || b.FailedJob != "test" || b.URL == "" {
		t.Errorf("failed build = %+v", b)
	}
	if b := summarizeBuild(ci.Status{State: ci.Unknown}, nil, relNow); b.State != relBuildNone {
		t.Errorf("unknown build = %+v, want none", b)
	}
	if b := summarizeBuild(ci.Status{State: ci.Unknown, Error: "gh isn't logged in"}, nil, relNow); b.State != relBuildUnknown || b.Note != "gh isn't logged in" {
		t.Errorf("build gh can't read = %+v, want unknown, with gh's error", b)
	}
	limited := ci.Status{State: ci.Unknown, RateLimit: &gitops.RateLimitError{Kind: gitops.RateLimitPrimary, NoLogin: true}}
	if b := summarizeBuild(limited, nil, relNow); b.State != relBuildUnknown || !strings.Contains(b.Note, "logged in") {
		t.Errorf("build paused by a rate limit = %+v, want unknown, saying gh isn't logged in", b)
	}
}

// GET /api/releases lists the projects with environments (no CI here),
// leaves out those with neither, and those ?hide= names.
func TestListReleases(t *testing.T) {
	s, _, _ := boardServer(t) // "web" and "other": neither builds nor environments
	h := s.Routes()
	owner := loggedIn(t, h)
	org := testOwner(t, s).Org
	shop, err := raw(s).CreateProject(model.Project{Name: "shop", OrgID: org, DefaultBranch: "main",
		Environments: []model.Environment{{Name: "staging", DeployCommand: "true"}, {Name: "production", DeployCommand: "true"}}})
	if err != nil {
		t.Fatal(err)
	}
	list := func(path string) releasesAnswer {
		t.Helper()
		w := do(t, owner, http.MethodGet, path, "")
		if w.Code != http.StatusOK {
			t.Fatalf("GET %s: %d %s", path, w.Code, w.Body)
		}
		var out releasesAnswer
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	got := list("/api/releases")
	if len(got.Projects) != 1 || got.Projects[0].ProjectID != shop.ID {
		t.Fatalf("projects = %+v, want shop alone", got.Projects)
	}
	p := got.Projects[0]
	if p.Build != nil || len(p.Environments) != 2 || p.Environments[0].State != relEnvNone || p.NextAction.Kind != relActNone {
		t.Errorf("shop = %+v", p)
	}
	if got := list("/api/releases?hide=x," + shop.ID); len(got.Projects) != 0 {
		t.Errorf("hidden: projects = %+v, want none", got.Projects)
	}
}

// The git counts are made in the background: the first look has none,
// a later one has the commits since the last release tag and how far
// apart two live commits are.
func TestReleaseCountsInBackground(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	s, _, _ := boardServer(t)
	s.Git = gitops.New(s.Hub)
	repo := t.TempDir()
	git(t, repo, "init", "-q", "-b", "main")
	var commits []string
	for _, f := range []string{"a", "b", "c"} {
		if err := os.WriteFile(filepath.Join(repo, f), []byte(f), 0o644); err != nil {
			t.Fatal(err)
		}
		git(t, repo, "add", f)
		git(t, repo, "commit", "-q", "-m", "add "+f)
		commits = append(commits, git(t, repo, "rev-parse", "HEAD"))
	}
	git(t, repo, "tag", "-a", "1.0.0", "-m", "1.0.0", commits[0])
	p, err := raw(s).CreateProject(model.Project{Name: "shop", OrgID: testOwner(t, s).Org, Path: repo, DefaultBranch: "main"})
	if err != nil {
		t.Fatal(err)
	}
	pair := commitPair{Base: commits[0], Head: commits[2]}
	got := s.relCounts.get(s, p, countsAsk{SHA: commits[2], Pairs: []commitPair{pair}}, time.Now())
	deadline := time.Now().Add(10 * time.Second)
	for got.Since == nil || len(got.Pairs) == 0 {
		if time.Now().After(deadline) {
			t.Fatalf("counts = %+v, never counted", got)
		}
		time.Sleep(20 * time.Millisecond)
		got = s.relCounts.get(s, p, countsAsk{SHA: commits[2], Pairs: []commitPair{pair}}, time.Now())
	}
	if got.Tag != "1.0.0" || *got.Since != 2 || got.Pairs[pair] != 2 {
		t.Errorf("counts = %+v (since %d), want 2 commits since 1.0.0, and 2 apart", got, *got.Since)
	}

	// The release tag against what is live: a later commit has it (0 it
	// hasn't), whether the tag was counted already or not.
	has := commitPair{Base: commits[1], Head: commits[0]}
	for name, c := range map[string]*releaseCounts{"tag known": &s.relCounts, "all at once": {}} {
		deadline := time.Now().Add(10 * time.Second)
		for {
			got := c.get(s, p, countsAsk{SHA: commits[2], Live: []string{commits[1]}}, time.Now())
			if n, ok := got.Pairs[has]; ok {
				if n != 0 || got.TagCommit != commits[0] {
					t.Errorf("%s: counts = %+v, want the release in what is live", name, got)
				}
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("%s: counts = %+v, the tag never counted against what is live", name, got)
			}
			time.Sleep(20 * time.Millisecond)
		}
	}
}
