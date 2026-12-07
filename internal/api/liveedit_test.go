package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/klahr/dash/internal/agent"
	"github.com/klahr/dash/internal/auth"
	"github.com/klahr/dash/internal/dispatch"
	"github.com/klahr/dash/internal/model"
	"github.com/klahr/dash/internal/peer"
	"github.com/klahr/dash/internal/preview"
	"github.com/klahr/dash/internal/runner"
	"github.com/klahr/dash/internal/scan"
	"github.com/klahr/dash/internal/store"
	"github.com/klahr/dash/internal/tunnel"
)

// fakeEditor stands in for Claude Code in edit runs: it writes css into
// style.css of the run's directory (after gate, when set), and keeps the
// requests it was given.
type fakeEditor struct {
	mu   sync.Mutex
	reqs []agent.ExecRequest
	css  string
	gate chan struct{}
}

func (f *fakeEditor) Run(ctx context.Context, req agent.ExecRequest, emit func(model.RunEvent)) (agent.ExecResult, error) {
	f.mu.Lock()
	f.reqs = append(f.reqs, req)
	css, gate := f.css, f.gate
	f.mu.Unlock()
	if gate != nil {
		select {
		case <-gate:
		case <-ctx.Done():
			return agent.ExecResult{}, ctx.Err()
		}
	}
	emit(model.RunEvent{Kind: "tool_use", Tool: "Edit", Input: json.RawMessage(`{"file_path":"style.css"}`)})
	if err := os.WriteFile(filepath.Join(req.Dir, "style.css"), []byte(css), 0o644); err != nil {
		return agent.ExecResult{}, err
	}
	return agent.ExecResult{Result: "Made the button " + css + " in style.css."}, nil
}

func (f *fakeEditor) set(css string, gate chan struct{}) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.css, f.gate = css, gate
}

func (f *fakeEditor) last() agent.ExecRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.reqs[len(f.reqs)-1]
}

// commitFile commits name with content to the remote's main.
func commitFile(t *testing.T, remote, name, content string) string {
	t.Helper()
	if err := os.WriteFile(filepath.Join(remote, name), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	gitIn(t, remote, "add", name)
	gitIn(t, remote, "commit", "-q", "-m", "change "+name)
	return gitIn(t, remote, "rev-parse", "HEAD")
}

// The live-edit loop of a commit preview, through the hub: ask, see the
// change, undo, ask again, see the diff, commit as a task in Review whose
// branch is the change rebased onto the default branch's tip (and with a
// conflict, the task says so). Only someone who may create tasks in the
// project, on their own runner, may ask; the run is confined to the
// preview's worktree.
func TestLiveEditCommitPreviewThroughTheHub(t *testing.T) {
	slow(t)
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
	ed := &fakeEditor{}
	rs.LiveExec = ed
	client := &tunnel.Client{Creds: creds, Handler: runnerAPI, MinBackoff: 20 * time.Millisecond, MaxBackoff: 50 * time.Millisecond}
	go func() { _ = client.Run(ctx) }()
	eventually(t, "the runner to come online", func() bool { r, _ := rh.Get(creds.ID); return r.Online })
	if err := tunnel.Report(ctx, creds, dispatch.Report{Terminals: true}); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the runner's report", func() bool { r, _ := rh.Get(creds.ID); return r.Reported != nil && r.Reported.Terminals })
	hub.Previews = preview.New(nil, hub.Hub, raw(hub), "preview.dash.test")
	hub.Previews.Remote = rh

	commitFile(t, remote, "app.js", "line 1\nline 2\n")
	commitFile(t, remote, "style.css", "button { color: red; }\n")
	p, err := raw(hub).CreateProject(model.Project{Name: "web", OrgID: owner.Org, RemoteURL: remote, DefaultBranch: "main",
		RunsOn: []string{"any"}, RunCommand: "echo serving; sleep 30"})
	if err != nil {
		t.Fatal(err)
	}
	as := func(uid, org int64) http.Handler {
		sess := sessionOf(t, hub, uid, org)
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			hub.mux().ServeHTTP(w, r.WithContext(auth.WithSession(r.Context(), sess)))
		})
	}
	h := as(owner.User, owner.Org)
	live := "/api/projects/" + p.ID + "/try/live"
	status := func() liveStatus {
		t.Helper()
		w := do(t, h, "GET", live, "")
		var st liveStatus
		if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &st) != nil {
			t.Fatalf("live status: %d %s", w.Code, w.Body)
		}
		return st
	}
	idle := func() liveStatus {
		t.Helper()
		var st liveStatus
		eventually(t, "the edit to finish", func() bool { st = status(); return !st.Running })
		return st
	}

	// No preview yet: nothing to edit.
	if w := do(t, h, "POST", live+"/ask", `{"instruction":"x"}`); w.Code != http.StatusNotFound {
		t.Fatalf("ask without a preview: %d %s", w.Code, w.Body)
	}
	w := do(t, h, "POST", "/api/projects/"+p.ID+"/try", `{"kind":"web"}`)
	var sess model.TrySession
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &sess) != nil {
		t.Fatalf("start the preview: %d %s", w.Code, w.Body)
	}
	dir, ok := rs.Previews.TryDir(p.ID)
	if !ok {
		t.Fatal("no worktree on the runner")
	}
	css := func() string { b, _ := os.ReadFile(filepath.Join(dir, "style.css")); return string(b) }
	// The setup's output, before any edit, isn't a change.
	if err := os.WriteFile(filepath.Join(dir, "build.out"), []byte("built"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Who may ask: a member of another org doesn't see the project; a member
	// who isn't the runner's owner can't run Claude on it; a planner can't.
	two, err := hub.Auth.Accounts().CreateOrg(owner.User, "Two")
	if err != nil {
		t.Fatal(err)
	}
	if w := do(t, as(member(t, hub, two.ID, "eve", store.RoleMember), two.ID), "POST", live+"/ask", `{"instruction":"x"}`); w.Code != http.StatusNotFound {
		t.Errorf("ask from another org: %d %s", w.Code, w.Body)
	}
	bob := member(t, hub, owner.Org, "bob", store.RoleMember)
	if w := do(t, as(bob, owner.Org), "POST", live+"/ask", `{"instruction":"x"}`); w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "owner") {
		t.Errorf("ask on another member's runner: %d %s", w.Code, w.Body)
	}
	if w := do(t, as(bob, owner.Org), "GET", live, ""); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"why"`) {
		t.Errorf("status for another member: %d %s", w.Code, w.Body)
	}
	if w := do(t, h, "POST", live+"/ask", `{"instruction":"   "}`); w.Code != http.StatusBadRequest {
		t.Errorf("empty ask: %d %s", w.Code, w.Body)
	}
	if w := do(t, h, "POST", live+"/frobnicate", `{}`); w.Code != http.StatusBadRequest {
		t.Errorf("unknown op: %d %s", w.Code, w.Body)
	}

	// Ask: the run is in the preview's worktree, confined to it, unattended,
	// on the small model; one at a time.
	gate := make(chan struct{})
	ed.set("button { color: green; }\n", gate)
	if w := do(t, h, "POST", live+"/ask", `{"instruction":"make the button green","path":"/settings"}`); w.Code != http.StatusOK {
		t.Fatalf("ask: %d %s", w.Code, w.Body)
	}
	if st := status(); !st.Running || st.Instruction != "make the button green" {
		t.Fatalf("while running: %+v", st)
	}
	if w := do(t, h, "POST", live+"/ask", `{"instruction":"and blue"}`); w.Code != http.StatusConflict {
		t.Errorf("a second ask while one runs: %d %s", w.Code, w.Body)
	}
	if w := do(t, h, "POST", live+"/commit", `{}`); w.Code != http.StatusConflict {
		t.Errorf("commit while one runs: %d %s", w.Code, w.Body)
	}
	close(gate)
	st := idle()
	req := ed.last()
	if req.Dir != dir || !req.Unattended || req.Model != "haiku" || !strings.Contains(req.Prompt, "make the button green") || !strings.Contains(req.Prompt, "/settings") {
		t.Errorf("edit run: dir %q unattended %v model %q prompt %q", req.Dir, req.Unattended, req.Model, req.Prompt)
	}
	var confined []string // the rules that keep a file tool in the worktree, in the rule builder's path form
	for _, tool := range []string{"Read", "Grep", "Glob", "Edit", "MultiEdit", "Write"} {
		confined = append(confined, scan.PathRules(tool, dir)...)
	}
	for _, rule := range req.AllowedTools {
		if !slices.Contains(confined, rule) && !(strings.HasPrefix(rule, "Read(/") && strings.Contains(rule, "drawing")) {
			t.Errorf("allowed tool not confined to the worktree: %s", rule)
		}
	}
	if !slices.Contains(req.DeniedTools, "Bash") || !slices.Contains(req.DeniedTools, "WebFetch") {
		t.Errorf("denied tools: %v", req.DeniedTools)
	}
	if !slices.Equal(st.Files, []string{"style.css"}) || st.Last == nil || !strings.Contains(st.Last.Reply, "green") || css() != "button { color: green; }\n" {
		t.Fatalf("after the edit: %+v, css %q", st, css())
	}

	// Undo, and ask again.
	if w := do(t, h, "POST", live+"/undo", `{}`); w.Code != http.StatusOK || css() != "button { color: red; }\n" {
		t.Fatalf("undo: %d %s, css %q", w.Code, w.Body, css())
	}
	if st := status(); len(st.Files) != 0 || len(st.Turns) != 0 {
		t.Fatalf("after undo: %+v", st)
	}
	ed.set("button { color: green; }\n", nil)
	if w := do(t, h, "POST", live+"/ask", `{"instruction":"make it green after all"}`); w.Code != http.StatusOK {
		t.Fatalf("ask again: %d %s", w.Code, w.Body)
	}
	idle()
	if w := do(t, h, "GET", live+"/diff", ""); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "+button { color: green; }") || strings.Contains(w.Body.String(), "build.out") {
		t.Fatalf("diff: %d %s", w.Code, w.Body)
	}

	// The commit preview isn't reaped while the edits are there.
	if !rs.live().Edited(ctx, TryLiveKey(p.ID)) {
		t.Error("the edited worktree isn't kept")
	}

	// main moves on elsewhere: Commit… rebases onto it cleanly.
	mainTip := commitFile(t, remote, "app.js", "line 1\nline 2 on main\n")
	w = do(t, h, "POST", live+"/commit", `{"title":"Green button"}`)
	var task model.Todo
	if w.Code != http.StatusCreated || json.Unmarshal(w.Body.Bytes(), &task) != nil {
		t.Fatalf("commit: %d %s", w.Code, w.Body)
	}
	if task.Title != "Green button" || task.RunOn != creds.ID || task.LiveCommit == "" || len(task.LiveConflicts) != 0 ||
		!strings.Contains(task.Prompt, "make it green after all") || !strings.Contains(task.Prompt, "+button { color: green; }") ||
		task.Status != model.StatusQueued || !slices.Contains(task.Tags, "live-edit") {
		t.Fatalf("task: %+v", task)
	}
	rp, _ := rs.as(Caller{Org: rs.HubOrg, Machine: true}).hubProject(p.ID)
	if parent := gitIn(t, rp.Path, "rev-parse", task.LiveCommit+"^"); parent != mainTip {
		t.Errorf("the commit's parent is %s, want main's tip %s", parent, mainTip)
	}
	if got := gitIn(t, rp.Path, "show", task.LiveCommit+":app.js"); !strings.Contains(got, "on main") {
		t.Errorf("main's change isn't in the commit: %q", got)
	}
	if files := gitIn(t, rp.Path, "diff", "--name-only", mainTip, task.LiveCommit); files != "style.css" {
		t.Errorf("the commit changes %q, want style.css only", files)
	}
	if st := status(); len(st.Files) != 0 || rs.live().Edited(ctx, TryLiveKey(p.ID)) {
		t.Errorf("committed edits still pending: %+v", st)
	}

	// The same line changed on main: the task is made all the same, with
	// the conflict in its branch and its prompt.
	ed.set("button { color: purple; }\n", nil)
	if w := do(t, h, "POST", live+"/ask", `{"instruction":"purple"}`); w.Code != http.StatusOK {
		t.Fatalf("ask: %d %s", w.Code, w.Body)
	}
	idle()
	commitFile(t, remote, "style.css", "button { color: blue; }\n")
	w = do(t, h, "POST", live+"/commit", `{}`)
	if w.Code != http.StatusCreated || json.Unmarshal(w.Body.Bytes(), &task) != nil {
		t.Fatalf("commit with a conflict: %d %s", w.Code, w.Body)
	}
	if !slices.Equal(task.LiveConflicts, []string{"style.css"}) || !strings.Contains(task.Prompt, "conflict") || task.Title != "purple" {
		t.Fatalf("conflicting task: %+v", task)
	}
	if got := gitIn(t, rp.Path, "show", task.LiveCommit+":style.css"); !strings.Contains(got, "<<<<<<<") {
		t.Errorf("no conflict markers: %q", got)
	}

	// Discard all, and Restart (the server only: the worktree stays).
	ed.set("button { color: pink; }\n", nil)
	do(t, h, "POST", live+"/ask", `{"instruction":"pink"}`)
	idle()
	if w := do(t, h, "POST", live+"/discard", `{}`); w.Code != http.StatusOK || css() != "button { color: purple; }\n" {
		t.Fatalf("discard: %d %s css %q", w.Code, w.Body, css())
	}
	if w := do(t, h, "POST", live+"/undo", `{}`); w.Code != http.StatusConflict {
		t.Errorf("undo with nothing: %d %s", w.Code, w.Body)
	}
	before, _ := rs.Previews.Try(p.ID)
	if w := do(t, h, "POST", live+"/restart", `{}`); w.Code != http.StatusOK {
		t.Fatalf("restart: %d %s", w.Code, w.Body)
	}
	after, _ := rs.Previews.Try(p.ID)
	if after.ProcessID == before.ProcessID || css() != "button { color: purple; }\n" {
		t.Errorf("restart: process %s → %s", before.ProcessID, after.ProcessID)
	}
	if w := do(t, h, "DELETE", "/api/projects/"+p.ID+"/try", ""); w.Code != http.StatusNoContent {
		t.Fatalf("stop: %d %s", w.Code, w.Body)
	}
}

// The runner's live routes are its hub's, for its owner only, about a
// project linked to it.
func TestRunnerLiveRoutesAreGuarded(t *testing.T) {
	parallel(t)

	s, h, _ := runnerSide(t, 7)
	s.Procs = runner.NewManager(s.Hub)
	s.Previews = preview.New(s.Procs, s.Hub, raw(s), "")
	s.HubUser = 5
	for _, c := range []struct {
		method, path, user, want string
	}{
		{"POST", "/api/hub/projects/hub-p1/try/live/ask", "", "only for its owner"},
		{"POST", "/api/hub/projects/hub-p1/try/live/ask", "6", "who registered it"},
		{"POST", "/api/todos/t1/live/ask", "6", "who registered it"},
		{"GET", "/api/hub/projects/hub-p1/try/live", "6", "who registered it"},
		{"POST", "/api/hub/projects/hub-p1/try/live/ask", "5", "isn't linked"},
	} {
		r := httptest.NewRequest(c.method, c.path, strings.NewReader(`{"instruction":"x"}`))
		if c.user != "" {
			r.Header.Set(tunnel.UserHeader, c.user)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), c.want) {
			t.Errorf("%s %s for %q: %d %s, want 403 %q", c.method, c.path, c.user, w.Code, w.Body, c.want)
		}
	}
	// Not through the runner's own dashboard.
	w := httptest.NewRecorder()
	s.mux().ServeHTTP(w, asOwner(t, s, httptest.NewRequest("POST", "/api/hub/projects/hub-p1/try/live/ask", strings.NewReader(`{}`))))
	if w.Code != http.StatusForbidden {
		t.Errorf("live edit not from the hub: %d %s", w.Code, w.Body)
	}
}

// Who may start a live edit on the hub: a person who can create tasks.
func TestMayLiveEdit(t *testing.T) {
	parallel(t)
	s, _, _ := boardServer(t)
	for _, c := range []struct {
		name string
		c    Caller
		ok   bool
	}{
		{"member", Caller{User: 1, Org: 1}, true},
		{"planner", Caller{User: 1, Org: 1, Planner: true}, false},
		{"Claude with the board's tools", Caller{User: 1, Org: 1, Agent: true}, false},
		{"Dash itself", Caller{Org: 1}, false},
	} {
		if err := s.as(c.c).mayLiveEdit(); (err == nil) != c.ok {
			t.Errorf("%s: %v, want ok %v", c.name, err, c.ok)
		}
	}
}

// An edit run's tools: the file tools on the worktree only, the pictures
// readable, no shell or web.
func TestLiveExecRequest(t *testing.T) {
	parallel(t)
	dir := filepath.Join(t.TempDir(), "wt")
	pic := "/tmp/pics/drawing-1.png"
	req := liveExecRequest(dir, "p", "haiku", []string{pic})
	if !req.Unattended || req.Dir != dir || req.Model != "haiku" || req.MaxTurns == 0 || !slices.Equal(req.AddDirs, []string{filepath.Dir(pic)}) {
		t.Fatalf("request: %+v", req)
	}
	for _, tool := range []string{"Edit", "Write", "Read"} {
		if !slices.Contains(req.AllowedTools, scan.PathRules(tool, dir)[0]) { // the rule builder's path form
			t.Errorf("%s isn't confined to the worktree: %v", tool, req.AllowedTools)
		}
		if slices.Contains(req.AllowedTools, tool) {
			t.Errorf("%s allowed everywhere", tool)
		}
	}
	if !slices.Contains(req.AllowedTools, "Read(//tmp/pics/drawing-1.png)") {
		t.Errorf("the picture isn't readable: %v", req.AllowedTools)
	}
	for _, tool := range []string{"Bash", "WebFetch", "WebSearch", "Task"} {
		if !slices.Contains(req.DeniedTools, tool) {
			t.Errorf("%s not denied", tool)
		}
	}
}

// The limits on what a live edit may be asked: an instruction, not too
// long, a few pictures, each an image and not too large. A refused ask
// never starts a run, on a Dash without runners (the task's route), on the
// hub (liveAskFor) and on a runner sent pictures by its hub (startLiveEdit),
// and leaves no picture folder behind.
func TestLiveEditRefusesWhatItCantRun(t *testing.T) {
	rr := newReleaseRepo(t, "")
	rr.s.UploadRoot = t.TempDir()
	wt := filepath.Join(t.TempDir(), "wt")
	rgit(t, rr.repo, "worktree", "add", "-q", "-b", "dash/todo-1", wt, "main")
	ed := &fakeEditor{css: "green\n"}
	rr.s.LiveExec = ed
	td, err := raw(rr.s).CreateTodo(model.Todo{ProjectID: rr.p.ID, Title: "t", Prompt: "p",
		Worktree: &model.Worktree{Path: wt, Branch: "dash/todo-1", BaseBranch: "main"}})
	if err != nil {
		t.Fatal(err)
	}
	for _, st := range []model.TodoStatus{model.StatusQueued, model.StatusInProgress, model.StatusReview} {
		if _, err := raw(rr.s).UpdateTodo(td.ID, func(x *model.Todo) error { x.Status = st; return nil }); err != nil {
			t.Fatal(err)
		}
	}
	upload := func(name, body string) model.Attachment {
		t.Helper()
		w := send(rr.owner, "POST", "/api/uploads?name="+name, body)
		var a model.Attachment
		if w.Code != http.StatusCreated || json.Unmarshal(w.Body.Bytes(), &a) != nil {
			t.Fatalf("upload %s: %d %s", name, w.Code, w.Body)
		}
		return a
	}
	text := upload("notes.txt", "not a picture")
	ids := func(n int) []string {
		out := make([]string, n)
		for i := range out {
			out[i] = text.ID
		}
		return out
	}
	body := func(instruction string, atts []string) string {
		b, _ := json.Marshal(liveAsk{Instruction: instruction, Attachments: atts})
		return string(b)
	}
	cases := []struct {
		name, body, want string
	}{
		{"blank", body("  ", nil), "say what to change"},
		{"too long", body(strings.Repeat("x", maxLiveInstruction+1), nil), "keep the request under"},
		{"too many pictures", body("x", ids(maxLivePictures+1)), "at most"},
		{"not a picture", body("x", ids(1)), "isn't a picture"},
		{"unknown upload", body("x", []string{"0123456789ab"}), "unknown attachment"},
	}
	live := "/api/todos/" + td.ID + "/live/ask"
	for _, c := range cases {
		if w := send(rr.owner, "POST", live, c.body); w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), c.want) {
			t.Errorf("%s, on a Dash without runners: %d %s, want 400 %q", c.name, w.Code, w.Body, c.want)
		}
	}

	// The hub reads the ask the same way before sending it to a runner.
	owner := testOwner(t, rr.s)
	sv := rr.s.as(Caller{User: owner.User, Org: owner.Org})
	for _, c := range cases {
		r := httptest.NewRequest("POST", live, strings.NewReader(c.body))
		r.Header.Set("Content-Type", "application/json")
		if _, err := sv.liveAskFor(r, rr.p); !errors.Is(err, errBadRequest) || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s, on the hub: %v, want %q", c.name, err, c.want)
		}
	}
	// The hub sends the runner the pictures and not their ids, so the
	// runner, counting both, takes as many as the hub did.
	png := upload("shot.png", "\x89PNG\r\n\x1a\n")
	full := make([]string, maxLivePictures)
	for i := range full {
		full[i] = png.ID
	}
	r := httptest.NewRequest("POST", live, strings.NewReader(body("x", full)))
	r.Header.Set("Content-Type", "application/json")
	if req, err := sv.liveAskFor(r, rr.p); err != nil || len(req.Pictures) != maxLivePictures || len(req.Attachments) != 0 {
		t.Errorf("the most pictures, on the hub: %d pictures, %d ids, %v", len(req.Pictures), len(req.Attachments), err)
	} else if err := checkLiveAsk(&req); err != nil {
		t.Errorf("the most pictures, on the runner: %v", err)
	}
	long := liveAsk{Instruction: strings.Repeat("x", maxLiveInstruction+1)}
	if err := rr.s.startLiveEdit(context.Background(), liveTarget{p: rr.p}, long); err == nil || !strings.Contains(err.Error(), "live edits are for small changes") {
		t.Errorf("too long, on the runner: %v", err)
	}
	if err := livePictureOK(model.Attachment{Name: "huge.png", Type: "image/png", Size: maxLivePicture + 1}); !errors.Is(err, errBadRequest) {
		t.Errorf("a picture too large: %v", err)
	}
	if err := livePictureOK(model.Attachment{Name: "ok.png", Type: "image/png", Size: maxLivePicture}); err != nil {
		t.Errorf("a picture of the largest size: %v", err)
	}

	// A runner sent a picture too large by its hub: refused, its folder
	// gone (found by the first picture, written before the second is
	// refused: other tests may have folders of their own there).
	tg := liveTarget{key: todoLiveKey(td.ID), p: rr.p, dir: wt, restart: func(bool) error { return nil }}
	marker := []byte("png of " + t.Name() + " " + td.ID)
	pics := []livePicture{{ID: "a", Name: "a.png", Data: marker}, {ID: "b", Name: "b.png", Data: make([]byte, maxLivePicture+1)}}
	if err := rr.s.startLiveEdit(context.Background(), tg, liveAsk{Instruction: "x", Pictures: pics}); !errors.Is(err, errBadRequest) || !strings.Contains(err.Error(), "too large") {
		t.Errorf("a picture too large from the hub: %v", err)
	}
	if err := rr.s.startLiveEdit(context.Background(), tg, liveAsk{Instruction: "x", Pictures: make([]livePicture, maxLivePictures), Attachments: []string{"x"}}); !errors.Is(err, errBadRequest) {
		t.Errorf("too many pictures and attachments from the hub: %v", err)
	}
	left, _ := filepath.Glob(filepath.Join(os.TempDir(), "dash-live-pics-*", "drawing-1.png"))
	for _, f := range left {
		if b, _ := os.ReadFile(f); string(b) == string(marker) {
			t.Errorf("the refused pictures' folder is left behind: %s", filepath.Dir(f))
		}
	}

	ed.mu.Lock()
	defer ed.mu.Unlock()
	if len(ed.reqs) != 0 {
		t.Errorf("a refused ask ran Claude %d times", len(ed.reqs))
	}
}

// A task preview's live edits, on a Dash without runners: the run is in
// the task's worktree, and Commit adds a commit to its branch, with the
// task's review figures following. A task that isn't in Review refuses.
func TestLiveEditTaskPreviewCommitsToItsBranch(t *testing.T) {
	rr := newReleaseRepo(t, "")
	writeRepoFile(t, rr.repo, "style.css", "red\n")
	rgit(t, rr.repo, "add", "-A")
	rgit(t, rr.repo, "commit", "-q", "-m", "style")
	wt := filepath.Join(t.TempDir(), "wt")
	rgit(t, rr.repo, "worktree", "add", "-q", "-b", "dash/todo-1", wt, "main")
	writeRepoFile(t, wt, "app.js", "x\n")
	rgit(t, wt, "add", "-A")
	rgit(t, wt, "commit", "-q", "-m", "Claude's work")
	ed := &fakeEditor{css: "green\n"}
	rr.s.LiveExec = ed
	td, err := raw(rr.s).CreateTodo(model.Todo{ProjectID: rr.p.ID, Title: "t", Prompt: "p",
		Worktree: &model.Worktree{Path: wt, Branch: "dash/todo-1", BaseBranch: "main"}})
	if err != nil {
		t.Fatal(err)
	}
	live := "/api/todos/" + td.ID + "/live"
	if w := send(rr.owner, "POST", live+"/ask", `{"instruction":"green"}`); w.Code != http.StatusForbidden {
		t.Fatalf("ask on a draft: %d %s", w.Code, w.Body)
	}
	for _, st := range []model.TodoStatus{model.StatusQueued, model.StatusInProgress, model.StatusReview} {
		if _, err := raw(rr.s).UpdateTodo(td.ID, func(x *model.Todo) error { x.Status = st; return nil }); err != nil {
			t.Fatal(err)
		}
	}
	if w := send(rr.owner, "POST", live+"/ask", `{"instruction":"make it green"}`); w.Code != http.StatusOK {
		t.Fatalf("ask: %d %s", w.Code, w.Body)
	}
	var st liveStatus
	eventually(t, "the edit", func() bool {
		w := send(rr.owner, "GET", live, "")
		return json.Unmarshal(w.Body.Bytes(), &st) == nil && !st.Running && len(st.Files) == 1
	})
	if ed.last().Dir != wt {
		t.Fatalf("ran in %q, want the task's worktree %q", ed.last().Dir, wt)
	}
	head := rgit(t, wt, "rev-parse", "HEAD")
	w := send(rr.owner, "POST", live+"/commit", `{"title":"Green"}`)
	var got model.Todo
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &got) != nil {
		t.Fatalf("commit: %d %s", w.Code, w.Body)
	}
	if parent := rgit(t, wt, "rev-parse", "HEAD^"); parent != head {
		t.Errorf("the commit isn't on the task's branch: parent %s, want %s", parent, head)
	}
	if msg := rgit(t, wt, "log", "-1", "--format=%B"); !strings.HasPrefix(msg, "Green") || !strings.Contains(msg, "make it green") {
		t.Errorf("commit message: %q", msg)
	}
	if got.DiffFiles != 2 || got.ReviewHead == "" {
		t.Errorf("review figures: files %d head %q", got.DiffFiles, got.ReviewHead)
	}
	if w := send(rr.owner, "GET", live, ""); !strings.Contains(w.Body.String(), `"files":[]`) {
		t.Errorf("after the commit: %s", w.Body)
	}
}
