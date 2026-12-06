package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"github.com/klahr/dash/internal/auth"
	"github.com/klahr/dash/internal/dispatch"
	"github.com/klahr/dash/internal/mcptools"
	"github.com/klahr/dash/internal/model"
	"github.com/klahr/dash/internal/peer"
	"github.com/klahr/dash/internal/preview"
	"github.com/klahr/dash/internal/runner"
	"github.com/klahr/dash/internal/store"
	"github.com/klahr/dash/internal/testbin"
	"github.com/klahr/dash/internal/tunnel"
	"github.com/klahr/dash/internal/usage"
)

// Try runs only on a runner that is connected, has the project linked and
// opens terminals for the caller (its owner); with none, Try says why.
func TestTryRunnerEligibility(t *testing.T) {
	parallel(t)

	me := Caller{User: 1, Org: 10}
	own := &store.RunnerOwner{UserID: 1, Org: store.Org{ID: 10}}
	other := &store.RunnerOwner{UserID: 2, Org: store.Org{ID: 10}}
	terms := &tunnel.Reported{Terminals: true}
	// Each runner has a label of its own (its id) and "web", but spare.
	p := model.Project{ID: "p", OrgID: 10, RunsOn: []string{"web"}}
	fleet := []tunnel.Runner{
		{ID: "ok", Name: "laptop", Online: true, Owner: own, Reported: terms},
		{ID: "off", Name: "desk", Online: false, Owner: own, Reported: terms},
		{ID: "noterm", Name: "ci", Online: true, Owner: own, Reported: &tunnel.Reported{}},
		{ID: "notmine", Name: "theirs", Online: true, Owner: other, Reported: terms},
		{ID: "wrongorg", Name: "elsewhere", Online: true, Owner: &store.RunnerOwner{UserID: 1, Org: store.Org{ID: 11}}, Reported: terms},
		{ID: "unlinked", Name: "spare", Online: true, Owner: own, Reported: terms},
	}
	for i := range fleet {
		fleet[i].Labels = []string{fleet[i].ID}
		if fleet[i].ID != "unlinked" {
			fleet[i].Labels = append(fleet[i].Labels, "web")
		}
	}
	got, why := tryRunners(fleet, p, me)
	if len(got) != 1 || got[0].ID != "ok" || got[0].Name != "laptop" || why != "" {
		t.Fatalf("eligible: %+v %q", got, why)
	}
	if r, err := pickRunner(got, "", why); err != nil || r.ID != "ok" {
		t.Errorf("the only eligible runner isn't picked by itself: %+v %v", r, err)
	}
	if _, err := pickRunner(got, "notmine", why); err == nil {
		t.Error("picked a runner that isn't eligible")
	}

	// The Run button's list: every runner working on the project, with why
	// it can't run on the ones it can't.
	cands := map[string]tryCandidate{}
	for _, x := range tryCandidates(fleet, p, me) {
		cands[x.ID] = x
	}
	for id, want := range map[string]string{"ok": "", "off": "Not connected", "noterm": "terminals", "notmine": "your own runner"} {
		x, ok := cands[id]
		if !ok || (want == "") != (x.Why == "") || !strings.Contains(x.Why, want) {
			t.Errorf("candidate %s: %+v (listed %v), want why %q", id, x, ok, want)
		}
	}
	if !cands["ok"].Online || cands["off"].Online || cands["ok"].Name != "laptop" {
		t.Errorf("candidates' names or online: %+v", cands)
	}
	if _, ok := cands["unlinked"]; ok || len(cands) != 4 {
		t.Errorf("listed a runner not working on the project: %+v", cands)
	}
	if x := cands["ok"]; x.Running != 0 || x.Slots != 1 || x.Paused || x.Update != nil || x.Limited {
		t.Errorf("an idle runner's state: %+v", x)
	}

	// What each candidate is doing, for the list's status dot: busy with
	// tasks of its slots, paused, updating or waiting on Claude limits.
	busy := []tunnel.Runner{
		{ID: "busy", Online: true, Owner: own, Reported: terms, Parallel: 3, Running: 2},
		{ID: "over", Online: true, Owner: own, Reported: terms, Running: 2},
		{ID: "paused", Online: true, Owner: own, Reported: terms, Paused: true},
		{ID: "updating", Online: true, Owner: own, Reported: terms, Update: &tunnel.Update{Target: "v2", Phase: "updating"}},
		{ID: "limited", Online: true, Owner: own, Reported: &tunnel.Reported{Terminals: true, Usage: &usage.Snapshot{Known: true, Paused: true}}},
	}
	for i := range busy {
		busy[i].Labels = []string{"web"}
	}
	st := map[string]tryCandidate{}
	for _, x := range tryCandidates(busy, p, me) {
		st[x.ID] = x
	}
	if x := st["busy"]; x.Running != 2 || x.Slots != 3 {
		t.Errorf("busy runner: %+v, want running 2 of 3", x)
	}
	if x := st["over"]; x.Slots != 2 {
		t.Errorf("a runner running more than its limit: %+v, want slots 2", x)
	}
	if !st["paused"].Paused || st["updating"].Update == nil || st["updating"].Update.Phase != "updating" || !st["limited"].Limited || st["busy"].Limited {
		t.Errorf("paused, updating or limited: %+v", st)
	}

	for _, c := range []struct {
		name   string
		fleet  []tunnel.Runner
		runsOn []string
		want   string
	}{
		{"no runner has the labels", fleet, []string{"gpu"}, "No runner has the labels"},
		{"its runner offline", fleet, []string{"off"}, "is connected"},
		{"no terminals", fleet[1:3], []string{"web"}, "allows terminals"},
		{"another member's", fleet, []string{"notmine"}, "your own runner"},
	} {
		q := p
		q.RunsOn = c.runsOn
		got, why := tryRunners(c.fleet, q, me)
		if len(got) != 0 || !strings.Contains(why, c.want) {
			t.Errorf("%s: %+v %q, want %q", c.name, got, why, c.want)
		}
		if _, err := pickRunner(got, "", why); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: start without a runner: %v", c.name, err)
		}
	}
}

// commitTool commits a tool.sh that prints version to the remote's main.
// typeTool, typed in a try terminal, runs the tool preview_command copied to
// $DASH_BIN, found on PATH. It runs it with sh, not as a program: macOS
// checks every new executable the first time it runs, and on a busy machine
// that check can take minutes, which can leave the test waiting for the
// tool's output long after the terminal had taken the line.
const typeTool = `sh "$(command -v tool)"` + "\r"

func commitTool(t *testing.T, remote, version string) string {
	t.Helper()
	testbin.WriteFile(t, filepath.Join(remote, "tool.sh"), "#!/bin/sh\necho tool-"+version+"\n")
	gitIn(t, remote, "add", "tool.sh")
	gitIn(t, remote, "commit", "-q", "-m", "tool "+version)
	return gitIn(t, remote, "rev-parse", "HEAD")
}

// A try session runs on the runner, in a detached worktree Dash makes from
// the runner's clone at origin's main as fetched now, never in the clone's
// own checkout; switching commit replaces it; stopping (by hand or idle)
// removes the worktree. The hub reaches it all over the runner's tunnel:
// the commit list, the terminal, and its output for the chat.
func TestTryOnARunnerThroughTheHub(t *testing.T) {
	parallel(t)

	hub, _, _ := boardServer(t)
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
	rs, runnerAPI, remote := runnerSide(t, creds.OrgID)
	rs.HubUser = creds.UserID
	rs.Procs, rs.HubUser = runner.NewManager(rs.Hub), creds.UserID
	t.Cleanup(rs.Procs.StopAll)
	rs.Previews = preview.New(rs.Procs, rs.Hub, raw(rs), "")
	rs.TryRoot = t.TempDir()
	client := &tunnel.Client{Creds: creds, Handler: runnerAPI, MinBackoff: 20 * time.Millisecond, MaxBackoff: 50 * time.Millisecond}
	go func() { _ = client.Run(ctx) }()
	eventually(t, "the runner to come online", func() bool { r, _ := rh.Get(creds.ID); return r.Online })

	v1 := commitTool(t, remote, "v1")
	p, err := raw(hub).CreateProject(model.Project{Name: "cli", OrgID: owner.Org, RemoteURL: remote, DefaultBranch: "main",
		RunsOn: []string{"any"}, PreviewKind: model.PreviewTerminal,
		PreviewCommand: `cp tool.sh "$DASH_BIN/tool"; echo built-$(git rev-parse --short HEAD); exec bash --norc --noprofile`})
	if err != nil {
		t.Fatal(err)
	}
	sess := sessionOf(t, hub, owner.User, owner.Org)
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hub.mux().ServeHTTP(w, r.WithContext(auth.WithSession(r.Context(), sess)))
	})
	state := func() tryState {
		t.Helper()
		w := do(t, h, "GET", "/api/projects/"+p.ID+"/try", "")
		var st tryState
		if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &st) != nil {
			t.Fatalf("try state: %d %s", w.Code, w.Body)
		}
		return st
	}

	// The runner hasn't said it opens terminals: Try is off, and says why.
	if st := state(); len(st.Runners) != 0 || !strings.Contains(st.Disabled, "allows terminals") {
		t.Fatalf("before the runner allows terminals: %+v", st)
	} else if len(st.Candidates) != 1 || st.Candidates[0].ID != creds.ID || !st.Candidates[0].Online || !strings.Contains(st.Candidates[0].Why, "terminals") {
		t.Fatalf("the Run button's list before the runner allows terminals: %+v", st.Candidates)
	}
	if w := do(t, h, "POST", "/api/projects/"+p.ID+"/try", `{}`); w.Code != http.StatusBadRequest {
		t.Fatalf("try without an eligible runner: %d %s", w.Code, w.Body)
	}
	if err := tunnel.Report(ctx, creds, dispatch.Report{Terminals: true}); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the runner's report", func() bool { r, _ := rh.Get(creds.ID); return r.Reported != nil && r.Reported.Terminals })
	if st := state(); len(st.Runners) != 1 || st.Default != creds.ID || st.Disabled != "" || st.Session != nil ||
		len(st.Candidates) != 1 || st.Candidates[0].Why != "" {
		t.Fatalf("eligible runner: %+v", st)
	}

	// Commits come from the runner's clone (linked, cloned and fetched on the way).
	v2 := commitTool(t, remote, "v2")
	w := do(t, h, "GET", "/api/projects/"+p.ID+"/try/commits?fetch=1", "")
	var list struct {
		Branch  string
		Commits []model.CommitInfo
	}
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &list) != nil {
		t.Fatalf("commits: %d %s", w.Code, w.Body)
	}
	if list.Branch != "main" || len(list.Commits) < 2 || list.Commits[0].SHA != v2 || list.Commits[1].SHA != v1 ||
		list.Commits[0].Subject != "tool v2" || list.Commits[0].Author != "t" || list.Commits[0].Short == "" || list.Commits[0].Date.IsZero() {
		t.Fatalf("commits: %+v", list)
	}
	w = do(t, h, "GET", "/api/projects/"+p.ID+"/try/commits?q=V1", "")
	if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil || len(list.Commits) != 1 || list.Commits[0].SHA != v1 {
		t.Fatalf("searched commits: %s", w.Body)
	}

	// The clone, with its owner's own work in it: Try never touches it.
	rp, ok := rs.as(Caller{Org: rs.HubOrg, Machine: true}).hubProject(p.ID)
	if !ok {
		t.Fatal("the project wasn't linked to the runner")
	}
	cloneHead := gitIn(t, rp.Path, "rev-parse", "HEAD")
	if err := os.WriteFile(filepath.Join(rp.Path, "wip.txt"), []byte("mine"), 0o644); err != nil {
		t.Fatal(err)
	}
	cloneStatus := gitIn(t, rp.Path, "status", "--porcelain")
	v3 := commitTool(t, remote, "v3") // after the clone: only a fetch finds it

	start := func(body string) model.TrySession {
		t.Helper()
		w := do(t, h, "POST", "/api/projects/"+p.ID+"/try", body)
		var s model.TrySession
		if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &s) != nil {
			t.Fatalf("start try %s: %d %s", body, w.Code, w.Body)
		}
		return s
	}
	tip := start(`{}`)
	if tip.Commit != v3 || tip.Subject != "tool v3" || tip.Runner != "laptop" || tip.RunnerID != creds.ID || tip.State != model.PreviewLive ||
		tip.TerminalURL != "/ws/projects/"+p.ID+"/try" || tip.Branch != "main" {
		t.Fatalf("try at main: %+v", tip)
	}
	dirs := func() []string {
		es, _ := os.ReadDir(filepath.Join(rs.TryRoot, rp.ID))
		var out []string
		for _, e := range es {
			out = append(out, filepath.Join(rs.TryRoot, rp.ID, e.Name()))
		}
		return out
	}
	wt := dirs()
	if len(wt) != 1 || gitIn(t, wt[0], "rev-parse", "HEAD") != v3 {
		t.Fatalf("try worktree: %v", wt)
	}
	if b := gitIn(t, wt[0], "rev-parse", "--abbrev-ref", "HEAD"); b != "HEAD" {
		t.Errorf("try worktree is on branch %q, want detached", b)
	}

	// The terminal, through the hub: the build is the commit's.
	hs := httptest.NewServer(h)
	defer hs.Close()
	wsURL := "ws" + strings.TrimPrefix(hs.URL, "http") + tip.TerminalURL
	ws, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	if err != nil {
		t.Fatal(err)
	}
	readPrompt(t, ws, "built-")
	if err := ws.WriteJSON(map[string]any{"type": "input", "data": typeTool}); err != nil {
		t.Fatal(err)
	}
	readWS(t, ws, "tool-v3")
	ws.Close()

	// The chat reads it with read_try_terminal: output, runner and commit.
	token, release := hub.Board.Register(chatCaller(t, hub), p.ID, nil)
	defer release()
	eventually(t, "the output to reach the log", func() bool {
		text, isErr := callResult(t, rpc(hub.Routes(), token, "tools/call", `{"name":"read_try_terminal","arguments":{"lines":20}}`))
		return !isErr && strings.Contains(text, "tool-v3") && strings.Contains(text, v3) && strings.Contains(text, `"runner": "laptop"`)
	})
	w = do(t, h, "GET", "/api/projects/"+p.ID+"/try/log?lines=5", "")
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "tool-v3") {
		t.Fatalf("try log: %d %s", w.Code, w.Body)
	}
	// And the project chat is told about the session.
	if note := hub.tryContext(ctx, ownerCaller(t, hub), p); !strings.Contains(note, v3) || !strings.Contains(note, "report_issue") ||
		!strings.Contains(note, "create_todo") || !strings.Contains(note, "read_try_terminal") {
		t.Errorf("chat context: %q", note)
	}

	// Opening Try again reattaches to it.
	if st := state(); st.Session == nil || st.Session.ProcessID != tip.ProcessID {
		t.Fatalf("session after start: %+v", st.Session)
	}
	// Also after the hub restarted and forgot where it runs.
	hub.tries.set(p.ID, "")
	if st := state(); st.Session == nil || st.Session.ProcessID != tip.ProcessID || st.Session.Runner != "laptop" {
		t.Fatalf("session after the hub forgot it: %+v", st.Session)
	}

	// Switching to an older commit replaces the session and its worktree.
	old := start(`{"ref":"` + v1[:10] + `"}`)
	if old.Commit != v1 || old.Ref != v1[:10] || old.ProcessID == tip.ProcessID {
		t.Fatalf("try at v1: %+v", old)
	}
	wt2 := dirs()
	if len(wt2) != 1 || wt2[0] == wt[0] || gitIn(t, wt2[0], "rev-parse", "HEAD") != v1 {
		t.Fatalf("worktrees after switching: %v (was %v)", wt2, wt)
	}
	if _, err := os.Stat(wt[0]); !os.IsNotExist(err) {
		t.Errorf("the old try worktree is still there: %v", err)
	}
	ws, _, err = websocket.DefaultDialer.Dial(wsURL, nil)
	if err != nil {
		t.Fatal(err)
	}
	readPrompt(t, ws, "built-")
	if err := ws.WriteJSON(map[string]any{"type": "input", "data": typeTool}); err != nil {
		t.Fatal(err)
	}
	readWS(t, ws, "tool-v1")
	ws.Close()

	// A bad ref is refused before it reaches git.
	if w := do(t, h, "POST", "/api/projects/"+p.ID+"/try", `{"ref":"--upload-pack=x"}`); w.Code != http.StatusBadRequest {
		t.Errorf("option as ref: %d %s", w.Code, w.Body)
	}

	// Stopping removes the worktree; the session is gone.
	if w := do(t, h, "DELETE", "/api/projects/"+p.ID+"/try", ""); w.Code != http.StatusNoContent {
		t.Fatalf("stop: %d %s", w.Code, w.Body)
	}
	if d := dirs(); len(d) != 0 {
		t.Errorf("worktrees after stop: %v", d)
	}
	if st := state(); st.Session != nil {
		t.Errorf("session after stop: %+v", st.Session)
	}
	if text, isErr := callResult(t, rpc(hub.Routes(), token, "tools/call", `{"name":"read_try_terminal","arguments":{}}`)); !isErr || !strings.Contains(text, "no Try terminal") {
		t.Errorf("read after stop: %v %q", isErr, text)
	}

	// Idle: no keystrokes for IdleAfter stops it, and its worktree goes.
	start(`{}`)
	if len(dirs()) != 1 {
		t.Fatal("no worktree for the new session")
	}
	rs.Previews.IdleAfter = time.Minute
	rs.Previews.Sweep(time.Now().Add(2 * time.Minute))
	if _, ok := rs.Previews.Try(p.ID); ok {
		t.Error("an idle try session kept running")
	}
	if d := dirs(); len(d) != 0 {
		t.Errorf("worktrees after idle stop: %v", d)
	}

	// The clone's own checkout never moved, and its owner's work is untouched.
	if h := gitIn(t, rp.Path, "rev-parse", "HEAD"); h != cloneHead {
		t.Errorf("clone HEAD moved: %s, was %s", h, cloneHead)
	}
	if st := gitIn(t, rp.Path, "status", "--porcelain"); st != cloneStatus {
		t.Errorf("clone status changed: %q, was %q", st, cloneStatus)
	}
	if b := gitIn(t, rp.Path, "rev-parse", "--abbrev-ref", "HEAD"); b != "main" {
		t.Errorf("clone is on %q", b)
	}
}

// Only the hub reaches a runner's try routes, for projects linked to it;
// the terminal ones only for the runner's owner.
func TestRunnerTryRoutesAreGuarded(t *testing.T) {
	parallel(t)

	s, h, _ := runnerSide(t, 7)
	s.HubUser = 0 // registered with an older hub
	s.Procs = runner.NewManager(s.Hub)
	s.Previews = preview.New(s.Procs, s.Hub, raw(s), "")
	if w := send(h, "POST", "/api/hub/projects/hub-p1/try", `{}`); w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "who registered it") {
		t.Errorf("try on a runner that doesn't know its owner: %d %s", w.Code, w.Body)
	}
	s.HubUser = 5
	r := httptest.NewRequest("POST", "/api/hub/projects/hub-p1/try", strings.NewReader(`{}`))
	r.Header.Set(tunnel.UserHeader, "5")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "isn't linked") {
		t.Errorf("try of a project not linked: %d %s", w.Code, w.Body)
	}
	if w := send(h, "GET", "/api/hub/projects/hub-p1/commits", ""); w.Code != http.StatusForbidden {
		t.Errorf("commits of a project not linked: %d %s", w.Code, w.Body)
	}
	// Not through the runner's own dashboard.
	w = httptest.NewRecorder()
	s.mux().ServeHTTP(w, asOwner(t, s, httptest.NewRequest("GET", "/api/hub/projects/hub-p1/commits", nil)))
	if w.Code != http.StatusForbidden {
		t.Errorf("commits not from the hub: %d %s", w.Code, w.Body)
	}
}

// read_try_terminal is a read-only board tool, offered with the board tools.
func TestReadTryTerminalIsAReadTool(t *testing.T) {
	parallel(t)

	for _, list := range [][]string{mcptools.ReadTools, mcptools.BoardTools} {
		found := false
		for _, n := range list {
			found = found || n == "read_try_terminal"
		}
		if !found {
			t.Errorf("read_try_terminal missing from %v", list)
		}
	}
}

// A web project's try session is a commit preview: the runner checks the
// commit out in a throwaway worktree, copies the project's copy_files in,
// runs its setup command and then its run_command there (all in the log),
// and the hub serves it at <project>--<runner>.<preview domain>, signing in
// members of the project's org only. A project can turn it off, and it
// needs a run command and a preview domain.
func TestCommitPreviewOnARunnerThroughTheHub(t *testing.T) {
	parallel(t)

	hub, _, _ := boardServer(t)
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
	rs, runnerAPI, remote := runnerSide(t, creds.OrgID)
	rs.Procs, rs.HubUser = runner.NewManager(rs.Hub), creds.UserID
	t.Cleanup(rs.Procs.StopAll)
	rs.Previews = preview.New(rs.Procs, rs.Hub, raw(rs), "")
	rs.TryRoot = t.TempDir()
	client := &tunnel.Client{Creds: creds, Handler: runnerAPI, MinBackoff: 20 * time.Millisecond, MaxBackoff: 50 * time.Millisecond}
	go func() { _ = client.Run(ctx) }()
	eventually(t, "the runner to come online", func() bool { r, _ := rh.Get(creds.ID); return r.Online })
	if err := tunnel.Report(ctx, creds, dispatch.Report{Terminals: true}); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the runner's report", func() bool { r, _ := rh.Get(creds.ID); return r.Reported != nil && r.Reported.Terminals })

	v1 := commitTool(t, remote, "v1")
	v2 := commitTool(t, remote, "v2")
	off := false
	p, err := raw(hub).CreateProject(model.Project{Name: "web", OrgID: owner.Org, RemoteURL: remote, DefaultBranch: "main",
		RunsOn: []string{"any"}, SetupCommand: "echo setting-up-$(cat .env)",
		RunCommand: "echo serving-$(git rev-parse --short HEAD)-on-$PORT; sleep 30", CommitPreviews: &off})
	if err != nil {
		t.Fatal(err)
	}
	sess := sessionOf(t, hub, owner.User, owner.Org)
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hub.mux().ServeHTTP(w, r.WithContext(auth.WithSession(r.Context(), sess)))
	})
	web := `{"kind":"web","ref":"` + v1 + `"}`
	// GET says why a commit preview can't run, for the Run and Preview buttons.
	webWhy := func() string {
		t.Helper()
		var st tryState
		if w := do(t, h, "GET", "/api/projects/"+p.ID+"/try", ""); w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &st) != nil {
			t.Fatalf("try state: %d %s", w.Code, w.Body)
		}
		return st.WebDisabled
	}

	// Turned off for the project; then no preview domain; then no run command.
	if w := do(t, h, "POST", "/api/projects/"+p.ID+"/try", web); w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "commit previews are off") {
		t.Fatalf("commit previews off: %d %s", w.Code, w.Body)
	}
	if why := webWhy(); !strings.HasPrefix(why, "commit previews are off") {
		t.Errorf("web_disabled with commit previews off: %q", why)
	}
	if w := do(t, h, "PATCH", "/api/projects/"+p.ID, `{"commit_previews":true}`); w.Code != http.StatusOK {
		t.Fatalf("turn commit previews on: %d %s", w.Code, w.Body)
	}
	if w := do(t, h, "POST", "/api/projects/"+p.ID+"/try", web); w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "preview domain") {
		t.Fatalf("without a preview domain: %d %s", w.Code, w.Body)
	}
	if why := webWhy(); !strings.Contains(why, "preview domain") || strings.Contains(why, "bad request") {
		t.Errorf("web_disabled without a preview domain: %q", why)
	}
	hub.Previews = preview.New(nil, hub.Hub, raw(hub), "preview.dash.test")
	hub.Previews.Remote = rh
	if why := webWhy(); why != "" {
		t.Errorf("web_disabled with a preview domain: %q", why)
	}
	if w := do(t, h, "POST", "/api/projects/"+p.ID+"/try", `{"kind":"other"}`); w.Code != http.StatusBadRequest {
		t.Errorf("unknown kind: %d %s", w.Code, w.Body)
	}

	// The runner's clone has the untracked .env the worktree gets a copy of
	// (copy_files is the runner's own setting, as for its tasks' worktrees).
	if w := do(t, h, "GET", "/api/projects/"+p.ID+"/try/commits", ""); w.Code != http.StatusOK {
		t.Fatalf("commits: %d %s", w.Code, w.Body)
	}
	rp, ok := rs.as(Caller{Org: rs.HubOrg, Machine: true}).hubProject(p.ID)
	if !ok {
		t.Fatal("the project wasn't linked to the runner")
	}
	if err := os.WriteFile(filepath.Join(rp.Path, ".env"), []byte("dev-db"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := raw(rs).UpdateProject(rp.ID, func(x *model.Project) error { x.CopyFiles = []string{".env", "missing.txt"}; return nil }); err != nil {
		t.Fatal(err)
	}

	w := do(t, h, "POST", "/api/projects/"+p.ID+"/try", web)
	var s model.TrySession
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &s) != nil {
		t.Fatalf("start a commit preview: %d %s", w.Code, w.Body)
	}
	label := p.ID + "--laptop"
	if !s.Web() || s.Commit != v1 || s.Runner != "laptop" || s.TerminalURL != "" || s.State != model.PreviewStarting ||
		!strings.Contains(s.URL, "://"+label+".preview.dash.test") || s.OpenURL != "/preview/"+label {
		t.Fatalf("commit preview: %+v", s)
	}
	es, _ := os.ReadDir(filepath.Join(rs.TryRoot, rp.ID))
	if len(es) != 1 {
		t.Fatalf("try worktrees: %v", es)
	}
	wt := filepath.Join(rs.TryRoot, rp.ID, es[0].Name())
	if b, err := os.ReadFile(filepath.Join(wt, ".env")); err != nil || string(b) != "dev-db" {
		t.Errorf(".env in the worktree: %q %v", b, err)
	}

	// Its log shows the start-up: what was copied, the setup, then the server.
	eventually(t, "the start-up in the log", func() bool {
		w := do(t, h, "GET", "/api/projects/"+p.ID+"/try/log?lines=50", "")
		var out tryOutput
		if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &out) != nil {
			return false
		}
		return out.Session.Web() && strings.Contains(out.Text, "· copied .env") && strings.Contains(out.Text, "missing.txt not found") &&
			strings.Contains(out.Text, "▶ setup") && strings.Contains(out.Text, "setting-up-dev-db") &&
			strings.Contains(out.Text, "▶ run") && strings.Contains(out.Text, "serving-"+v1[:7])
	})
	// Getting it again keeps its addresses; it has no terminal.
	var st tryState
	if w := do(t, h, "GET", "/api/projects/"+p.ID+"/try", ""); json.Unmarshal(w.Body.Bytes(), &st) != nil || st.Session == nil ||
		st.Session.OpenURL != s.OpenURL || st.Session.URL != s.URL || st.Session.TerminalURL != "" {
		t.Fatalf("session: %d %s", w.Code, w.Body)
	}
	if note := hub.tryContext(ctx, ownerCaller(t, hub), p); !strings.Contains(note, "commit preview") || !strings.Contains(note, v1) {
		t.Errorf("chat context: %q", note)
	}

	// Opening it signs the browser in to its host, for the project's org.
	w = do(t, h, "GET", s.OpenURL, "")
	if loc := w.Header().Get("Location"); w.Code != http.StatusFound || !strings.Contains(loc, label+".preview.dash.test/__dash/auth?") {
		t.Fatalf("open: %d %q", w.Code, loc)
	}
	for _, other := range []string{"ffffff--laptop", p.ID + "--nobody"} {
		if _, ok := hub.hubPreviewLabel(ownerCaller(t, hub), other); ok {
			t.Errorf("label %q opened", other)
		}
	}
	two, err := hub.Auth.Accounts().CreateOrg(owner.User, "Two")
	if err != nil {
		t.Fatal(err)
	}
	osess := sessionOf(t, hub, member(t, hub, two.ID, "eve", store.RoleMember), two.ID)
	asOutsider := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hub.mux().ServeHTTP(w, r.WithContext(auth.WithSession(r.Context(), osess)))
	})
	if w := do(t, asOutsider, "GET", s.OpenURL, ""); w.Code != http.StatusNotFound {
		t.Errorf("open for a user of another org: %d %q", w.Code, w.Header().Get("Location"))
	}

	// A web project's Run: the default branch's tip (no ref), fetched now,
	// replacing the preview at v1.
	w = do(t, h, "POST", "/api/projects/"+p.ID+"/try", `{"kind":"web"}`)
	var latest model.TrySession
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &latest) != nil || !latest.Web() || latest.Commit != v2 || latest.Ref != "" || latest.URL != s.URL {
		t.Fatalf("the latest commit's preview: %d %s", w.Code, w.Body)
	}
	if _, err := os.Stat(wt); !os.IsNotExist(err) {
		t.Errorf("the preview at v1's worktree is still there: %v", err)
	}
	es, _ = os.ReadDir(filepath.Join(rs.TryRoot, rp.ID))
	if len(es) != 1 {
		t.Fatalf("try worktrees after Run: %v", es)
	}
	wt = filepath.Join(rs.TryRoot, rp.ID, es[0].Name())

	// A terminal at another commit replaces it, worktree and all.
	w = do(t, h, "POST", "/api/projects/"+p.ID+"/try", `{}`)
	var term model.TrySession
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &term) != nil || term.Web() || term.TerminalURL == "" {
		t.Fatalf("terminal after the commit preview: %d %s", w.Code, w.Body)
	}
	if _, err := os.Stat(wt); !os.IsNotExist(err) {
		t.Errorf("the commit preview's worktree is still there: %v", err)
	}
	if w := do(t, h, "DELETE", "/api/projects/"+p.ID+"/try", ""); w.Code != http.StatusNoContent {
		t.Fatalf("stop: %d %s", w.Code, w.Body)
	}
}

// The commit preview's script announces each step and stops when the
// setup fails, saying so; it quotes what it prints.
func TestTryWebScript(t *testing.T) {
	parallel(t)

	got := tryWebScript(model.Project{SetupCommand: "npm ci", RunCommand: "npm run dev"}, []string{"· copied it's.env"})
	for _, want := range []string{`printf '%s\n' '· copied it'\''s.env'`, `printf '%s\n' '▶ setup: npm ci'`, "(\nnpm ci\n) || {", `printf '%s\n' '▶ run: npm run dev'`, "\nnpm run dev\n"} {
		if !strings.Contains(got, want) {
			t.Errorf("script lacks %q:\n%s", want, got)
		}
	}
	if s := tryWebScript(model.Project{RunCommand: "serve"}, nil); strings.Contains(s, "setup") {
		t.Errorf("a setup step without a setup command:\n%s", s)
	}
	if err := webTryAllowed(model.Project{RunCommand: "serve", HeldCommands: map[string]string{model.CmdRun: "held: set by bob"}}); err == nil || !strings.Contains(err.Error(), "held") {
		t.Errorf("a held run command: %v", err)
	}
	if err := webTryAllowed(model.Project{}); err != preview.ErrNoRunCommand {
		t.Errorf("no run command: %v", err)
	}
}

// A runner's "no session" read before the session was started again (Update
// restarts it on the same runner) doesn't make the hub forget the new one:
// it could no longer stop it.
func TestTrySessionsForgetOnlyTheRecordItRead(t *testing.T) {
	var ts trySessions
	ts.set("p", "r1")
	_, stale := ts.lookup("p")
	ts.set("p", "r1") // started again meanwhile
	ts.forget("p", stale)
	if got := ts.get("p"); got != "r1" {
		t.Fatalf("after a stale forget: %q, want r1", got)
	}
	_, gen := ts.lookup("p")
	ts.forget("p", gen)
	if got := ts.get("p"); got != "" {
		t.Fatalf("after forget: %q, want none", got)
	}
}
