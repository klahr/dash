package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/klahr/dash/internal/ci"
	"github.com/klahr/dash/internal/deploy"
	"github.com/klahr/dash/internal/mcptools"
	"github.com/klahr/dash/internal/model"
)

// holdDeploys keeps s's deploy queue from running anything: the tests look
// at what is queued, not at deploys running.
func holdDeploys(s *Server) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	e := s.deployer()
	e.mu.Lock()
	e.ctx = ctx
	e.mu.Unlock()
}

// withEnvs gives p the environments envs, as stored (cleaned).
func withEnvs(t *testing.T, s *Server, p model.Project, envs ...model.Environment) model.Project {
	t.Helper()
	clean, err := model.CleanEnvironments(envs)
	if err != nil {
		t.Fatal(err)
	}
	p, err = raw(s).UpdateProject(p.ID, func(x *model.Project) error { x.Environments = clean; return nil })
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// merged marks task id merged at sha (through queued: a draft can't be).
func merged(t *testing.T, s *Server, id, sha string) model.Todo {
	t.Helper()
	if _, err := raw(s).UpdateTodo(id, func(x *model.Todo) error { x.Status = model.StatusQueued; return nil }); err != nil {
		t.Fatal(err)
	}
	td, err := raw(s).UpdateTodo(id, func(x *model.Todo) error { x.Status, x.MergedCommit = model.StatusMerged, sha; return nil })
	if err != nil {
		t.Fatal(err)
	}
	return td
}

// liveDeploy records a deploy of commit to env that went live at at,
// shipping tasks; prev is the deploy it replaced (superseded now), if any.
func liveDeploy(t *testing.T, s *Server, p model.Project, env, commit string, at time.Time, tasks ...string) model.Deploy {
	t.Helper()
	for _, d := range raw(s).ListDeploys(p.ID, env) {
		if d.Status == model.DeployLive {
			_, _ = raw(s).UpdateDeploy(d.ID, func(x *model.Deploy) error { x.SetStatus(model.DeploySuperseded, at); return nil })
		}
	}
	// Deploys list newest first by when they were made, ties by random ID:
	// on a coarse clock (Windows) two made in a row could swap. Wait for the
	// clock to pass the newest, so this one is newer than all before it.
	if ds := raw(s).ListDeploys(p.ID, env); len(ds) > 0 {
		for !time.Now().After(ds[0].CreatedAt) {
			time.Sleep(time.Millisecond)
		}
	}
	d, err := raw(s).CreateDeploy(model.Deploy{ProjectID: p.ID, Environment: env, Ref: commit, Trigger: model.DeployByUser})
	if err != nil {
		t.Fatal(err)
	}
	d, err = raw(s).UpdateDeploy(d.ID, func(x *model.Deploy) error {
		x.Commit = commit
		for _, id := range tasks {
			x.Shipped = append(x.Shipped, model.DeployShipped{Kind: model.LinkTask, ID: id, Title: "task " + id})
		}
		x.SetStatus(model.DeployDeploying, at.Add(-time.Minute))
		x.SetStatus(model.DeployLive, at)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return d
}

// Claude's deploy tools: it may deploy, roll back and promote only where
// "Who may deploy" is member, whatever its user's role (here the org's
// owner), its deploys wait for approvals like anyone's, and it can never
// approve one, through any tool or route.
func TestDeployToolsAgentRules(t *testing.T) {
	s, _, p := boardServer(t)
	holdDeploys(s)
	h := s.Routes()
	p = withEnvs(t, s, p,
		model.Environment{Name: "staging", DeployCommand: "true"},                                                                               // members deploy, no approval
		model.Environment{Name: "production", DeployCommand: "true", Source: model.SourcePromote, PromoteFrom: "staging"},                       // admins deploy and approve
		model.Environment{Name: "qa", DeployCommand: "true", Source: model.SourcePromote, PromoteFrom: "staging", ApproveRole: model.RoleAdmin}) // members deploy, an admin approves
	token, release := s.Board.Register(chatCaller(t, s), p.ID, nil)
	defer release()
	call := func(tool, args string) (string, bool) { return toolCall(h, token, tool, args) }
	const sha = "0123456789abcdef0123456789abcdef01234567"

	// The tools are there; nothing to approve with.
	var list struct {
		Result struct{ Tools []struct{ Name string } }
	}
	_ = json.Unmarshal(rpc(h, token, "tools/list", "{}").Body.Bytes(), &list)
	var names []string
	for _, tl := range list.Result.Tools {
		names = append(names, tl.Name)
	}
	for _, want := range []string{"list_deploys", "deploy", "rollback", "promote"} {
		if !slices.Contains(names, want) {
			t.Errorf("no %s tool in %v", want, names)
		}
	}
	for _, n := range names {
		if strings.Contains(n, "approve") && strings.Contains(n, "deploy") {
			t.Errorf("an approving tool: %s", n)
		}
	}

	// Where only admins may deploy, Claude may not, though its user is the owner.
	if out, isErr := call("deploy", `{"environment":"production"}`); !isErr || !strings.Contains(out, "Claude may deploy only where any member may") {
		t.Errorf("deploy to production: %v %s", isErr, out)
	}
	// Where members may, it may: recorded as Claude's, for its user.
	out, isErr := call("deploy", `{"environment":"staging","commit":"`+sha+`"}`)
	if isErr {
		t.Fatalf("deploy to staging: %s", out)
	}
	var row mcptools.DeployRow
	_ = json.Unmarshal([]byte(out), &row)
	if row.Status != string(model.DeployQueued) || row.Trigger != model.DeployByAgent || row.TriggerRef != "chat" || row.By != "u" || row.Commit != sha {
		t.Errorf("staging deploy: %+v", row)
	}
	// Where a deploy needs an approval, Claude's waits for a person. (qa
	// deploys what is live on staging: no commit.)
	liveDeploy(t, s, p, "staging", sha, time.Now().Add(-2*time.Hour))
	out, isErr = call("deploy", `{"environment":"qa"}`)
	if isErr {
		t.Fatalf("deploy to qa: %s", out)
	}
	_ = json.Unmarshal([]byte(out), &row)
	if row.Status != string(model.DeployAwaiting) || row.Needs != model.RoleAdmin {
		t.Errorf("qa deploy: %+v", row)
	}
	// It can't approve it, though its user could.
	d, err := raw(s).GetDeploy(row.ID)
	if err != nil {
		t.Fatal(err)
	}
	owner := testOwner(t, s)
	if _, err := s.decide(Caller{Org: owner.Org, User: owner.User, Agent: true}, p, d, true, ""); err == nil || !strings.Contains(err.Error(), "can't approve") {
		t.Errorf("an agent approved: %v", err)
	}
	if _, err := s.decide(Caller{Org: owner.Org, User: owner.User, Agent: true}, p, d, false, "no"); err == nil {
		t.Error("an agent rejected")
	}
	if d, _ = raw(s).GetDeploy(row.ID); d.Status != model.DeployAwaiting {
		t.Errorf("after the agent tried: %s", d.Status)
	}

	// Promote: to production (which promotes from staging) no; to qa yes,
	// awaiting approval; nowhere that doesn't promote from staging.
	liveDeploy(t, s, p, "staging", sha, time.Now().Add(-time.Hour))
	if out, isErr := call("promote", `{"from":"staging"}`); !isErr || !strings.Contains(out, "production") {
		t.Errorf("promote to production: %v %s", isErr, out)
	}
	if out, isErr := call("promote", `{"from":"qa","to":"staging"}`); !isErr || !strings.Contains(out, "staging doesn't promote") {
		t.Errorf("promote to staging: %v %s", isErr, out)
	}
	out, isErr = call("promote", `{"from":"staging","to":"qa"}`)
	if isErr {
		t.Fatalf("promote to qa: %s", out)
	}
	_ = json.Unmarshal([]byte(out), &row)
	if row.Status != string(model.DeployAwaiting) || row.PromotedEnv != "staging" || row.Trigger != model.DeployByAgent {
		t.Errorf("promotion: %+v", row)
	}

	// Rollback: in production no; in staging yes, to the last good deploy.
	liveDeploy(t, s, p, "production", sha, time.Now().Add(-2*time.Hour))
	liveDeploy(t, s, p, "production", strings.Repeat("b", 40), time.Now().Add(-time.Hour))
	if out, isErr := call("rollback", `{"environment":"production"}`); !isErr || !strings.Contains(out, "Claude may deploy only") {
		t.Errorf("rollback of production: %v %s", isErr, out)
	}
	// In staging: a newer deploy goes live, and Claude rolls it back (the
	// queued deploy from above doesn't stand in the way of a rollback).
	newer := strings.Repeat("c", 40)
	liveDeploy(t, s, p, "staging", newer, time.Now().Add(-time.Minute))
	out, isErr = call("rollback", `{"environment":"staging"}`)
	if isErr {
		t.Fatalf("rollback of staging: %s", out)
	}
	_ = json.Unmarshal([]byte(out), &row)
	if !row.Rollback || row.Commit != sha || row.Trigger != model.DeployByAgent || row.TriggerRef != "chat" {
		t.Errorf("rollback: %+v", row)
	}

	// list_deploys says where Claude may deploy.
	out, isErr = call("list_deploys", `{}`)
	if isErr {
		t.Fatalf("list_deploys: %s", out)
	}
	var listed struct {
		Environments []mcptools.EnvRow
		Deploys      []mcptools.DeployRow
	}
	_ = json.Unmarshal([]byte(out), &listed)
	may := map[string]bool{}
	for _, e := range listed.Environments {
		may[e.Name] = e.AgentMayDeploy
	}
	if !may["staging"] || !may["qa"] || may["production"] || len(listed.Environments) != 3 {
		t.Errorf("claude_may_deploy: %v", may)
	}
	if len(listed.Deploys) == 0 {
		t.Error("no deploys listed")
	}

	// A person, through the API, still deploys to production.
	ownerH := loggedIn(t, h)
	if w := do(t, ownerH, "POST", "/api/projects/"+p.ID+"/deploys", `{"environment":"production","promote_from":"staging"}`); w.Code != http.StatusCreated {
		t.Errorf("the owner's deploy to production: %d %s", w.Code, w.Body)
	}
}

// A member's chat: Claude can't do more than its user may, either.
func TestDeployToolsMemberRole(t *testing.T) {
	s, _, p := boardServer(t)
	holdDeploys(s)
	h := s.Routes()
	p = withEnvs(t, s, p, model.Environment{Name: "staging", DeployCommand: "true", DeployRole: model.RoleAdmin})
	token, release := s.Board.Register(chatCaller(t, s), p.ID, nil)
	defer release()
	if out, isErr := toolCall(h, token, "deploy", `{"environment":"staging"}`); !isErr || !strings.Contains(out, "only an admin") {
		t.Errorf("deploy where admins deploy: %v %s", isErr, out)
	}
}

// Claude's deploy is one by hand: it waits for a release build that still
// runs, and is refused when the build failed. Claude is never an admin for
// "anyway", though its user is the owner.
func TestDeployToolReleaseBuild(t *testing.T) {
	s, _, p := boardServer(t)
	holdDeploys(s)
	s.CI = &ci.Watcher{Store: raw(s)}
	h := s.Routes()
	p = withEnvs(t, s, p, model.Environment{Name: "staging", DeployCommand: "true"})
	token, release := s.Board.Register(chatCaller(t, s), p.ID, nil)
	defer release()
	sha := func(c string) string { return strings.Repeat(c, 40) }
	build := func(tag, commit, state string) {
		t.Helper()
		if err := raw(s).PutReleaseBuild(model.ReleaseBuild{ProjectID: p.ID, Tag: tag, SHA: commit, State: state, Pushed: time.Now()}); err != nil {
			t.Fatal(err)
		}
	}
	count := func() int { return len(raw(s).ListDeploys(p.ID, "")) }

	// Failed: refused, nothing recorded.
	build("1.0.0", sha("a"), ci.ReleaseFailed)
	if out, isErr := toolCall(h, token, "deploy", `{"environment":"staging","commit":"`+sha("a")+`"}`); !isErr || !strings.Contains(out, "release build of 1.0.0 failed") {
		t.Errorf("failed build: %v %s", isErr, out)
	}
	if n := count(); n != 0 {
		t.Fatalf("a refused deploy was recorded: %d", n)
	}
	// The tool takes no "anyway": still refused.
	if out, isErr := toolCall(h, token, "deploy", `{"environment":"staging","commit":"`+sha("a")+`","anyway":true}`); !isErr {
		t.Errorf("failed build, anyway: %s", out)
	}
	// Nor does an agent's ask with Anyway get past it, failed or running.
	owner := testOwner(t, s)
	agent := s.as(Caller{Org: owner.Org, User: owner.User, Agent: true})
	if _, err := agent.requestDeploy(p, deployAsk{Environment: "staging", Commit: sha("a"), Trigger: model.DeployByAgent, Anyway: true}); !errors.Is(err, errForbidden) {
		t.Errorf("an agent's anyway, failed: %v", err)
	}
	build("1.1.0", sha("b"), ci.ReleaseBuilding)
	if _, err := agent.requestDeploy(p, deployAsk{Environment: "staging", Commit: sha("b"), Trigger: model.DeployByAgent, Anyway: true}); !errors.Is(err, errForbidden) {
		t.Errorf("an agent's anyway, running: %v", err)
	}
	if n := count(); n != 0 {
		t.Fatalf("an agent's refused anyway was recorded: %d", n)
	}

	// Running: it waits for the build.
	out, isErr := toolCall(h, token, "deploy", `{"environment":"staging","commit":"`+sha("b")+`"}`)
	if isErr {
		t.Fatalf("running build: %s", out)
	}
	var row mcptools.DeployRow
	_ = json.Unmarshal([]byte(out), &row)
	if row.Status != string(model.DeployWaitingBuild) || row.Trigger != model.DeployByAgent {
		t.Errorf("running build: %+v", row)
	}
}

// Triggers: a merge deploys the environments that deploy on merge (one
// waiting deploy moves on to newer merges), a release tag those that
// deploy on release, through approvals and freezes like a person's deploy.
func TestDeployTriggers(t *testing.T) {
	s, _, p := boardServer(t)
	holdDeploys(s)
	p = withEnvs(t, s, p,
		model.Environment{Name: "staging", DeployCommand: "true", AutoDeploy: true},
		model.Environment{Name: "frozen", DeployCommand: "true", AutoDeploy: true,
			Freezes: []model.Freeze{{From: "2000-01-01 00:00", To: "2999-01-01 00:00", Note: "code freeze"}}},
		model.Environment{Name: "production", DeployCommand: "true", Source: model.SourceReleases, AutoDeploy: true},
		model.Environment{Name: "manual", DeployCommand: "true"})
	if e, _ := p.Environment("manual"); e.Source != model.SourceMain || e.AutoDeploy {
		t.Errorf("default source: %q, on its own %v", e.Source, e.AutoDeploy)
	}
	if _, err := model.CleanEnvironments([]model.Environment{{Name: "x", DeployCommand: "true", Source: "push"}}); err == nil {
		t.Error("an unknown source was taken")
	}

	old, err := raw(s).CreateTodo(model.Todo{ProjectID: p.ID, Prompt: "old"})
	if err != nil {
		t.Fatal(err)
	}
	old = merged(t, s, old.ID, strings.Repeat("0", 40))
	s.primeMerges() // as at start: merged already, deploys nothing
	s.ObserveDeploys(model.Event{Type: model.EvTodoUpdated, Data: old})

	merge := func(prompt, sha string) model.Todo {
		t.Helper()
		td, err := raw(s).CreateTodo(model.Todo{ProjectID: p.ID, Prompt: prompt})
		if err != nil {
			t.Fatal(err)
		}
		td = merged(t, s, td.ID, sha)
		s.ObserveDeploys(model.Event{Type: model.EvTodoUpdated, Data: td})
		return td
	}
	sha1, sha2 := strings.Repeat("1", 40), strings.Repeat("2", 40)
	t1 := merge("one", sha1)
	// triggerDeploy records a blocked deploy awaiting, then fails it: wait
	// for the end.
	var staging, frozen []model.Deploy
	eventually(t, "the merge's deploys", func() bool {
		staging, frozen = raw(s).ListDeploys(p.ID, "staging"), raw(s).ListDeploys(p.ID, "frozen")
		return len(staging) == 1 && len(frozen) == 1 && frozen[0].Status.Done()
	})
	if d := staging[0]; d.Status != model.DeployQueued || d.Trigger != model.DeployByMerge || d.Ref != sha1 || d.TriggerRef != t1.ID || d.By != 0 {
		t.Errorf("merge deploy: %+v", d)
	}
	if d := frozen[0]; d.Status != model.DeployFailed || !strings.Contains(d.Error, "frozen") || !strings.Contains(d.Error, "code freeze") {
		t.Errorf("frozen merge deploy: %+v", d)
	}
	// The same task again: nothing more.
	s.ObserveDeploys(model.Event{Type: model.EvTodoUpdated, Data: t1})
	// Another merge while the first still waits: it moves on.
	t2 := merge("two", sha2)
	eventually(t, "the waiting deploy to move on", func() bool {
		staging = raw(s).ListDeploys(p.ID, "staging")
		return len(staging) == 1 && staging[0].Ref == sha2
	})
	if staging[0].TriggerRef != t2.ID {
		t.Errorf("moved on: %+v", staging[0])
	}
	if n := len(raw(s).ListDeploys(p.ID, "production")) + len(raw(s).ListDeploys(p.ID, "manual")); n != 0 {
		t.Errorf("a merge deployed elsewhere: %d", n)
	}

	// A release: production deploys the tag's commit once its release build
	// passed (it waits for it), recorded with the tag and who tagged.
	owner := testOwner(t, s)
	s.deployRelease(p, "1.0.0", sha2, Caller{Org: owner.Org, User: owner.User})
	prod := raw(s).ListDeploys(p.ID, "production")
	if len(prod) != 1 {
		t.Fatalf("release deploys: %+v", prod)
	}
	if d := prod[0]; d.Status != model.DeployWaitingBuild || d.Trigger != model.DeployByRelease || d.TriggerRef != "1.0.0" || d.Ref != sha2 || d.ByName != "u" {
		t.Errorf("release deploy: %+v", d)
	}
	if n := len(raw(s).ListDeploys(p.ID, "staging")); n != 1 {
		t.Errorf("a release deployed staging: %d", n)
	}
	// A runner's checkout of its hub's project triggers nothing: the hub does.
	linked, _ := raw(s).UpdateProject(p.ID, func(x *model.Project) error { x.HubProjectID, x.HubCheckout = "hp", "/x"; return nil })
	s.deployRelease(linked, "1.0.1", sha2, Caller{Org: owner.Org})
	if n := len(raw(s).ListDeploys(p.ID, "production")); n != 1 {
		t.Errorf("a linked project's release deployed: %d", n)
	}
}

// A pre-release tag deploys where pre-releases are included, but not
// where they aren't; the final release deploys to both.
func TestDeployTriggersPreRelease(t *testing.T) {
	s, _, p := boardServer(t)
	holdDeploys(s)
	p = withEnvs(t, s, p,
		model.Environment{Name: "staging", DeployCommand: "true", Source: model.SourceReleases, IncludePrereleases: true, AutoDeploy: true, ApproveRole: model.RoleNone},
		model.Environment{Name: "production", DeployCommand: "true", Source: model.SourceReleases, AutoDeploy: true})
	owner := testOwner(t, s)
	sha := strings.Repeat("3", 40)
	got := s.deployRelease(p, "1.4.1-rc.1", sha, Caller{Org: owner.Org, User: owner.User})
	if _, ok := got["staging"]; !ok || len(got) != 1 {
		t.Errorf("pre-release deploys: %+v", got)
	}
	if n := len(raw(s).ListDeploys(p.ID, "production")); n != 0 {
		t.Errorf("a pre-release deployed to a final-releases-only environment: %d", n)
	}
	got = s.deployRelease(p, "1.4.1", sha, Caller{Org: owner.Org, User: owner.User})
	if _, ok := got["production"]; !ok {
		t.Errorf("final release deploys: %+v", got)
	}
}

// Promote on its own: a deploy going live on staging deploys what went
// live to the environments that promote from staging and deploy on their
// own (as a promotion: the same commit and artifact), through approvals
// like any deploy; one still waiting moves on to what went live later. One
// that promotes by hand, or from another environment, gets nothing, and a
// rollback going live promotes nothing.
func TestDeployTriggersPromote(t *testing.T) {
	s, _, p := boardServer(t)
	holdDeploys(s)
	p = withEnvs(t, s, p,
		model.Environment{Name: "staging", DeployCommand: "true"},
		model.Environment{Name: "production", DeployCommand: "true", Source: model.SourcePromote, PromoteFrom: "staging", AutoDeploy: true},
		model.Environment{Name: "qa", DeployCommand: "true", Source: model.SourcePromote, PromoteFrom: "staging"},
		model.Environment{Name: "dev", DeployCommand: "true", Source: model.SourcePromote, PromoteFrom: "production", AutoDeploy: true})
	goLive := func(commit string, rollback bool) model.Deploy {
		t.Helper()
		d, err := raw(s).CreateDeploy(model.Deploy{ProjectID: p.ID, Environment: "staging", Ref: commit, Commit: commit, Trigger: model.DeployByUser,
			Rollback: rollback, Status: model.DeployDeploying})
		if err != nil {
			t.Fatal(err)
		}
		s.finishDeploy(d.ID, deploy.State{Phase: model.DeployLive, Outputs: map[string]string{"artifact": "app-" + commit[:1]}}, "")
		return d
	}
	sha1, sha2, sha3 := strings.Repeat("1", 40), strings.Repeat("2", 40), strings.Repeat("3", 40)
	first := goLive(sha1, false)
	var prod []model.Deploy
	eventually(t, "the promotion", func() bool {
		prod = raw(s).ListDeploys(p.ID, "production")
		return len(prod) == 1
	})
	if d := prod[0]; d.Status != model.DeployAwaiting || d.Trigger != model.DeployByPromote || d.TriggerRef != first.ID || !d.Promote ||
		d.PromotedEnv != "staging" || d.PromotedFrom != first.ID || d.Ref != sha1 || d.Artifact != "app-1" {
		t.Errorf("promotion: %+v", d)
	}
	second := goLive(sha2, false)
	eventually(t, "the waiting promotion to move on", func() bool {
		prod = raw(s).ListDeploys(p.ID, "production")
		return len(prod) == 1 && prod[0].Ref == sha2
	})
	if d := prod[0]; d.TriggerRef != second.ID || d.PromotedFrom != second.ID || d.Artifact != "app-2" {
		t.Errorf("moved on: %+v", d)
	}
	back := goLive(sha3, true)
	// finishDeploy promotes on a goroutine of its own: promote the
	// rollback here as well, so the check doesn't race it.
	back, _ = raw(s).GetDeploy(back.ID)
	if back.Status != model.DeployLive {
		t.Fatalf("the rollback isn't live: %+v", back)
	}
	s.promoteLive(back)
	if prod = raw(s).ListDeploys(p.ID, "production"); len(prod) != 1 || prod[0].Ref != sha2 {
		t.Errorf("a rollback promoted: %+v", prod)
	}
	if n := len(raw(s).ListDeploys(p.ID, "qa")) + len(raw(s).ListDeploys(p.ID, "dev")); n != 0 {
		t.Errorf("promoted where it shouldn't: %d", n)
	}
}

// A promotion on its own that a freeze blocks is recorded failed, with
// the reason, as a promotion of what went live.
func TestDeployTriggersPromoteBlocked(t *testing.T) {
	s, _, p := boardServer(t)
	holdDeploys(s)
	p = withEnvs(t, s, p,
		model.Environment{Name: "staging", DeployCommand: "true"},
		model.Environment{Name: "production", DeployCommand: "true", Source: model.SourcePromote, PromoteFrom: "staging", AutoDeploy: true,
			Freezes: []model.Freeze{{From: "2000-01-01 00:00", To: "2999-01-01 00:00", Note: "code freeze"}}})
	sha := strings.Repeat("4", 40)
	d, err := raw(s).CreateDeploy(model.Deploy{ProjectID: p.ID, Environment: "staging", Ref: sha, Commit: sha, Trigger: model.DeployByUser,
		Status: model.DeployDeploying})
	if err != nil {
		t.Fatal(err)
	}
	s.finishDeploy(d.ID, deploy.State{Phase: model.DeployLive}, "")
	// finishDeploy promotes on a goroutine of its own, and triggerDeploy
	// records a blocked deploy awaiting, then fails it: wait for the end.
	var prod []model.Deploy
	eventually(t, "the blocked promotion", func() bool {
		prod = raw(s).ListDeploys(p.ID, "production")
		return len(prod) == 1 && prod[0].Status.Done()
	})
	if d := prod[0]; d.Status != model.DeployFailed || !strings.Contains(d.Error, "frozen") || !d.Promote || d.PromotedEnv != "staging" ||
		d.Ref != sha || d.Trigger != model.DeployByPromote {
		t.Errorf("blocked promotion: %+v", d)
	}
}

// What is live where: History's markers, a task's "Live in", and a
// planning card's, from the deploy records alone (as on a hub).
func TestLiveIn(t *testing.T) {
	s, _, p := boardServer(t)
	holdDeploys(s)
	h := loggedIn(t, s.Routes())
	p = withEnvs(t, s, p, model.Environment{Name: "staging", DeployCommand: "true"}, model.Environment{Name: "production", DeployCommand: "true"})
	a, _ := raw(s).CreateTodo(model.Todo{ProjectID: p.ID, Prompt: "a", Title: "A"})
	b, _ := raw(s).CreateTodo(model.Todo{ProjectID: p.ID, Prompt: "b", Title: "B"})
	for _, td := range []model.Todo{a, b} {
		merged(t, s, td.ID, strings.Repeat("a", 40))
	}
	day := func(n int) time.Time { return time.Date(2026, 11, n, 12, 0, 0, 0, time.UTC) }
	liveDeploy(t, s, p, "staging", strings.Repeat("1", 40), day(2), a.ID)
	liveDeploy(t, s, p, "staging", strings.Repeat("2", 40), day(3), b.ID)
	liveDeploy(t, s, p, "production", strings.Repeat("1", 40), day(4), a.ID)

	w := do(t, h, "GET", "/api/projects/"+p.ID+"/deploys/live", "")
	if w.Code != http.StatusOK {
		t.Fatalf("live: %d %s", w.Code, w.Body)
	}
	var live projectLive
	_ = json.Unmarshal(w.Body.Bytes(), &live)
	if len(live.Environments) != 2 || live.Environments[0].Commit != strings.Repeat("2", 40) || live.Environments[1].Commit != strings.Repeat("1", 40) {
		t.Errorf("live commits: %+v", live.Environments)
	}
	if got := live.Tasks[a.ID]; len(got) != 2 || got[1].Environment != "production" || !got[1].Since.Equal(day(4)) {
		t.Errorf("task A: %+v", got)
	}
	if got := live.Tasks[b.ID]; len(got) != 1 || got[0].Environment != "staging" {
		t.Errorf("task B: %+v", got)
	}

	// A card with A alone is live in production; with B too, only where both are.
	card := func(title string, tasks ...string) cardView {
		t.Helper()
		w := do(t, h, "POST", "/api/planning/cards", `{"title":"`+title+`"}`)
		var c cardView
		_ = json.Unmarshal(w.Body.Bytes(), &c)
		for _, id := range tasks {
			if w := do(t, h, "POST", "/api/planning/cards/"+c.ID+"/links", `{"kind":"task","id":"`+id+`"}`); w.Code >= 300 {
				t.Fatalf("link: %d %s", w.Code, w.Body)
			}
		}
		w = do(t, h, "GET", "/api/planning/cards/"+c.ID, "")
		_ = json.Unmarshal(w.Body.Bytes(), &c)
		return c
	}
	if c := card("only A", a.ID); c.Status.Text != "Live in production since 4 Nov 2026" || c.Status.Tone != "live" || c.Status.Live == nil {
		t.Errorf("card A: %+v", c.Status)
	} else if c.Links[0].State != "Live in production since 4 Nov 2026" {
		t.Errorf("card A's task: %+v", c.Links[0])
	}
	if c := card("A and B", a.ID, b.ID); c.Status.Text != "Live in staging since 3 Nov 2026" {
		t.Errorf("card A+B: %+v", c.Status)
	}
}
