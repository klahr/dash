package api

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/klahr/dash/internal/mcptools"
	"github.com/klahr/dash/internal/model"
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
