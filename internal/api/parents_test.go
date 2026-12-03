package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"testing"

	"github.com/klahr/dash/internal/mcptools"
	"github.com/klahr/dash/internal/model"
	"github.com/klahr/dash/internal/store"
)

// The parent task endpoints: create one with drafts in it, list its
// children with their rollup, add and take out a task, queue all, and
// delete it with its tasks or ungroup them.
func TestParentEndpoints(t *testing.T) {
	parallel(t)
	s, _, p := boardServer(t)
	h := loggedIn(t, s.Routes())
	draft := func(title string) string {
		t.Helper()
		w := do(t, h, "POST", "/api/projects/"+p.ID+"/todos", `{"title":"`+title+`","prompt":"do it"}`)
		var td model.Todo
		if err := json.Unmarshal(w.Body.Bytes(), &td); err != nil || w.Code != http.StatusCreated {
			t.Fatalf("create %s: %d %s", title, w.Code, w.Body)
		}
		return td.ID
	}
	get := func(id string) model.Todo {
		t.Helper()
		td, err := raw(s).GetTodo(id)
		if err != nil {
			t.Fatalf("task %s: %v", id, err)
		}
		return td
	}
	a, b, c := draft("Alpha"), draft("Beta"), draft("Gamma")

	// No title, no parent.
	if w := do(t, h, "POST", "/api/projects/"+p.ID+"/parents", `{"title":" "}`); w.Code != http.StatusBadRequest {
		t.Fatalf("untitled parent: %d %s", w.Code, w.Body)
	}
	w := do(t, h, "POST", "/api/projects/"+p.ID+"/parents", `{"title":"Login","prompt":"All about login","ids":["`+a+`","`+b+`"]}`)
	var parent model.Todo
	if err := json.Unmarshal(w.Body.Bytes(), &parent); err != nil || w.Code != http.StatusCreated {
		t.Fatalf("create parent: %d %s", w.Code, w.Body)
	}
	if !parent.IsParent() || parent.Title != "Login" || parent.Prompt != "All about login" {
		t.Fatalf("parent: %+v", parent)
	}

	// A parent can't be queued.
	if w := do(t, h, "POST", "/api/todos/"+parent.ID+"/enqueue", ""); w.Code != http.StatusBadRequest {
		t.Fatalf("queue a parent: %d %s", w.Code, w.Body)
	}
	// Gamma joins through PATCH, as update_todo's parent_id does.
	if w := do(t, h, "PATCH", "/api/todos/"+c, `{"parent_id":"`+parent.ID+`"}`); w.Code != http.StatusOK || get(c).ParentID != parent.ID {
		t.Fatalf("join by PATCH: %d %s", w.Code, w.Body)
	}
	// Beta is queued: the rollup says so.
	if w := do(t, h, "POST", "/api/todos/"+b+"/enqueue", ""); w.Code != http.StatusOK {
		t.Fatalf("queue Beta: %d %s", w.Code, w.Body)
	}
	w = do(t, h, "GET", "/api/todos/"+parent.ID+"/children", "")
	var view ParentView
	if err := json.Unmarshal(w.Body.Bytes(), &view); err != nil || w.Code != http.StatusOK {
		t.Fatalf("children: %d %s", w.Code, w.Body)
	}
	if len(view.Children) != 3 || view.Status.Summary != "2 drafts · 1 queued" || view.Parent.ID != parent.ID {
		t.Fatalf("children view: %+v", view)
	}
	if w := do(t, h, "GET", "/api/todos/"+a+"/children", ""); w.Code != http.StatusBadRequest {
		t.Fatalf("children of a task: %d %s", w.Code, w.Body)
	}

	// Queue all queues the drafts.
	w = do(t, h, "POST", "/api/todos/"+parent.ID+"/queue-all", "")
	var q QueuedAll
	if err := json.Unmarshal(w.Body.Bytes(), &q); err != nil || w.Code != http.StatusOK || len(q.Queued) != 2 {
		t.Fatalf("queue all: %d %s", w.Code, w.Body)
	}
	if get(a).Status != model.StatusQueued || get(c).Status != model.StatusQueued || get(parent.ID).Status != model.StatusDraft {
		t.Fatal("queue all didn't queue the drafts, or queued the parent")
	}
	if !get(parent.ID).Held {
		t.Fatal("queue all didn't hold the parent: its tasks would leave its card")
	}

	// Taking Gamma out: PUT …/parent with "".
	if w := do(t, h, "PUT", "/api/todos/"+c+"/parent", `{"parent_id":""}`); w.Code != http.StatusOK || get(c).ParentID != "" {
		t.Fatalf("take out: %d %s", w.Code, w.Body)
	}

	// Delete with ?children=delete deletes its tasks and the parent.
	for _, id := range []string{a, b} {
		if w := do(t, h, "POST", "/api/todos/"+id+"/cancel", ""); w.Code != http.StatusOK {
			t.Fatalf("back to drafts: %d %s", w.Code, w.Body)
		}
	}
	if w := do(t, h, "DELETE", "/api/todos/"+parent.ID+"?children=delete", ""); w.Code != http.StatusNoContent {
		t.Fatalf("delete all: %d %s", w.Code, w.Body)
	}
	for _, id := range []string{parent.ID, a, b} {
		if _, err := raw(s).GetTodo(id); err == nil {
			t.Errorf("%s survived Delete all", id)
		}
	}
	if get(c).ID != c {
		t.Fatal("Gamma, taken out first, went too")
	}
}

// Group into: a draft dropped onto another makes a parent of both; one
// dropped onto a child joins its parent; deleting a parent without
// ?children ungroups.
func TestGroupIntoAndUngroup(t *testing.T) {
	parallel(t)
	s, _, p := boardServer(t)
	h := loggedIn(t, s.Routes())
	var ids []string
	for _, title := range []string{"One", "Two", "Three"} {
		td, err := raw(s).CreateTodo(model.Todo{ProjectID: p.ID, Title: title})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, td.ID)
	}
	w := do(t, h, "POST", "/api/projects/"+p.ID+"/todos/group-into", `{"ids":["`+ids[0]+`","`+ids[1]+`"]}`)
	var parent model.Todo
	if err := json.Unmarshal(w.Body.Bytes(), &parent); err != nil || w.Code != http.StatusOK || parent.Title != "One" {
		t.Fatalf("group into a new parent: %d %s", w.Code, w.Body)
	}
	if w := do(t, h, "POST", "/api/projects/"+p.ID+"/todos/group-into", `{"ids":["`+ids[2]+`"],"parent_id":"`+parent.ID+`"}`); w.Code != http.StatusOK {
		t.Fatalf("join: %d %s", w.Code, w.Body)
	}
	if kids, _ := raw(s).ForOrg(p.OrgID).Children(parent.ID); len(kids) != 3 {
		t.Fatalf("children: %d", len(kids))
	}
	// Duplicating a child keeps it in the parent; a parent can't be duplicated.
	w = do(t, h, "POST", "/api/todos/"+ids[0]+"/duplicate", "")
	var dup model.Todo
	if err := json.Unmarshal(w.Body.Bytes(), &dup); err != nil || dup.ParentID != parent.ID {
		t.Fatalf("duplicate a child: %d %s", w.Code, w.Body)
	}
	if w := do(t, h, "POST", "/api/todos/"+parent.ID+"/duplicate", ""); w.Code != http.StatusBadRequest {
		t.Fatalf("duplicate a parent: %d %s", w.Code, w.Body)
	}
	if w := do(t, h, "DELETE", "/api/todos/"+parent.ID, ""); w.Code != http.StatusNoContent {
		t.Fatalf("delete the parent: %d %s", w.Code, w.Body)
	}
	for _, id := range append(ids, dup.ID) {
		td, err := raw(s).GetTodo(id)
		if err != nil || td.ParentID != "" {
			t.Errorf("%s after deleting its parent: %+v %v", id, td, err)
		}
	}
}

// The MCP tools: create_todo and update_todo take parent_id, list_todos
// shows it, and group_under_parent groups drafts.
func TestParentTools(t *testing.T) {
	parallel(t)
	s, _, p := boardServer(t)
	c := Caller{Org: p.OrgID, User: 0}
	bd := board{sv: s.as(c)}
	tools := mcptools.Tools(bd, mcptools.Options{Project: p.ID})
	call := func(name, args string) any {
		t.Helper()
		for _, tl := range tools {
			if tl.Name == name {
				var a mcptools.Args
				if err := json.Unmarshal([]byte(args), &a); err != nil {
					t.Fatal(err)
				}
				out, err := tl.Run(a)
				if err != nil {
					t.Fatalf("%s: %v", name, err)
				}
				return out
			}
		}
		t.Fatalf("no tool %s", name)
		return nil
	}
	a := call("create_todo", `{"title":"A","draft":true}`).(model.Todo)
	b := call("create_todo", `{"title":"B","draft":true}`).(model.Todo)
	parent := call(mcptools.ParentTool, `{"todos":["`+a.ID+`","`+b.ID+`"],"title":"Both"}`).(model.Todo)
	if !parent.IsParent() || parent.Title != "Both" {
		t.Fatalf("group_under_parent: %+v", parent)
	}
	cc := call("create_todo", `{"title":"C","draft":true,"parent_id":"`+parent.ID+`"}`).(model.Todo)
	if cc.ParentID != parent.ID {
		t.Fatalf("create_todo with parent_id: %+v", cc)
	}
	call("update_todo", `{"todo":"`+a.ID+`","parent_id":""}`)
	out, _ := json.Marshal(call("list_todos", `{}`))
	var rows []struct {
		ID, Kind string
		ParentID string `json:"parent_id"`
	}
	if err := json.Unmarshal(out, &rows); err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, r := range rows {
		got[r.ID] = r.Kind + "/" + r.ParentID
	}
	if got[parent.ID] != "parent/" || got[a.ID] != "/" || got[b.ID] != "/"+parent.ID || got[cc.ID] != "/"+parent.ID {
		t.Fatalf("list_todos: %v", got)
	}
}

// A member of one org can't list, ungroup, regroup or move another org's
// parent tasks: each is 404, and the other org's tasks stay as they were.
func TestParentEndpointsAcrossOrgs(t *testing.T) {
	parallel(t)
	s, _, p := boardServer(t)
	h := asOwnerHandler(t, s)
	st := raw(s)
	owner := testOwner(t, s)
	two, err := s.Auth.Accounts().CreateOrg(owner.User, "Two")
	if err != nil {
		t.Fatal(err)
	}
	theirs, err := st.CreateProject(model.Project{Name: "theirs", OrgID: two.ID})
	if err != nil {
		t.Fatal(err)
	}
	draft := func(pid, title string) string {
		t.Helper()
		td, err := st.CreateTodo(model.Todo{ProjectID: pid, Title: title, Prompt: "do it"})
		if err != nil {
			t.Fatal(err)
		}
		return td.ID
	}
	b1, b2, b3 := draft(theirs.ID, "B1"), draft(theirs.ID, "B2"), draft(theirs.ID, "B3")
	parent, err := st.GroupTodos(theirs.ID, "", "Theirs", []string{b1, b2})
	if err != nil {
		t.Fatal(err)
	}
	mine := draft(p.ID, "Mine")

	for _, c := range []struct{ method, path, body string }{
		{"GET", "/api/todos/" + parent.ID + "/children", ""},
		{"POST", "/api/todos/" + parent.ID + "/ungroup", ""},
		{"POST", "/api/todos/" + parent.ID + "/queue-all", ""},
		{"PUT", "/api/todos/" + b1 + "/parent", `{"parent_id":""}`},
		{"PUT", "/api/todos/" + b3 + "/parent", `{"parent_id":"` + parent.ID + `"}`},
		{"PUT", "/api/todos/" + mine + "/parent", `{"parent_id":"` + parent.ID + `"}`},
		{"PATCH", "/api/todos/" + mine, `{"parent_id":"` + parent.ID + `"}`},
		{"POST", "/api/projects/" + theirs.ID + "/todos/group-into", `{"ids":["` + b3 + `"],"parent_id":"` + parent.ID + `"}`},
		{"POST", "/api/projects/" + theirs.ID + "/todos/group-into", `{"ids":["` + b1 + `","` + b3 + `"]}`},
		{"POST", "/api/projects/" + theirs.ID + "/parents", `{"title":"Sneaky","ids":["` + b3 + `"]}`},
	} {
		if w := do(t, h, c.method, c.path, c.body); w.Code != http.StatusNotFound {
			t.Errorf("%s %s %s from another org: %d %s", c.method, c.path, c.body, w.Code, w.Body)
		}
	}

	// Org Two's parent and children are as they were; mine is still alone.
	if got, err := st.GetTodo(parent.ID); err != nil || !got.IsParent() || got.Status != model.StatusDraft || got.Held {
		t.Errorf("their parent after: kind %q, status %s, held %v, %v", got.Kind, got.Status, got.Held, err)
	}
	for id, want := range map[string]string{b1: parent.ID, b2: parent.ID, b3: "", mine: ""} {
		if got, err := st.GetTodo(id); err != nil || got.ParentID != want || got.Status != model.StatusDraft {
			t.Errorf("task %s: parent %q, status %s, %v; want parent %q, a draft", id, got.ParentID, got.Status, err, want)
		}
	}
	if n := len(st.Children(parent.ID)); n != 2 {
		t.Errorf("their parent has %d children, want 2", n)
	}
	for _, td := range st.ListTodos(theirs.ID) {
		if td.IsParent() && td.ID != parent.ID {
			t.Errorf("a new parent in their project: %+v", td)
		}
	}

	// The OrgStore wrappers themselves, for org one.
	one := st.ForOrg(owner.Org)
	if _, err := one.Children(parent.ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("Children of their parent: %v", err)
	}
	if err := one.Ungroup(parent.ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("Ungroup their parent: %v", err)
	}
	if _, err := one.SetParent(mine, parent.ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("SetParent of my task to their parent: %v", err)
	}
	if _, err := one.SetParent(b1, ""); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("SetParent of their task: %v", err)
	}
	if _, err := one.GroupTodos(theirs.ID, parent.ID, "", []string{b3}); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("GroupTodos in their project: %v", err)
	}
}
