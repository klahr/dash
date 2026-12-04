package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/klahr/dash/internal/ci"
	"github.com/klahr/dash/internal/model"
	"github.com/klahr/dash/internal/store"
)

// A deploy started by hand (POST …/deploys, the deploy tool) follows the
// release trigger's rule for the release build, whatever the
// environment's source: a running build makes it wait (it goes once the
// build passed); a failed build refuses it, with a link to the runs. An
// admin may deploy either anyway, at once. A build that passed, or none
// known, lets it go at once. The removed field "build" is refused.
func TestManualDeployReleaseBuild(t *testing.T) {
	s, _, p := boardServer(t)
	holdDeploys(s)
	s.CI = &ci.Watcher{Store: raw(s)}
	p = withEnvs(t, s, p,
		model.Environment{Name: "staging", DeployCommand: "true"},
		model.Environment{Name: "qa", DeployCommand: "true"})
	sha := func(c string) string { return strings.Repeat(c, 40) }
	runURL := "https://github.com/o/r/actions/runs/9"
	build := func(tag, commit, state string) {
		t.Helper()
		run := model.CIRun{ID: 9, Workflow: "Release", Status: "completed", Conclusion: "success", SHA: commit, Branch: tag, URL: runURL}
		switch state {
		case ci.ReleaseBuilding:
			run.Status, run.Conclusion = "in_progress", ""
		case ci.ReleaseFailed:
			run.Conclusion = "failure"
		}
		if err := raw(s).PutReleaseBuild(model.ReleaseBuild{ProjectID: p.ID, Tag: tag, SHA: commit, State: state, Runs: []model.CIRun{run}, Pushed: time.Now()}); err != nil {
			t.Fatal(err)
		}
	}
	post := func(body map[string]any) (int, map[string]any) {
		t.Helper()
		b, _ := json.Marshal(body)
		w := httptest.NewRecorder()
		s.mux().ServeHTTP(w, asOwner(t, s, httptest.NewRequest("POST", "/api/projects/"+p.ID+"/deploys", strings.NewReader(string(b)))))
		var out map[string]any
		_ = json.Unmarshal(w.Body.Bytes(), &out)
		return w.Code, out
	}
	deploy := func(env, commit string, anyway bool) (int, map[string]any) {
		t.Helper()
		body := map[string]any{"environment": env, "commit": commit}
		if anyway {
			body["anyway"] = true
		}
		return post(body)
	}
	get := func(id any) model.Deploy {
		t.Helper()
		d, err := raw(s).GetDeploy(id.(string))
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	refused := func(what string, code int, out map[string]any, tag, state string) {
		t.Helper()
		b, _ := out["build"].(map[string]any)
		if code != http.StatusConflict || out["code"] != "release_build" || out["tag"] != tag || b["state"] != state || b["url"] != runURL {
			t.Fatalf("%s: %d %v", what, code, out)
		}
	}
	count := func() int { return len(raw(s).ListDeploys(p.ID, "")) }

	// The removed field "build" is refused, saying what to send instead.
	build("1.0.0", sha("a"), ci.ReleaseBuilding)
	code, out := post(map[string]any{"environment": "staging", "commit": sha("a"), "build": "wait"})
	if code != http.StatusBadRequest || !strings.Contains(out["error"].(string), `"build" was removed`) || count() != 0 {
		t.Fatalf("build: %d %v", code, out)
	}

	// Running: recorded waiting, named by its tag (the commit's, found by
	// its build).
	code, out = deploy("staging", sha("a"), false)
	if code != http.StatusCreated || out["status"] != string(model.DeployWaitingBuild) || out["tag"] != "1.0.0" || out["trigger"] != model.DeployByUser {
		t.Fatalf("wait: %d %v", code, out)
	}
	waiting := out["id"]
	s.checkWaits(time.Now(), "", nil)
	if d := get(waiting); d.Status != model.DeployWaitingBuild {
		t.Fatalf("still building: %+v", d)
	}
	// It passed: it goes on, as a release trigger's does.
	build("1.0.0", sha("a"), ci.ReleasePublished)
	s.checkWaits(time.Now(), "", nil)
	if d := get(waiting); d.Status != model.DeployQueued || d.Error != "" || d.Trigger != model.DeployByUser {
		t.Fatalf("passed: %+v", d)
	}

	// Passed: no question.
	if code, out := deploy("qa", sha("a"), false); code != http.StatusCreated || out["status"] != string(model.DeployQueued) {
		t.Fatalf("passed build: %d %v", code, out)
	}

	// Running, anyway: an admin's override, so a member is refused (though
	// a member may deploy to qa), and the owner's is queued at once.
	build("1.1.0", sha("b"), ci.ReleaseBuilding)
	member := joinAs(t, s, s.Routes(), "mia", store.RoleMember)
	n := count()
	if w := do(t, member, "POST", "/api/projects/"+p.ID+"/deploys", `{"environment":"qa","commit":"`+sha("b")+`","anyway":true}`); w.Code != http.StatusForbidden ||
		!strings.Contains(w.Body.String(), "may deploy it anyway") {
		t.Fatalf("a member's anyway while it runs: %d %s", w.Code, w.Body)
	}
	if count() != n {
		t.Fatal("a member's refused deploy was recorded")
	}
	if code, out := deploy("qa", sha("b"), true); code != http.StatusCreated || out["status"] != string(model.DeployQueued) {
		t.Fatalf("running, anyway: %d %v", code, out)
	}
	// The Deploys page offers "Deploy anyway" to the owner, not the member.
	anywayOffered := func(h http.Handler) map[string]bool {
		t.Helper()
		var envs []envStatus
		if err := json.Unmarshal(do(t, h, "GET", "/api/projects/"+p.ID+"/environments", "").Body.Bytes(), &envs); err != nil {
			t.Fatal(err)
		}
		out := map[string]bool{}
		for _, e := range envs {
			out[e.Name] = e.Policy.CanDeployAnyway
		}
		return out
	}
	if got := anywayOffered(asOwnerHandler(t, s)); !got["staging"] || !got["qa"] {
		t.Errorf("the owner's can_deploy_anyway: %v", got)
	}
	if got := anywayOffered(member); got["staging"] || got["qa"] {
		t.Errorf("the member's can_deploy_anyway: %v", got)
	}

	// Failed: refused, with which workflow failed and the link to its run.
	// Anyway deploys it.
	build("1.2.0", sha("c"), ci.ReleaseFailed)
	n = count()
	code, out = deploy("staging", sha("c"), false)
	refused("failed", code, out, "1.2.0", TagFailed)
	if !strings.Contains(out["error"].(string), "release build of 1.2.0 failed (Release)") {
		t.Fatalf("failed: %v", out)
	}
	if count() != n {
		t.Fatal("a refused deploy was recorded")
	}
	// Deploy anyway is an admin's override: a member may deploy to staging,
	// but not a release whose build failed.
	if w := do(t, member, "POST", "/api/projects/"+p.ID+"/deploys", `{"environment":"staging","commit":"`+sha("c")+`","anyway":true}`); w.Code != http.StatusForbidden ||
		!strings.Contains(w.Body.String(), "only an admin (or owner) of the org may deploy it anyway") {
		t.Fatalf("a member's anyway: %d %s", w.Code, w.Body)
	}
	if count() != n {
		t.Fatal("a member's refused deploy was recorded")
	}
	if code, out := deploy("staging", sha("c"), true); code != http.StatusCreated || out["status"] != string(model.DeployQueued) || out["tag"] != "1.2.0" {
		t.Fatalf("failed, anyway: %d %v", code, out)
	}

	// A waiting deploy whose build then fails doesn't deploy, and says why.
	build("1.3.0", sha("d"), ci.ReleaseBuilding)
	code, out = deploy("staging", sha("d"), false)
	if code != http.StatusCreated {
		t.Fatalf("wait 1.3.0: %d %v", code, out)
	}
	build("1.3.0", sha("d"), ci.ReleaseFailed)
	s.releaseBuildEnded(p.ID, "1.3.0")
	if d := get(out["id"]); d.Status != model.DeployFailed || !strings.Contains(d.Error, "release build of 1.3.0 failed") {
		t.Fatalf("waited, then failed: %+v", d)
	}

	// No build known (an untagged commit): no wait.
	if code, out := deploy("staging", sha("e"), false); code != http.StatusCreated || out["status"] != string(model.DeployQueued) {
		t.Fatalf("no build: %d %v", code, out)
	}
	// An unknown field is refused.
	if code, _ := post(map[string]any{"environment": "staging", "commit": sha("e"), "wait": true}); code != http.StatusBadRequest {
		t.Fatalf("unknown field: %d", code)
	}
}

// A promotion doesn't wait for a release build: what it deploys (the
// commit and artifact live on the environment it promotes from) was
// checked on its way into the chain.
func TestPromoteSkipsBuildWait(t *testing.T) {
	s, _, p := boardServer(t)
	holdDeploys(s)
	s.CI = &ci.Watcher{Store: raw(s)}
	p = withEnvs(t, s, p,
		model.Environment{Name: "staging", DeployCommand: "true"},
		model.Environment{Name: "qa", DeployCommand: "true", Source: model.SourcePromote, PromoteFrom: "staging"})
	commit := strings.Repeat("a", 40)
	live := liveDeploy(t, s, p, "staging", commit, time.Now())
	if _, err := raw(s).UpdateDeploy(live.ID, func(x *model.Deploy) error { x.Artifact, x.Tag = "img:1.0.0", "1.0.0"; return nil }); err != nil {
		t.Fatal(err)
	}
	if err := raw(s).PutReleaseBuild(model.ReleaseBuild{ProjectID: p.ID, Tag: "1.0.0", SHA: commit, State: ci.ReleaseFailed, Pushed: time.Now()}); err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	s.mux().ServeHTTP(w, asOwner(t, s, httptest.NewRequest("POST", "/api/projects/"+p.ID+"/deploys",
		strings.NewReader(`{"environment":"qa"}`))))
	var d model.Deploy
	if err := json.Unmarshal(w.Body.Bytes(), &d); err != nil || w.Code != http.StatusCreated {
		t.Fatalf("promote: %d %s", w.Code, w.Body)
	}
	if d.Status != model.DeployQueued || !d.Promote || d.Artifact != "img:1.0.0" || d.Ref != commit || d.PromotedEnv != "staging" || d.Tag != "1.0.0" {
		t.Fatalf("the promotion: %+v", d)
	}
}
