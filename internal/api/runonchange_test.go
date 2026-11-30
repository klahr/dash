package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/klahr/dash/internal/billing"
	"github.com/klahr/dash/internal/mcptools"
	"github.com/klahr/dash/internal/model"
)

// runOnFleet is a fleet server whose project runs on every runner, with
// helpers for its two members' tasks: u (u-box) and c (c-box).
type runOnFleet struct {
	*fleetServer
	uID, cID int64 // u's and c's user ids
}

func newRunOnFleet(t *testing.T) *runOnFleet {
	t.Helper()
	f := &runOnFleet{fleetServer: newFleetServer(t)}
	if _, err := raw(f.s).UpdateProject(f.web.ID, func(x *model.Project) error { x.RunsOn = []string{model.LabelAny}; return nil }); err != nil {
		t.Fatal(err)
	}
	for name, id := range map[string]*int64{"u-box": &f.uID, "c-box": &f.cID} {
		r, ok := f.rh.Get(f.ids[name])
		if !ok || r.OwnerID() == 0 {
			t.Fatalf("runner %s has no owner", name)
		}
		*id = r.OwnerID()
	}
	return f
}

func (f *runOnFleet) draft(t *testing.T, createdBy int64) model.Todo {
	t.Helper()
	td, err := raw(f.s).CreateTodo(model.Todo{ProjectID: f.web.ID, Title: "t", Prompt: "p", CreatedBy: createdBy})
	if err != nil {
		t.Fatal(err)
	}
	return td
}

func (f *runOnFleet) get(t *testing.T, id string) model.Todo {
	t.Helper()
	td, err := raw(f.s).GetTodo(id)
	if err != nil {
		t.Fatal(err)
	}
	return td
}

// pick has c set td's runner.
func (f *runOnFleet) pick(t *testing.T, td model.Todo, runner string) model.Todo {
	t.Helper()
	id := ""
	if runner != "" {
		id = f.ids[runner]
	}
	if w := send(f.fleetServer.c, "PATCH", "/api/todos/"+td.ID, `{"run_on":"`+id+`"}`); w.Code != http.StatusOK {
		t.Fatalf("c picks %q: %d %s", runner, w.Code, w.Body)
	}
	return f.get(t, td.ID)
}

// wantCleared checks that td went back to Any with a note naming c-box and
// whose task it is now.
func wantCleared(t *testing.T, what string, td model.Todo, whose string) {
	t.Helper()
	want := "Runner set back to Any: c-box is c's runner and only takes c's tasks; this task is now " + whose + "."
	if td.RunOn != "" || td.RunOnNote != want {
		t.Errorf("%s: run_on %q, note %q, want %q", what, td.RunOn, td.RunOnNote, want)
	}
}

// 1–3. Whenever a task's owners change, its runner is checked again: one
// that doesn't take it now goes back to Any with a note, and the action
// that changed the owners isn't refused. Edits to a draft change nothing.
func TestRunOnRecheckedWhenOwnersChange(t *testing.T) {
	parallel(t)
	f := newRunOnFleet(t)

	// 1. c owns a draft Dash made by picking c-box; u queues it.
	dash := f.pick(t, f.draft(t, 0), "c-box")
	if dash.RunBy != f.cID || dash.RunOn != f.ids["c-box"] {
		t.Fatalf("c's pick: %+v", dash)
	}
	if w := send(f.fleetServer.u, "POST", "/api/todos/"+dash.ID+"/enqueue", ""); w.Code != http.StatusOK {
		t.Fatalf("u queues: %d %s", w.Code, w.Body)
	}
	got := f.get(t, dash.ID)
	if got.Status != model.StatusQueued || got.RunBy != f.uID {
		t.Errorf("u queued it: %s run_by %d", got.Status, got.RunBy)
	}
	wantCleared(t, "u queues c's picked draft", got, "u's")

	// c's own draft that u queues is both of theirs.
	mine := f.pick(t, f.draft(t, f.cID), "c-box")
	if w := send(f.fleetServer.u, "POST", "/api/todos/"+mine.ID+"/enqueue", ""); w.Code != http.StatusOK {
		t.Fatalf("u queues: %d %s", w.Code, w.Body)
	}
	wantCleared(t, "u queues c's draft", f.get(t, mine.ID), "c's and u's")
	// The note shows on the task in the API.
	var view map[string]any
	if w := send(f.fleetServer.c, "GET", "/api/todos/"+mine.ID, ""); w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &view) != nil ||
		!strings.Contains(view["run_on_note"].(string), "c-box") {
		t.Errorf("the task's note in the API: %d %s", w.Code, w.Body)
	}
	// Picking a runner again clears the note.
	if got := f.pick(t, mine, ""); got.RunOnNote != "" {
		t.Errorf("note after picking Any: %q", got.RunOnNote)
	}

	// c queueing their own keeps the runner.
	own := f.pick(t, f.draft(t, f.cID), "c-box")
	if w := send(f.fleetServer.c, "POST", "/api/todos/"+own.ID+"/enqueue", ""); w.Code != http.StatusOK {
		t.Fatalf("c queues: %d %s", w.Code, w.Body)
	}
	if got := f.get(t, own.ID); got.RunOn != f.ids["c-box"] || got.RunOnNote != "" {
		t.Errorf("c queues their own: %+v", got)
	}

	// 2. Retry (queueing a failed task) and Resume by u.
	failed := f.pick(t, f.draft(t, f.cID), "c-box")
	for _, st := range []model.TodoStatus{model.StatusQueued, model.StatusInProgress, model.StatusFailed} {
		if _, err := raw(f.s).UpdateTodo(failed.ID, func(x *model.Todo) error { x.Status = st; return nil }); err != nil {
			t.Fatal(err)
		}
	}
	if w := send(f.fleetServer.u, "POST", "/api/todos/"+failed.ID+"/enqueue", ""); w.Code != http.StatusOK {
		t.Fatalf("u retries: %d %s", w.Code, w.Body)
	}
	wantCleared(t, "u retries", f.get(t, failed.ID), "c's and u's")

	paused := f.pick(t, f.draft(t, f.cID), "c-box")
	if _, err := raw(f.s).UpdateTodo(paused.ID, func(x *model.Todo) error { x.Status, x.Paused = model.StatusQueued, true; return nil }); err != nil {
		t.Fatal(err)
	}
	// Resuming as u (the test server's queue engine can't run here: this
	// is the change resumeTodo and the engine make, as u).
	org, _ := raw(f.s).ProjectOrg(f.web.ID)
	if _, err := f.s.as(Caller{User: f.uID, Org: org}).data.UpdateTodo(paused.ID, func(x *model.Todo) error { x.Paused = false; return nil }); err != nil {
		t.Fatal(err)
	}
	wantCleared(t, "u resumes", f.get(t, paused.ID), "c's and u's")

	// 3. u fixing a typo in c's draft doesn't take it over.
	typo := f.pick(t, f.draft(t, f.cID), "c-box")
	if w := send(f.fleetServer.u, "PATCH", "/api/todos/"+typo.ID, `{"title":"fixed","prompt":"p2"}`); w.Code != http.StatusOK {
		t.Fatalf("u edits: %d %s", w.Code, w.Body)
	}
	if got := f.get(t, typo.ID); got.RunBy != 0 || got.RunOn != f.ids["c-box"] || got.Title != "fixed" {
		t.Errorf("u edits c's draft: run_by %d run_on %q", got.RunBy, got.RunOn)
	}
	// Nor in a draft Dash made that c picked a runner for.
	picked := f.pick(t, f.draft(t, 0), "c-box")
	if w := send(f.fleetServer.u, "PATCH", "/api/todos/"+picked.ID, `{"title":"fixed"}`); w.Code != http.StatusOK {
		t.Fatalf("u edits: %d %s", w.Code, w.Body)
	}
	if got := f.get(t, picked.ID); got.RunBy != f.cID || got.RunOn != f.ids["c-box"] {
		t.Errorf("u edits c's picked draft: run_by %d run_on %q", got.RunBy, got.RunOn)
	}
}

// 4. A duplicate is its duplicator's: its runner is checked against them.
func TestDuplicateChecksItsRunner(t *testing.T) {
	parallel(t)
	f := newRunOnFleet(t)
	src := f.pick(t, f.draft(t, f.cID), "c-box")
	var cp model.Todo
	if w := send(f.fleetServer.u, "POST", "/api/todos/"+src.ID+"/duplicate", ""); w.Code != http.StatusCreated || json.Unmarshal(w.Body.Bytes(), &cp) != nil {
		t.Fatalf("u duplicates: %d %s", w.Code, w.Body)
	}
	if cp.CreatedBy != f.uID {
		t.Errorf("copy's creator %d", cp.CreatedBy)
	}
	wantCleared(t, "u's copy", cp, "u's")
	cp = model.Todo{}
	if w := send(f.fleetServer.c, "POST", "/api/todos/"+src.ID+"/duplicate", ""); w.Code != http.StatusCreated || json.Unmarshal(w.Body.Bytes(), &cp) != nil {
		t.Fatalf("c duplicates: %d %s", w.Code, w.Body)
	}
	if cp.RunOn != f.ids["c-box"] || cp.RunOnNote != "" {
		t.Errorf("c's copy: run_on %q note %q", cp.RunOn, cp.RunOnNote)
	}
}

// 5. Removing a member sets the tasks on their runners back to Any.
func TestRemovedMembersRunnerIsCleared(t *testing.T) {
	parallel(t)
	f := newRunOnFleet(t)
	draft := f.pick(t, f.draft(t, f.cID), "c-box")
	dash := f.pick(t, f.draft(t, 0), "c-box")
	org, _ := raw(f.s).ProjectOrg(f.web.ID)
	if err := raw(f.s).Accounts().RemoveMember(f.uID, org, f.cID); err != nil {
		t.Fatal(err)
	}
	for _, td := range []model.Todo{draft, dash} {
		got := f.get(t, td.ID)
		if got.RunOn != "" || got.RunOnNote != "Runner set back to Any: c-box is c's runner, and c left the organization." {
			t.Errorf("task on c-box: run_on %q note %q", got.RunOn, got.RunOnNote)
		}
	}
	// What the picker offers u for c's task now: not c-box, and not u-box
	// (it is c's task still), each saying why.
	ch := f.choices(t, f.uID, draft.ID)
	if c, ok := ch["c-box"]; ok && c.Why == "" {
		t.Errorf("the removed member's runner can be picked: %+v", ch)
	}
	if ch["u-box"].Why == "" || !strings.Contains(ch["u-box"].Why, "this task is c's") {
		t.Errorf("u-box for a removed member's task: %+v", ch["u-box"])
	}
}

// 6. Picking a runner for a draft nobody owned, then Any again, gives it
// back to no one, unless something else made the picker its owner since.
func TestAnyUndoesOwnershipByPicking(t *testing.T) {
	parallel(t)
	f := newRunOnFleet(t)
	td := f.pick(t, f.draft(t, 0), "c-box")
	if td.RunBy != f.cID || !td.RunByPicked {
		t.Fatalf("c's pick: %+v", td)
	}
	if got := f.pick(t, td, ""); got.RunBy != 0 || got.RunByPicked || !slices0(got.WorkFor()) {
		t.Errorf("Any again: run_by %d picked %v", got.RunBy, got.RunByPicked)
	}
	// Picked, then queued and back to Drafts: c started it, so it stays c's.
	td = f.pick(t, f.draft(t, 0), "c-box")
	if w := send(f.fleetServer.c, "POST", "/api/todos/"+td.ID+"/enqueue", ""); w.Code != http.StatusOK {
		t.Fatalf("c queues: %d %s", w.Code, w.Body)
	}
	if _, err := raw(f.s).UpdateTodo(td.ID, func(x *model.Todo) error { x.Status = model.StatusDraft; return nil }); err != nil {
		t.Fatal(err)
	}
	if got := f.pick(t, td, ""); got.RunBy != f.cID {
		t.Errorf("Any after c queued it: run_by %d", got.RunBy)
	}
	// Someone else picking Any doesn't undo c's pick.
	td = f.pick(t, f.draft(t, 0), "c-box")
	if w := send(f.fleetServer.u, "PATCH", "/api/todos/"+td.ID, `{"run_on":""}`); w.Code != http.StatusOK {
		t.Fatalf("u picks Any: %d %s", w.Code, w.Body)
	}
	if got := f.get(t, td.ID); got.RunBy != f.cID {
		t.Errorf("u picks Any: run_by %d", got.RunBy)
	}
}

func slices0(users []int64) bool { return len(users) == 1 && users[0] == 0 }

// choices is what the runner picker offers caller (u or c) for task id ("":
// a new task), by runner name.
func (f *runOnFleet) choices(t *testing.T, caller int64, id string) map[string]runOnChoice {
	t.Helper()
	all := f.choicesOf(t, caller, id)
	out := map[string]runOnChoice{}
	for _, c := range all.Runners {
		out[c.Name] = c
	}
	return out
}

func (f *runOnFleet) choicesOf(t *testing.T, caller int64, id string) runOnChoices {
	t.Helper()
	h := f.fleetServer.c
	if caller == f.uID {
		h = f.fleetServer.u
	}
	path := "/api/projects/" + f.web.ID + "/run-on"
	if id != "" {
		path += "?todo=" + id
	}
	w := send(h, "GET", path, "")
	var out runOnChoices
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &out) != nil {
		t.Fatalf("GET %s: %d %s", path, w.Code, w.Body)
	}
	return out
}

// 7, 8. The runner list the picker gets says, for the viewer and the task,
// which runners the server would take, and why not the others.
func TestRunOnPickerChoices(t *testing.T) {
	parallel(t)
	f := newRunOnFleet(t)
	ok := func(what string, c runOnChoice) {
		t.Helper()
		if c.ID == "" || c.Why != "" || c.Short != "" {
			t.Errorf("%s: %+v", what, c)
		}
	}
	refused := func(what string, c runOnChoice, why, short string) {
		t.Helper()
		if !strings.Contains(c.Why, why) || c.Short != short {
			t.Errorf("%s: %+v, want why ~%q short %q", what, c, why, short)
		}
	}

	// An ownerless draft: c would own it by picking, so c-box, not u-box.
	ch := f.choices(t, f.cID, f.draft(t, 0).ID)
	ok("ownerless draft, c's runner", ch["c-box"])
	refused("ownerless draft, u's runner", ch["u-box"], "u-box is u's runner and only takes u's tasks; this task is yours", "u's: it doesn't take your task")
	// Someone else's task.
	theirs := f.draft(t, f.uID)
	ch = f.choices(t, f.cID, theirs.ID)
	refused("u's task, c's runner", ch["c-box"], "this task is u's. Pick one of u's runners or a shared one.", "yours: it doesn't take u's task")
	ok("u's task, u's runner", ch["u-box"])
	// Your own task, and a new one.
	for _, id := range []string{f.draft(t, f.cID).ID, ""} {
		ch = f.choices(t, f.cID, id)
		ok("c's task, c's runner", ch["c-box"])
		refused("c's task, u's runner", ch["u-box"], "u-box is u's runner", "u's: it doesn't take your task")
	}
	// The list agrees with the server: what it refuses, PATCH refuses.
	if w := send(f.fleetServer.c, "PATCH", "/api/todos/"+theirs.ID, `{"run_on":"`+f.ids["c-box"]+`"}`); w.Code != http.StatusBadRequest {
		t.Errorf("picking a refused runner: %d %s", w.Code, w.Body)
	}

	// A shared runner with an API key takes anyone's.
	reportAuth(t, f.fleetServer, "u-box", keySignIn)
	if err := f.rh.SetShared(f.ids["u-box"], true); err != nil {
		t.Fatal(err)
	}
	ok("shared runner with an API key", f.choices(t, f.cID, f.draft(t, f.cID).ID)["u-box"])
	// 8. Shared, but now signed in with a subscription: the real reason.
	reportAuth(t, f.fleetServer, "u-box", maxSignIn)
	refused("shared runner with a subscription", f.choices(t, f.cID, f.draft(t, f.cID).ID)["u-box"],
		"a subscription is one person's and is never shared", "shared, but signs in with a Claude Max subscription, not an API key")
	if f.choicesOf(t, f.cID, "").Locked != "" {
		t.Error("locked on a writable board")
	}
}

// 7. On a read-only board nothing can be picked: the picker says why,
// rather than offering runners the server then refuses.
func TestRunOnPickerOnReadOnlyBoard(t *testing.T) {
	parallel(t)
	f := newRunOnFleet(t)
	org := f.beta.ID // u and b: an org that needs a subscription
	r, ok := f.rh.Get(f.ids["b-box"])
	if !ok || r.OwnerID() == 0 {
		t.Fatal("b-box has no owner")
	}
	bID := r.OwnerID()
	p, err := raw(f.s).CreateProject(model.Project{Name: "beta", Path: t.TempDir(), DefaultBranch: "main", OrgID: org,
		RemoteURL: "https://github.com/x/web.git", RunsOn: []string{model.LabelAny}})
	if err != nil {
		t.Fatal(err)
	}
	td, err := raw(f.s).CreateTodo(model.Todo{ProjectID: p.ID, Title: "t", Prompt: "p"})
	if err != nil {
		t.Fatal(err)
	}
	sv := f.s.as(Caller{User: bID, Org: org})
	// Writable: b may pick their runner for the ownerless draft.
	if got := sv.choices(p, &td); got.Locked != "" || len(got.Runners) != 1 || got.Runners[0].Why != "" {
		t.Fatalf("writable board: %+v", got)
	}

	now := time.Now()
	b := billing.New(raw(f.s).Accounts(), stripeStub{}, billing.Config{SecretKey: "sk_test", WebhookSecret: "whsec_x", PriceID: "price_x",
		TrialDays: 14, PublicURL: "https://dash.test"})
	b.SetClock(func() time.Time { return now })
	if _, err := b.State(org); err != nil {
		t.Fatal(err)
	}
	now = now.Add(billing.DefaultGrace + time.Minute)
	if !b.ReadOnly(org) {
		t.Fatal("Beta's board isn't read-only")
	}
	f.s.Billing = b
	got := sv.choices(p, &td)
	if got.Locked != "The board is read-only, so the runner can't be changed." {
		t.Errorf("read-only board: %+v", got)
	}
	// The server indeed refuses the pick there.
	if _, err := sv.editTodo(td.ID, mcptools.TodoUpdate{RunOn: ptr(f.ids["b-box"])}, nil); err == nil {
		t.Error("picked a runner on a read-only board")
	}
}
