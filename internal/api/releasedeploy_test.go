package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/klahr/dash/internal/model"
	"github.com/klahr/dash/internal/store"
)

// tagged reads POST /tags's answer, wanting code.
func tagged(t *testing.T, w *httptest.ResponseRecorder, code int) taggedRelease {
	t.Helper()
	var out taggedRelease
	if w.Code != code || json.Unmarshal(w.Body.Bytes(), &out) != nil {
		t.Fatalf("tag: %d, want %d: %s", w.Code, code, w.Body)
	}
	return out
}

// POST /tags only tags: the removed field "deploy" is refused before
// anything is tagged; a tag deploys where an environment with source
// releases deploys each release on its own (recorded waiting for its
// build), and nowhere else.
func TestTagOnlyTags(t *testing.T) {
	parallel(t)
	rr := newReleaseRepo(t, "X.Y.Z")
	holdDeploys(rr.s)
	rr.p = withEnvs(t, rr.s, rr.p,
		model.Environment{Name: "staging", DeployCommand: "true"},
		model.Environment{Name: "production", DeployCommand: "true", Source: model.SourceReleases, AutoDeploy: true})
	rgit(t, rr.repo, "tag", "1.0.0")
	rgit(t, rr.repo, "push", "-q", "origin", "1.0.0")
	sha := rr.commit(t, "Add login", "", true)

	w := rr.call(t, "POST", "/tags", `{"bump":"patch","deploy":"staging"}`)
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), `\"deploy\" was removed`) {
		t.Fatalf("tag and deploy: %d %s", w.Code, w.Body)
	}
	if tags := rgit(t, rr.repo, "ls-remote", "--tags", "origin"); strings.Contains(tags, "1.0.1") {
		t.Fatalf("tagged anyway: %s", tags)
	}

	w = rr.call(t, "POST", "/tags", `{"bump":"patch"}`)
	out := tagged(t, w, http.StatusCreated)
	if out.Tag != "1.0.1" || out.SHA != sha || len(out.Deploys) != 1 {
		t.Fatalf("tag: %s", w.Body)
	}
	if d := out.Deploys[0]; d.Environment != "production" || d.Trigger != model.DeployByRelease || d.Tag != "1.0.1" || d.Status != model.DeployWaitingBuild {
		t.Errorf("production's deploy: %+v", d)
	}
	if got := rgit(t, rr.origin, "rev-parse", "1.0.1^{commit}"); got != sha {
		t.Errorf("origin's 1.0.1 is %s", got)
	}
	if n := len(raw(rr.s).ListDeploys(rr.p.ID, "staging")); n != 0 {
		t.Errorf("staging deploys: %d", n)
	}
}

// Only owners and admins tag; a member is told why.
func TestTagPermissions(t *testing.T) {
	parallel(t)
	rr := newReleaseRepo(t, "X.Y.Z")
	rr.commit(t, "Add login", "", true)
	owner := testOwner(t, rr.s)
	member(t, rr.s, owner.Org, "m", store.RoleMember)
	member(t, rr.s, owner.Org, "a", store.RoleAdmin)
	m := loginAs(t, rr.h, "m", "long-enough-m")
	a := loginAs(t, rr.h, "a", "long-enough-a")
	path := "/api/projects/" + rr.p.ID + "/tags"
	if w := send(m, "POST", path, `{"bump":"patch"}`); w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "owners and admins") {
		t.Errorf("member: %d %s", w.Code, w.Body)
	}
	var info releaseInfo
	if w := send(m, "GET", "/api/projects/"+rr.p.ID+"/release", ""); json.Unmarshal(w.Body.Bytes(), &info) != nil || info.CanTag || info.CantTag == "" {
		t.Errorf("member's info: %d %s", w.Code, w.Body)
	}
	if tags := rgit(t, rr.repo, "ls-remote", "--tags", "origin"); tags != "" {
		t.Fatalf("a member tagged: %s", tags)
	}
	if out := tagged(t, send(a, "POST", path, `{"bump":"patch"}`), http.StatusCreated); out.Tag != "0.1.0" {
		t.Errorf("admin: %+v", out)
	}
}

// One deploy endpoint, whose candidates are the environment's source:
// source main takes commits on the default branch (not one origin hasn't),
// source releases release tags (pre-releases only where included), source
// promote what is live on the environment it promotes from, and nothing
// else. GET …/environments/{env}/candidates lists them; History's commit
// lookup (GET …/deploys/tags?commit=) is gone.
func TestDeployCandidatesBySource(t *testing.T) {
	parallel(t)
	rr := newReleaseRepo(t, "X.Y.Z")
	holdDeploys(rr.s)
	rr.p = withEnvs(t, rr.s, rr.p,
		model.Environment{Name: "staging", DeployCommand: "true"},
		model.Environment{Name: "production", DeployCommand: "true", Source: model.SourceReleases},
		model.Environment{Name: "beta", DeployCommand: "true", Source: model.SourceReleases, IncludePrereleases: true},
		model.Environment{Name: "qa", DeployCommand: "true", Source: model.SourcePromote, PromoteFrom: "staging"})
	final := rr.commit(t, "One", "", true)
	rgit(t, rr.repo, "tag", "1.0.0")
	pre := rr.commit(t, "Two", "", true)
	rgit(t, rr.repo, "tag", "1.1.0-rc.1")
	rgit(t, rr.repo, "push", "-q", "origin", "1.0.0", "1.1.0-rc.1")
	local := rr.commit(t, "Not pushed", "", false)

	deploy := func(body string) (int, model.Deploy, string) {
		t.Helper()
		w := rr.call(t, "POST", "/deploys", body)
		var d model.Deploy
		_ = json.Unmarshal(w.Body.Bytes(), &d)
		return w.Code, d, w.Body.String()
	}
	// Source main: a commit on main, pinned and named by its tag.
	if code, d, body := deploy(`{"environment":"staging","commit":"` + final[:10] + `"}`); code != http.StatusCreated || d.Ref != final || d.Tag != "1.0.0" {
		t.Fatalf("staging, a commit on main: %d %s", code, body)
	}
	if code, _, body := deploy(`{"environment":"staging","commit":"` + local + `"}`); code != http.StatusConflict || !strings.Contains(body, "origin/main doesn't have") {
		t.Fatalf("staging, a commit not on main: %d %s", code, body)
	}
	// A commit neither the clone nor origin has isn't let through unchecked.
	unknown := strings.Repeat("ab", 20)
	if code, _, body := deploy(`{"environment":"staging","commit":"` + unknown + `"}`); code != http.StatusConflict || !strings.Contains(body, "nor origin has") {
		t.Fatalf("staging, an unknown commit: %d %s", code, body)
	}
	// One origin has but the clone hasn't fetched yet: fetched, then deployed.
	other := filepath.Join(t.TempDir(), "other")
	rgit(t, filepath.Dir(other), "clone", "-q", "-b", "main", rr.origin, other)
	rgit(t, other, "commit", "-q", "--allow-empty", "-m", "Pushed elsewhere")
	rgit(t, other, "push", "-q", "origin", "main")
	elsewhere := rgit(t, other, "rev-parse", "HEAD")
	if code, d, body := deploy(`{"environment":"staging","commit":"` + elsewhere + `"}`); code != http.StatusCreated || d.Ref != elsewhere {
		t.Fatalf("staging, a commit origin has and the clone hadn't fetched: %d %s", code, body)
	}
	// Source releases: a commit Dash can't look up is refused, saying so.
	if code, _, body := deploy(`{"environment":"production","commit":"` + unknown + `"}`); code != http.StatusConflict || !strings.Contains(body, "couldn't tell whether") {
		t.Fatalf("production, an unknown commit: %d %s", code, body)
	}
	// Source releases: a final release only, unless pre-releases are included.
	if code, d, body := deploy(`{"environment":"production","commit":"1.0.0"}`); code != http.StatusCreated || d.Tag != "1.0.0" {
		t.Fatalf("production, a final release: %d %s", code, body)
	}
	if code, _, body := deploy(`{"environment":"production","commit":"` + pre + `"}`); code != http.StatusConflict || !strings.Contains(body, "final releases only") {
		t.Fatalf("production, a pre-release: %d %s", code, body)
	}
	if code, d, body := deploy(`{"environment":"beta","commit":"` + pre + `"}`); code != http.StatusCreated || d.Tag != "1.1.0-rc.1" {
		t.Fatalf("beta, a pre-release: %d %s", code, body)
	}
	if code, _, body := deploy(`{"environment":"production"}`); code != http.StatusConflict || !strings.Contains(body, "only deploys release tags") {
		t.Fatalf("production, the tip: %d %s", code, body)
	}
	// Source promote: what is live on staging, nothing else.
	if code, _, body := deploy(`{"environment":"qa"}`); code != http.StatusConflict || !strings.Contains(body, "nothing is live there") {
		t.Fatalf("qa, nothing live on staging: %d %s", code, body)
	}
	liveDeploy(t, rr.s, rr.p, "staging", final, time.Now())
	if code, _, body := deploy(`{"environment":"qa","commit":"` + pre + `"}`); code != http.StatusConflict || !strings.Contains(body, "only what is live on staging") {
		t.Fatalf("qa, another commit: %d %s", code, body)
	}
	if code, _, body := deploy(`{"environment":"qa","promote_from":"production"}`); code != http.StatusBadRequest || !strings.Contains(body, "promotes from staging only") {
		t.Fatalf("qa from production: %d %s", code, body)
	}
	if code, _, body := deploy(`{"environment":"staging","promote_from":"qa"}`); code != http.StatusBadRequest || !strings.Contains(body, "doesn't promote") {
		t.Fatalf("promote to staging: %d %s", code, body)
	}
	if code, d, body := deploy(`{"environment":"qa"}`); code != http.StatusCreated || !d.Promote || d.Ref != final || d.PromotedEnv != "staging" {
		t.Fatalf("qa, promoted: %d %s", code, body)
	}

	candidates := func(env string) envCandidates {
		t.Helper()
		w := rr.call(t, "GET", "/environments/"+env+"/candidates", "")
		var out envCandidates
		if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &out) != nil {
			t.Fatalf("%s's candidates: %d %s", env, w.Code, w.Body)
		}
		return out
	}
	list := func(c envCandidates) string {
		var out []string
		for _, x := range c.Candidates {
			out = append(out, x.Commit[:7]+":"+x.Tag)
		}
		return strings.Join(out, ",")
	}
	if c := candidates("staging"); c.Source != model.SourceMain || !strings.HasPrefix(list(c), elsewhere[:7]+":,"+pre[:7]+":1.1.0-rc.1,"+final[:7]+":1.0.0,") || c.Live != final {
		t.Errorf("staging: %+v", c)
	}
	if c := candidates("production"); list(c) != final[:7]+":1.0.0" {
		t.Errorf("production: %s", list(c))
	}
	if c := candidates("beta"); list(c) != pre[:7]+":1.1.0-rc.1,"+final[:7]+":1.0.0" || !c.Candidates[0].Prerelease {
		t.Errorf("beta: %+v", c)
	}
	if c := candidates("qa"); list(c) != final[:7]+":1.0.0" && list(c) != final[:7]+":" || c.Candidates[0].Promote == nil || c.PromoteFrom != "staging" {
		t.Errorf("qa: %+v", c)
	}
	if w := rr.call(t, "GET", "/environments/nowhere/candidates", ""); w.Code != http.StatusNotFound {
		t.Errorf("an unknown environment: %d", w.Code)
	}
	if w := rr.call(t, "GET", "/deploys/tags?commit="+final, ""); w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "was removed") {
		t.Errorf("History's commit lookup: %d %s", w.Code, w.Body)
	}
}

// The chain of environments: production promotes from staging, so
// production's picker offers what is live on staging when it is ahead,
// and staging (first in the chain) has nothing to promote from.
func TestPromoteChain(t *testing.T) {
	parallel(t)
	rr := newReleaseRepo(t, "X.Y.Z")
	holdDeploys(rr.s)
	rr.p = withEnvs(t, rr.s, rr.p,
		model.Environment{Name: "staging", DeployCommand: "true"},
		model.Environment{Name: "production", DeployCommand: "true", Source: model.SourcePromote, PromoteFrom: "staging"})
	sha1 := rr.commit(t, "One", "", true)
	sha2 := rr.commit(t, "Two", "", true)
	envs := func() map[string]envStatus {
		t.Helper()
		w := rr.call(t, "GET", "/environments", "")
		var list []envStatus
		if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &list) != nil {
			t.Fatalf("environments: %d %s", w.Code, w.Body)
		}
		out := map[string]envStatus{}
		for _, e := range list {
			out[e.Name] = e
		}
		return out
	}
	now := time.Now()

	// Nothing live anywhere: nothing to promote.
	if e := envs(); e["staging"].Policy.PromoteFrom != "" || e["production"].Policy.PromoteFrom != "staging" || e["production"].Policy.Promote != nil {
		t.Fatalf("empty chain: %+v", e)
	}
	// Live on staging only: production may promote it.
	liveDeploy(t, rr.s, rr.p, "staging", sha1, now.Add(-time.Hour))
	if p := envs()["production"].Policy.Promote; p == nil || p.From != "staging" || p.Deploy.Commit != sha1 {
		t.Fatalf("staging only: %+v", p)
	}
	// The same on both: nothing to promote.
	liveDeploy(t, rr.s, rr.p, "production", sha1, now.Add(-30*time.Minute))
	if p := envs()["production"].Policy.Promote; p != nil {
		t.Fatalf("same commit: %+v", p)
	}
	// Staging ahead: production is offered it.
	liveDeploy(t, rr.s, rr.p, "staging", sha2, now.Add(-10*time.Minute))
	e := envs()
	if p := e["production"].Policy.Promote; p == nil || p.Deploy.Commit != sha2 {
		t.Fatalf("staging ahead: %+v", p)
	}
	if e["staging"].Policy.Promote != nil {
		t.Errorf("staging offered a promotion: %+v", e["staging"].Policy.Promote)
	}
	// Production ahead (a direct release): staging's older commit isn't offered.
	liveDeploy(t, rr.s, rr.p, "staging", sha1, now.Add(-5*time.Minute))
	liveDeploy(t, rr.s, rr.p, "production", sha2, now.Add(-time.Minute))
	if p := envs()["production"].Policy.Promote; p != nil {
		t.Errorf("production ahead: %+v", p)
	}
}

// The promote chain is the environments' sources, not their order: dev,
// listed first, is in no chain.
func TestPromoteSource(t *testing.T) {
	envs := []model.Environment{{Name: "dev"}, {Name: "production", Source: model.SourcePromote, PromoteFrom: "staging"}, {Name: "staging"},
		{Name: "loose", PromoteFrom: "staging"}} // not its source: no chain
	for i, want := range []string{"", "staging", "", ""} {
		if got := promoteSource(envs, i); got != want {
			t.Errorf("promoteSource(%s) = %q, want %q", envs[i].Name, got, want)
		}
	}
	for i, want := range []string{"", "", "production", ""} {
		if got := promoteTarget(envs, i); got != want {
			t.Errorf("promoteTarget(%s) = %q, want %q", envs[i].Name, got, want)
		}
	}
}
