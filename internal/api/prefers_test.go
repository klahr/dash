package api

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/klahr/dash/internal/gitops"
	"github.com/klahr/dash/internal/model"
)

// A task's Prefers labels and wait are set with the API and the board's
// tools, and the project's default wait in its settings.
func TestTaskPrefers(t *testing.T) {
	parallel(t)

	s, _, p := boardServer(t)
	s.Git = gitops.New(nil)
	h := loggedIn(t, s.Routes())
	w := do(t, h, "POST", "/api/projects/"+p.ID+"/todos", `{"title":"Train","prefers":[" gpu ","GPU","cpu:16+"],"prefer_wait":30}`)
	var td model.Todo
	if err := json.Unmarshal(w.Body.Bytes(), &td); err != nil || w.Code != http.StatusCreated || !slices.Equal(td.Prefers, []string{"gpu", "cpu:16+"}) || td.PreferWait != 30 {
		t.Fatalf("create: %d %s", w.Code, w.Body)
	}
	if w := do(t, h, "PATCH", "/api/todos/"+td.ID, `{"prefers":["no spaces"]}`); w.Code != http.StatusBadRequest {
		t.Fatalf("a bad label: %d %s", w.Code, w.Body)
	}
	if w := do(t, h, "PATCH", "/api/todos/"+td.ID, `{"prefer_wait":-1}`); w.Code != http.StatusBadRequest {
		t.Fatalf("a negative wait: %d %s", w.Code, w.Body)
	}
	w = do(t, h, "PATCH", "/api/todos/"+td.ID, `{"prefers":[],"prefer_wait":0}`)
	var cleared model.Todo
	if err := json.Unmarshal(w.Body.Bytes(), &cleared); err != nil || w.Code != http.StatusOK || cleared.Prefers != nil || cleared.PreferWait != 0 {
		t.Fatalf("clear: %d %s", w.Code, w.Body)
	}
	w = do(t, h, "PATCH", "/api/projects/"+p.ID, `{"prefer_wait":45}`)
	var np model.Project
	if err := json.Unmarshal(w.Body.Bytes(), &np); err != nil || w.Code != http.StatusOK || np.PreferWait != 45 {
		t.Fatalf("project's wait: %d %s", w.Code, w.Body)
	}

	// Once it runs, its labels can't change, but sending the ones it has is fine.
	run := withStatus(t, s, p.ID, model.StatusInProgress)
	if _, err := raw(s).UpdateTodo(run.ID, func(x *model.Todo) error { x.Prefers = []string{"cpu:16+"}; return nil }); err != nil {
		t.Fatal(err)
	}
	if w := do(t, h, "PATCH", "/api/todos/"+run.ID, `{"prefers":["gpu"]}`); w.Code != http.StatusBadRequest {
		t.Fatalf("change a running task's labels: %d %s", w.Code, w.Body)
	}
	if got, _ := raw(s).GetTodo(run.ID); !slices.Equal(got.Prefers, []string{"cpu:16+"}) {
		t.Fatalf("a refused change kept: %v", got.Prefers)
	}
	if w := do(t, h, "PATCH", "/api/todos/"+run.ID, `{"prefers":["cpu:16+"]}`); w.Code != http.StatusOK {
		t.Fatalf("a running task's own labels: %d %s", w.Code, w.Body)
	}

	token, release := s.Board.Register(chatCaller(t, s), p.ID, nil)
	defer release()
	routes := s.Routes()
	if text, isErr := call(t, routes, token, "update_todo", `{"todo":"`+td.ID+`","prefers":["gpu:nvidia"],"prefer_wait":10}`); isErr || !strings.Contains(text, `"gpu:nvidia"`) || !strings.Contains(strings.ReplaceAll(text, " ", ""), `"prefer_wait":10`) {
		t.Fatalf("update_todo prefers: %s", text)
	}
	if text, isErr := call(t, routes, token, "create_todo", `{"title":"Build","prefers":["cpu:32+"],"draft":true}`); isErr || !strings.Contains(text, `"cpu:32+"`) {
		t.Fatalf("create_todo prefers: %s", text)
	}
}
