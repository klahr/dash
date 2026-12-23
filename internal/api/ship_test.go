package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/klahr/dash/internal/ci"
	"github.com/klahr/dash/internal/dispatch"
	"github.com/klahr/dash/internal/gitops"
	"github.com/klahr/dash/internal/mcptools"
	"github.com/klahr/dash/internal/model"
	"github.com/klahr/dash/internal/peer"
	"github.com/klahr/dash/internal/store"
	"github.com/klahr/dash/internal/tunnel"
)

// shipRepo is a releaseRepo with release 1.0.0, an unreleased commit (sha)
// and the environments envs, whose deploys are queued and not run. Its
// origin is a bare repository on disk.
func shipRepo(t *testing.T, envs ...model.Environment) (*releaseRepo, string) {
	t.Helper()
	rr := newReleaseRepo(t, "X.Y.Z")
	holdDeploys(rr.s)
	rr.p = withEnvs(t, rr.s, rr.p, envs...)
	rgit(t, rr.repo, "tag", "1.0.0")
	rgit(t, rr.repo, "push", "-q", "origin", "1.0.0")
	return rr, rr.commit(t, "Add login", "", true)
}

func shipBody(env, version, sha string) string {
	return fmt.Sprintf(`{"ship_to":%q,"version":%q,"sha":%q}`, env, version, sha)
}

func (rr *releaseRepo) originTags(t *testing.T) string {
	t.Helper()
	return strings.Join(strings.Fields(rgit(t, rr.origin, "tag", "-l")), " ")
}

// noGitHub is a GitHub that can't be reached: the watcher polls it some
// seconds after each tag, while the package's other tests still run, and
// learns nothing. The builds are what the test saves (releaseRepo.build).
type noGitHub struct{ ci.GitHub }

var errNoGitHub = errors.New("no GitHub in this test")

func (noGitHub) Runs(context.Context, string, string, string, int) ([]gitops.Run, error) {
	return nil, errNoGitHub
}

func (noGitHub) PushRuns(context.Context, string, string, int) ([]gitops.Run, error) {
	return nil, errNoGitHub
}

func (noGitHub) RunsForCommit(context.Context, string, string, string, int) ([]gitops.Run, error) {
	return nil, errNoGitHub
}

// follow has Dash follow the release builds of rr's project, as of one on
// GitHub; the server's own tag code still pushes to the origin on disk.
func (rr *releaseRepo) follow(t *testing.T) {
	t.Helper()
	rr.s.CI = &ci.Watcher{Store: raw(rr.s), Git: noGitHub{}}
	var err error
	if rr.p, err = raw(rr.s).UpdateProject(rr.p.ID, func(p *model.Project) error { p.RemoteURL = "https://github.com/o/r.git"; return nil }); err != nil {
		t.Fatal(err)
	}
}

// shipFollowed ships as POST /tags does, but without its refresh of the
// project's remote, which would find the origin on disk again.
func (rr *releaseRepo) shipFollowed(t *testing.T, req tagRequest) taggedRelease {
	t.Helper()
	sv := rr.s.as(ownerCaller(t, rr.s))
	out, err := sv.ship(context.Background(), rr.p, req, func(ctx context.Context) (mcptools.Release, error) {
		return sv.createRelease(ctx, rr.p, mcptools.NewRelease{SHA: req.SHA, Version: req.Version})
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func (rr *releaseRepo) build(t *testing.T, tag, sha, state string) {
	t.Helper()
	b := model.ReleaseBuild{ProjectID: rr.p.ID, Tag: tag, SHA: sha, State: state, Pushed: time.Now()}
	if state == ci.ReleaseFailed {
		b.Runs = []model.CIRun{{Workflow: "Release", Status: "completed", Conclusion: "failure", SHA: sha}}
	}
	rr.s.CI = &ci.Watcher{Store: raw(rr.s), Git: noGitHub{}} // reads the build from the store
	if err := raw(rr.s).PutReleaseBuild(b); err != nil {
		t.Fatal(err)
	}
}

func (rr *releaseRepo) deploy(t *testing.T, id string) model.Deploy {
	t.Helper()
	d, err := raw(rr.s).GetDeploy(id)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

// Everything that can be checked is checked first: a refused Ship says why,
// and neither tags nor records a deploy.
func TestShipPreflight(t *testing.T) {
	parallel(t)
	frozen := []model.Freeze{{From: "2000-01-01 00:00", To: "2999-01-01 00:00", Note: "holidays"}}
	rr, sha := shipRepo(t,
		model.Environment{Name: "staging", DeployCommand: "true"},
		model.Environment{Name: "production", DeployCommand: "true", Source: model.SourcePromote, PromoteFrom: "staging"},
		model.Environment{Name: "dev", DeployCommand: "true", AutoDeploy: true},
		model.Environment{Name: "final", DeployCommand: "true", Source: model.SourceReleases},
		model.Environment{Name: "frozen", DeployCommand: "true", Source: model.SourceReleases, Freezes: frozen},
		model.Environment{Name: "autofrozen", DeployCommand: "true", Source: model.SourceReleases, AutoDeploy: true, Freezes: frozen},
		model.Environment{Name: "tested", DeployCommand: "true", RequireTests: true},
		model.Environment{Name: "owners", DeployCommand: "true", DeployRole: model.RoleOwner})
	first := rgit(t, rr.repo, "rev-parse", "1.0.0")
	local := rr.commit(t, "Not pushed", "", false)
	org := testOwner(t, rr.s).Org
	member(t, rr.s, org, "m", store.RoleMember)
	member(t, rr.s, org, "a", store.RoleAdmin)
	m, a := loginAs(t, rr.h, "m", "long-enough-m"), loginAs(t, rr.h, "a", "long-enough-a")

	for _, c := range []struct {
		name string
		who  http.Handler
		body string
		code int
		says string
	}{
		{"a member can't tag", m, shipBody("staging", "1.0.1", sha), 403, "can tag releases"},
		{"an admin can't deploy where owners do", a, shipBody("owners", "1.0.1", sha), 403, "may deploy to owners"},
		{"frozen", rr.owner, shipBody("frozen", "1.0.1", sha), 409, "holidays"},
		{"frozen, on its own", rr.owner, shipBody("autofrozen", "1.0.1", sha), 409, "holidays"},
		{"a requirement", rr.owner, shipBody("tested", "1.0.1", sha), 409, "needs passing tests"},
		{"no pre-releases", rr.owner, shipBody("final", "1.0.1-rc.1", sha), 409, "doesn't take pre-releases"},
		{"no pre-releases on main", rr.owner, shipBody("staging", "1.0.1-rc.1", sha), 409, "doesn't take pre-releases"},
		{"a promotion", rr.owner, shipBody("production", "1.0.1", sha), 409, "promotes what is live on staging"},
		{"each merge", rr.owner, shipBody("dev", "1.0.1", sha), 409, "deploys each merge"},
		{"no such environment", rr.owner, shipBody("moon", "1.0.1", sha), 400, "no environment"},
		{"no commit", rr.owner, `{"ship_to":"staging","version":"1.0.1"}`, 400, "full commit id"},
		{"a short commit", rr.owner, shipBody("staging", "1.0.1", sha[:9]), 400, "full id"},
		{"no version", rr.owner, `{"ship_to":"staging","bump":"patch","sha":"` + sha + `"}`, 400, "needs the"},
		{"a bad version", rr.owner, shipBody("staging", "one", sha), 400, "tag format"},
		{"the tag exists", rr.owner, shipBody("staging", "1.0.0", sha), 409, "already exists"},
		{"released already", rr.owner, shipBody("staging", "1.0.1", first), 409, "nothing new to ship"},
		{"a lower version", rr.owner, shipBody("staging", "0.9.0", sha), 409, "is lower"},
		{"not pushed", rr.owner, shipBody("staging", "1.0.1", local), 409, "doesn't have"},
		{"not pushed, for releases", rr.owner, shipBody("final", "1.0.1", local), 400, "push first"},
		{"the removed field", rr.owner, `{"deploy":"staging","bump":"patch"}`, 400, "ship_to"},
	} {
		w := send(c.who, "POST", "/api/projects/"+rr.p.ID+"/tags", c.body)
		if w.Code != c.code || !strings.Contains(w.Body.String(), c.says) {
			t.Errorf("%s: %d %s, want %d %q", c.name, w.Code, w.Body, c.code, c.says)
		}
	}
	// Claude doesn't ship, whomever it acts for.
	agent := ownerCaller(t, rr.s)
	agent.Agent = true
	if _, err := rr.s.as(agent).planShip(context.Background(), rr.p, tagRequest{ShipTo: "staging", Version: "1.0.1", SHA: sha}); !errors.Is(err, errForbidden) {
		t.Errorf("an agent: %v", err)
	}
	if tags := rr.originTags(t); tags != "1.0.0" {
		t.Errorf("tags on origin: %s", tags)
	}
	if ds := raw(rr.s).ListDeploys(rr.p.ID, ""); len(ds) != 0 {
		t.Errorf("deploys recorded: %+v", ds)
	}
}

// Without release builds to follow (not on GitHub) a shipped release deploys
// at once: the exact commit, with its tag, by whoever shipped it; where an
// approval is needed it awaits one. Shipping again is refused.
func TestShip(t *testing.T) {
	parallel(t)
	rr, sha := shipRepo(t,
		model.Environment{Name: "staging", DeployCommand: "true"},
		model.Environment{Name: "production", DeployCommand: "true"},
		model.Environment{Name: "beta", DeployCommand: "true", Source: model.SourceReleases, AutoDeploy: true})
	out := tagged(t, rr.call(t, "POST", "/tags", shipBody("staging", "1.0.1", sha)), http.StatusCreated)
	if out.Tag != "1.0.1" || out.SHA != sha || out.ShipError != "" || len(out.Deploys) != 2 {
		t.Fatalf("shipped: %+v", out)
	}
	if d := out.Deploys[0]; d.Environment != "staging" || d.Status != model.DeployQueued || d.Ref != sha || d.Tag != "1.0.1" ||
		d.Trigger != model.DeployByUser || d.By != testOwner(t, rr.s).User || d.Tagging {
		t.Errorf("staging: %+v", d)
	}
	// beta deploys releases on its own: by its own trigger, once, waiting
	// for a build as it always did.
	if d := out.Deploys[1]; d.Environment != "beta" || d.Trigger != model.DeployByRelease || d.TriggerRef != "1.0.1" || d.Status != model.DeployWaitingBuild || d.Tagging {
		t.Errorf("beta: %+v", d)
	}
	if got := rgit(t, rr.origin, "rev-parse", "1.0.1^{commit}"); got != sha {
		t.Errorf("origin's 1.0.1 is %s", got)
	}

	// Again, and by someone whose page showed another version.
	for _, v := range []string{"1.0.1", "1.0.2"} {
		if w := rr.call(t, "POST", "/tags", shipBody("staging", v, sha)); w.Code != http.StatusConflict {
			t.Errorf("%s again: %d %s", v, w.Code, w.Body)
		}
	}
	if n := len(raw(rr.s).ListDeploys(rr.p.ID, "")); n != 2 || rr.originTags(t) != "1.0.0 1.0.1" {
		t.Errorf("%d deploys, tags %s", n, rr.originTags(t))
	}

	// production needs an approval, which Ship doesn't give.
	next := rr.commit(t, "More", "", true)
	out = tagged(t, rr.call(t, "POST", "/tags", shipBody("production", "1.0.2", next)), http.StatusCreated)
	if d := out.Deploys[0]; d.Environment != "production" || d.Status != model.DeployAwaiting || d.NeedsApproval != model.RoleAdmin || d.Approval != nil || out.ShipError != "" {
		t.Errorf("production: %+v (%s)", d, out.ShipError)
	}

	// Shipping to one that deploys releases on its own deploys it once.
	last := rr.commit(t, "Last", "", true)
	out = tagged(t, rr.call(t, "POST", "/tags", shipBody("beta", "1.0.3", last)), http.StatusCreated)
	if len(out.Deploys) != 1 || out.Deploys[0].Environment != "beta" || out.Deploys[0].Trigger != model.DeployByRelease {
		t.Errorf("beta alone: %+v", out.Deploys)
	}
}

// Two clicks at once make one tag and one deploy.
func TestShipTwiceAtOnce(t *testing.T) {
	parallel(t)
	rr, sha := shipRepo(t, model.Environment{Name: "staging", DeployCommand: "true"})
	codes := make([]int, 4)
	var wg sync.WaitGroup
	for i := range codes {
		wg.Add(1)
		go func() {
			defer wg.Done()
			codes[i] = send(rr.owner, "POST", "/api/projects/"+rr.p.ID+"/tags", shipBody("staging", fmt.Sprintf("1.0.%d", 1+i%2), sha)).Code
		}()
	}
	wg.Wait()
	made := 0
	for _, c := range codes {
		switch c {
		case http.StatusCreated:
			made++
		case http.StatusConflict:
		default:
			t.Errorf("a click got %d", c)
		}
	}
	if ds := raw(rr.s).ListDeploys(rr.p.ID, ""); made != 1 || len(ds) != 1 || len(strings.Fields(rr.originTags(t))) != 2 {
		t.Errorf("%v: %d deploys, tags %s", codes, len(ds), rr.originTags(t))
	}
}

// Where Dash follows release builds, a shipped deploy waits even before any
// run is known, goes once the build passes, goes too once it is clear that no
// workflow ran, and fails with a failed build. One that deploys releases
// on its own still fails when no workflow ran.
func TestShipWaitsForBuild(t *testing.T) {
	parallel(t)
	rr, sha := shipRepo(t,
		model.Environment{Name: "staging", DeployCommand: "true"},
		model.Environment{Name: "beta", DeployCommand: "true", Source: model.SourceReleases, AutoDeploy: true})
	rr.follow(t)
	ship := func(version, sha string) (model.Deploy, model.Deploy) {
		t.Helper()
		out := rr.shipFollowed(t, tagRequest{ShipTo: "staging", Version: version, SHA: sha})
		if out.Build != ci.ReleaseBuilding || len(out.Deploys) != 2 || out.Deploys[0].Status != model.DeployWaitingBuild || out.ShipError != "" {
			t.Fatalf("%s: %+v", version, out)
		}
		return out.Deploys[0], out.Deploys[1]
	}

	d, _ := ship("1.0.1", sha)
	rr.s.checkWaits(time.Now(), "", nil)
	if d := rr.deploy(t, d.ID); d.Status != model.DeployWaitingBuild {
		t.Fatalf("no run known yet: %+v", d)
	}
	rr.build(t, "1.0.1", sha, ci.ReleasePublished)
	rr.s.checkWaits(time.Now(), "", nil)
	if d := rr.deploy(t, d.ID); d.Status != model.DeployQueued || d.Ref != sha || d.Tag != "1.0.1" {
		t.Fatalf("passed: %+v", d)
	}

	sha = rr.commit(t, "Two", "", true)
	d, auto := ship("1.0.2", sha)
	rr.build(t, "1.0.2", sha, ci.ReleaseNoBuild)
	rr.s.checkWaits(time.Now(), "", nil)
	if d := rr.deploy(t, d.ID); d.Status != model.DeployQueued {
		t.Errorf("no workflow, shipped: %+v", d)
	}
	if d := rr.deploy(t, auto.ID); d.Status != model.DeployFailed || !strings.Contains(d.Error, "no GitHub Actions workflow ran") {
		t.Errorf("no workflow, on its own: %+v", d)
	}

	sha = rr.commit(t, "Three", "", true)
	d, _ = ship("1.0.3", sha)
	rr.build(t, "1.0.3", sha, ci.ReleaseFailed)
	rr.s.checkWaits(time.Now(), "", nil)
	if d := rr.deploy(t, d.ID); d.Status != model.DeployFailed || !strings.Contains(d.Error, "release build of 1.0.3 failed (Release)") {
		t.Errorf("failed build: %+v", d)
	}
}

// When the tag is pushed and the deploy then can't go (here a freeze that
// began meanwhile), the answer has the release and why, and the tag stays:
// the next step is to deploy it.
func TestShipDeployFailsAfterTagging(t *testing.T) {
	parallel(t)
	rr, sha := shipRepo(t, model.Environment{Name: "staging", DeployCommand: "true"})
	sv := rr.s.as(ownerCaller(t, rr.s))
	out, err := sv.ship(context.Background(), rr.p, tagRequest{ShipTo: "staging", Version: "1.0.1", SHA: sha}, func(ctx context.Context) (mcptools.Release, error) {
		rel, err := sv.createRelease(ctx, rr.p, mcptools.NewRelease{SHA: sha, Version: "1.0.1"})
		withEnvs(t, rr.s, rr.p, model.Environment{Name: "staging", DeployCommand: "true",
			Freezes: []model.Freeze{{From: "2000-01-01 00:00", To: "2999-01-01 00:00", Note: "just now"}}})
		return rel, err
	})
	if err != nil || out.Tag != "1.0.1" || !strings.Contains(out.ShipError, "just now") || len(out.Deploys) != 1 || out.Deploys[0].Status != model.DeployFailed {
		t.Fatalf("%v %+v", err, out)
	}
	if tags := rr.originTags(t); tags != "1.0.0 1.0.1" {
		t.Errorf("tags on origin: %s", tags)
	}
	in := mainInput(map[commitPair]int{{Base: relA, Head: relB}: 1})
	in.Deploys["production"] = append([]model.Deploy{{ID: "d8", Environment: "production", Tag: "1.2.0", Status: model.DeployFailed, CreatedAt: relNow}}, in.Deploys["production"]...)
	if got := buildReleaseSummary(in).NextAction; got.Kind != relActDeploy || got.Version != "1.2.0" || got.Environment != "production" {
		t.Errorf("next: %+v", got)
	}
}

// A push that fails leaves no deploy to go: what was recorded is cancelled.
func TestShipPushFails(t *testing.T) {
	parallel(t)
	rr, sha := shipRepo(t, model.Environment{Name: "staging", DeployCommand: "true"})
	_, err := rr.s.as(ownerCaller(t, rr.s)).ship(context.Background(), rr.p, tagRequest{ShipTo: "staging", Version: "1.0.1", SHA: sha},
		func(context.Context) (mcptools.Release, error) {
			return mcptools.Release{}, errors.New("origin said no")
		})
	ds := raw(rr.s).ListDeploys(rr.p.ID, "")
	if err == nil || len(ds) != 1 || ds[0].Status != model.DeployFailed || !ds[0].Cancelled || ds[0].Tagging || !strings.Contains(ds[0].Error, "origin said no") {
		t.Fatalf("%v %+v", err, ds)
	}
}

// Dash restarted while it shipped: the deploy recorded before the push goes
// on once the tag is on origin, and fails when it never got there. Until
// that is known it neither goes nor takes the place of an older one.
func TestShipSurvivesRestart(t *testing.T) {
	parallel(t)
	rr, sha := shipRepo(t, model.Environment{Name: "staging", DeployCommand: "true"})
	record := func(tag, sha string) model.Deploy {
		t.Helper()
		d, err := rr.s.queueWaiting(ownerCaller(t, rr.s), model.Deploy{ProjectID: rr.p.ID, Environment: "staging", Ref: sha, Tag: tag, Tagging: true, Trigger: model.DeployByUser})
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	d := record("1.0.1", sha)
	rr.s.shipping.begin(rr.p.ID)
	rgit(t, rr.repo, "tag", "1.0.1", sha)
	rr.s.checkWaits(time.Now().Add(time.Hour), "", nil)
	if d := rr.deploy(t, d.ID); d.Status != model.DeployWaitingBuild || !d.Tagging {
		t.Fatalf("while it is tagged: %+v", d)
	}
	rr.s.shipping.end(rr.p.ID) // Dash restarted: nothing ships now
	rr.s.checkWaits(time.Now(), "", nil)
	if d := rr.deploy(t, d.ID); d.Status != model.DeployWaitingBuild || !d.Tagging {
		t.Fatalf("tagged here, not on origin: %+v", d)
	}
	rgit(t, rr.repo, "push", "-q", "origin", "1.0.1")
	rr.s.checkWaits(time.Now(), "", nil)
	if d := rr.deploy(t, d.ID); d.Status != model.DeployQueued || d.Tagging {
		t.Fatalf("on origin: %+v", d)
	}

	never := record("1.0.2", sha)
	rr.s.checkWaits(time.Now().Add(shipGrace+time.Minute), "", nil)
	if d := rr.deploy(t, never.ID); d.Status != model.DeployFailed || !strings.Contains(d.Error, "before 1.0.2 was pushed") {
		t.Fatalf("never pushed: %+v", d)
	}
}

// Who may approve a deploy, for the one who reads it.
func TestApprovers(t *testing.T) {
	s, _, _ := boardServer(t)
	c := ownerCaller(t, s)
	prod, staging := model.Environment{Name: "production"}, model.Environment{Name: "staging"}
	if got := s.approvers(c, staging, c.User); got != "" {
		t.Errorf("staging: %q", got)
	}
	if got := s.approvers(c, prod, c.User); got != "an admin (or owner)" {
		t.Errorf("the only admin: %q", got)
	}
	member(t, s, c.Org, "a", store.RoleAdmin)
	if got := s.approvers(c, prod, c.User); got != "another admin (or owner)" {
		t.Errorf("one's own, with two admins: %q", got)
	}
	if got := s.approvers(c, prod, c.User+1); got != "an admin (or owner)" {
		t.Errorf("someone else's: %q", got)
	}
}

// On a hub a runner makes the tag, asked only to tag; the hub checks first,
// and records and queues the deploy. When the hub loses touch with the
// runner it doesn't give the deploy up.
func TestShipOnHub(t *testing.T) {
	parallel(t)
	hub, _, _ := boardServer(t)
	holdDeploys(hub)
	rh := &tunnel.Hub{Accounts: hub.Auth.Accounts()}
	hub.Peers = &peer.Hub{Self: "hub", Runners: rh}
	d := &dispatch.Dispatcher{Store: raw(hub), Fleet: rh, Grace: 50 * time.Millisecond}
	rh.OnState, rh.OnRevoke, rh.OnReport = d.State, d.Revoked, d.Report
	hub.Dispatch = d
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	srv := httptest.NewServer(hub.Routes())
	defer srv.Close()
	owner := testOwner(t, hub)
	code, _, err := rh.NewCode(owner)
	if err != nil {
		t.Fatal(err)
	}
	creds, err := tunnel.Register(ctx, srv.URL, code, "laptop", "")
	if err != nil {
		t.Fatal(err)
	}
	p, err := raw(hub).CreateProject(model.Project{Name: "shared", OrgID: owner.Org, RemoteURL: "https://git.example.com/o/r.git",
		DefaultBranch: "main", RunsOn: []string{"any"}})
	if err != nil {
		t.Fatal(err)
	}
	p = withEnvs(t, hub, p, model.Environment{Name: "staging", DeployCommand: "true"})

	sha := strings.Repeat("c", 40)
	var mu sync.Mutex
	var bodies []map[string]any
	var onOrigin []releaseTag
	answer := func(w http.ResponseWriter) {
		onOrigin = append(onOrigin, releaseTag{Tag: "1.4.0", Commit: sha})
		writeJSON(w, http.StatusCreated, mcptools.Release{Tag: "1.4.0", SHA: sha})
	}
	runner := http.NewServeMux()
	runner.HandleFunc("PUT /api/hub/projects/{hpid}", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, dispatch.Linked{ProjectID: "rp", DefaultBranch: "main"})
	})
	runner.HandleFunc("POST /api/hub/projects/{hpid}/deploys/tags", func(w http.ResponseWriter, r *http.Request) {
		var q tagsQuery
		_ = json.NewDecoder(r.Body).Decode(&q)
		mu.Lock()
		defer mu.Unlock()
		on := true
		writeJSON(w, http.StatusOK, deployTags{Commit: q.Commit, OnBranch: &on, Tags: onOrigin})
	})
	runner.HandleFunc("POST /api/projects/rp/tags", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		var b map[string]any
		_ = json.NewDecoder(r.Body).Decode(&b)
		bodies = append(bodies, b)
		answer(w)
	})
	client := &tunnel.Client{Creds: creds, Handler: runner, MinBackoff: 20 * time.Millisecond, MaxBackoff: 50 * time.Millisecond}
	go func() { _ = client.Run(ctx) }()
	eventually(t, "the runner to come online", func() bool { r, _ := rh.Get(creds.ID); return r.Online })
	post := func(body string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		hub.mux().ServeHTTP(w, asOwner(t, hub, httptest.NewRequest("POST", "/api/projects/"+p.ID+"/tags", strings.NewReader(body))))
		return w
	}

	// Refused on the hub: the runner isn't asked to tag.
	if w := post(shipBody("staging", "1.4.0-rc.1", sha)); w.Code != http.StatusConflict || len(bodies) != 0 {
		t.Fatalf("a pre-release: %d %s, %v", w.Code, w.Body, bodies)
	}
	out := tagged(t, post(shipBody("staging", "1.4.0", sha)), http.StatusCreated)
	if out.Tag != "1.4.0" || len(out.Deploys) != 1 || out.Deploys[0].Status != model.DeployQueued || out.Deploys[0].Ref != sha || out.Deploys[0].Tag != "1.4.0" {
		t.Fatalf("shipped: %+v", out)
	}
	if len(bodies) != 1 || bodies[0]["ship_to"] != nil || bodies[0]["sha"] != sha || bodies[0]["version"] != "1.4.0" {
		t.Fatalf("the runner was asked: %v", bodies)
	}
	if w := post(shipBody("staging", "1.4.0", sha)); w.Code != http.StatusConflict || len(bodies) != 1 {
		t.Fatalf("again: %d %s", w.Code, w.Body)
	}

	// The answer is lost, the tag isn't: the deploy waits, then goes.
	mu.Lock()
	onOrigin = nil
	mu.Unlock()
	_, err = hub.as(ownerCaller(t, hub)).ship(ctx, p, tagRequest{ShipTo: "staging", Version: "1.4.0", SHA: sha}, func(context.Context) (mcptools.Release, error) {
		mu.Lock()
		defer mu.Unlock()
		onOrigin = []releaseTag{{Tag: "1.4.0", Commit: sha}}
		return mcptools.Release{}, errTagUnknown
	})
	lost := raw(hub).ListDeploys(p.ID, "staging")[0]
	if !errors.Is(err, errTagUnknown) || lost.Status != model.DeployWaitingBuild || !lost.Tagging {
		t.Fatalf("lost touch: %v %+v", err, lost)
	}
	hub.checkWaits(time.Now(), "", nil)
	if d, _ := raw(hub).GetDeploy(lost.ID); d.Status != model.DeployQueued || d.Tagging {
		t.Fatalf("seen on origin: %+v", d)
	}
}
