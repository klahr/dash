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

// A deploy started by hand (POST …/deploys: Deploy…, Deploy to…, Promote,
// Deploy again) follows the release trigger's rule for the release build,
// whatever the environment's source: a running build refuses it until they
// choose to wait (it then waits, and goes once the build passed) or, an
// admin, to deploy anyway; a failed build refuses it, with a link to the
// runs, until an admin chooses to deploy anyway. A build that passed, or
// none known, lets it go at once.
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
	post := func(body map[string]string) (int, map[string]any) {
		t.Helper()
		b, _ := json.Marshal(body)
		w := httptest.NewRecorder()
		s.mux().ServeHTTP(w, asOwner(t, s, httptest.NewRequest("POST", "/api/projects/"+p.ID+"/deploys", strings.NewReader(string(b)))))
		var out map[string]any
		_ = json.Unmarshal(w.Body.Bytes(), &out)
		return w.Code, out
	}
	deploy := func(env, commit, choice string) (int, map[string]any) {
		t.Helper()
		return post(map[string]string{"environment": env, "commit": commit, "build": choice})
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

	// Running: refused (nothing recorded) until they choose.
	build("1.0.0", sha("a"), ci.ReleaseBuilding)
	code, out := deploy("staging", sha("a"), "")
	refused("running", code, out, "1.0.0", TagBuilding)
	if !strings.Contains(out["error"].(string), "still running") || count() != 0 {
		t.Fatalf("running: %v, %d deploys", out, count())
	}

	// Wait: recorded waiting, named by its tag (the commit's, found by its
	// build), and it waits though staging itself doesn't wait for builds.
	code, out = deploy("staging", sha("a"), BuildWait)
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
	if code, out := deploy("qa", sha("a"), ""); code != http.StatusCreated || out["status"] != string(model.DeployQueued) {
		t.Fatalf("passed build: %d %v", code, out)
	}

	// Running, anyway: queued at once.
	build("1.1.0", sha("b"), ci.ReleaseBuilding)
	if code, out := deploy("qa", sha("b"), BuildAnyway); code != http.StatusCreated || out["status"] != string(model.DeployQueued) {
		t.Fatalf("running, anyway: %d %v", code, out)
	}

	// Failed: refused, with which workflow failed and the link to its run;
	// waiting is no answer to a failed build. Anyway deploys it.
	build("1.2.0", sha("c"), ci.ReleaseFailed)
	n := count()
	for _, choice := range []string{BuildAsk, BuildWait} {
		code, out := deploy("staging", sha("c"), choice)
		refused("failed, "+choice, code, out, "1.2.0", TagFailed)
		if !strings.Contains(out["error"].(string), "release build of 1.2.0 failed (Release)") {
			t.Fatalf("failed: %v", out)
		}
	}
	if count() != n {
		t.Fatal("a refused deploy was recorded")
	}
	// Deploy anyway is an admin's override: a member may deploy to staging,
	// but not a release whose build failed.
	member := joinAs(t, s, s.Routes(), "mia", store.RoleMember)
	if w := do(t, member, "POST", "/api/projects/"+p.ID+"/deploys", `{"environment":"staging","commit":"`+sha("c")+`","build":"anyway"}`); w.Code != http.StatusForbidden ||
		!strings.Contains(w.Body.String(), "only an admin (or owner) of the org may deploy it anyway") {
		t.Fatalf("a member's anyway: %d %s", w.Code, w.Body)
	}
	if count() != n {
		t.Fatal("a member's refused deploy was recorded")
	}
	if code, out := deploy("staging", sha("c"), BuildAnyway); code != http.StatusCreated || out["status"] != string(model.DeployQueued) || out["tag"] != "1.2.0" {
		t.Fatalf("failed, anyway: %d %v", code, out)
	}

	// A waiting deploy whose build then fails doesn't deploy, and says why.
	build("1.3.0", sha("d"), ci.ReleaseBuilding)
	code, out = deploy("staging", sha("d"), BuildWait)
	if code != http.StatusCreated {
		t.Fatalf("wait 1.3.0: %d %v", code, out)
	}
	build("1.3.0", sha("d"), ci.ReleaseFailed)
	s.releaseBuildEnded(p.ID, "1.3.0")
	if d := get(out["id"]); d.Status != model.DeployFailed || !strings.Contains(d.Error, "release build of 1.3.0 failed") {
		t.Fatalf("waited, then failed: %+v", d)
	}

	// Promote follows the same rule: what is live on staging is a release
	// whose build failed.
	liveDeploy(t, s, p, "staging", sha("c"), time.Now())
	code, out = post(map[string]string{"environment": "qa", "promote_from": "staging"})
	refused("promote", code, out, "1.2.0", TagFailed)
	if code, out := post(map[string]string{"environment": "qa", "promote_from": "staging", "build": BuildAnyway}); code != http.StatusCreated || out["promote"] != true {
		t.Fatalf("promote anyway: %d %v", code, out)
	}

	// No build known (an untagged commit): no question.
	if code, out := deploy("staging", sha("e"), ""); code != http.StatusCreated {
		t.Fatalf("no build: %d %v", code, out)
	}
	// An unknown choice is refused.
	if code, _ := deploy("staging", sha("e"), "later"); code != http.StatusBadRequest {
		t.Fatalf("bad choice: %d", code)
	}
}

// A promotion that waited for its release build keeps what it promotes
// (the commit and artifact live on the environment before) once the build
// passed.
func TestManualPromoteWaitsForBuild(t *testing.T) {
	s, _, p := boardServer(t)
	holdDeploys(s)
	s.CI = &ci.Watcher{Store: raw(s)}
	p = withEnvs(t, s, p,
		model.Environment{Name: "staging", DeployCommand: "true"},
		model.Environment{Name: "qa", DeployCommand: "true"})
	commit := strings.Repeat("a", 40)
	live := liveDeploy(t, s, p, "staging", commit, time.Now())
	if _, err := raw(s).UpdateDeploy(live.ID, func(x *model.Deploy) error { x.Artifact = "img:1.0.0"; return nil }); err != nil {
		t.Fatal(err)
	}
	put := func(state string) {
		t.Helper()
		if err := raw(s).PutReleaseBuild(model.ReleaseBuild{ProjectID: p.ID, Tag: "1.0.0", SHA: commit, State: state, Pushed: time.Now()}); err != nil {
			t.Fatal(err)
		}
	}
	put(ci.ReleaseBuilding)
	w := httptest.NewRecorder()
	s.mux().ServeHTTP(w, asOwner(t, s, httptest.NewRequest("POST", "/api/projects/"+p.ID+"/deploys",
		strings.NewReader(`{"environment":"qa","promote_from":"staging","build":"wait"}`))))
	var d model.Deploy
	if err := json.Unmarshal(w.Body.Bytes(), &d); err != nil || w.Code != http.StatusCreated || d.Status != model.DeployWaitingBuild {
		t.Fatalf("promote, wait: %d %s", w.Code, w.Body)
	}
	put(ci.ReleasePublished)
	s.checkWaits(time.Now(), "", nil)
	got, err := raw(s).GetDeploy(d.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != model.DeployQueued || !got.Promote || got.Artifact != "img:1.0.0" || got.Ref != commit || got.PromotedEnv != "staging" || got.Tag != "1.0.0" {
		t.Fatalf("promotion once passed: %+v", got)
	}
}
