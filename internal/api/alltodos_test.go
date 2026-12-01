package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"github.com/klahr/dash/internal/model"
	"github.com/klahr/dash/internal/store"
)

// getAllTodos is GET /api/todos through h, decoded; it fails the test
// unless the answer is 200.
func getAllTodos(t *testing.T, h http.Handler) allTodos {
	t.Helper()
	w := do(t, h, "GET", "/api/todos", "")
	if w.Code != http.StatusOK {
		t.Fatalf("GET /api/todos: %d %s", w.Code, w.Body)
	}
	var got allTodos
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	return got
}

// titles are the titles of ts, sorted.
func titles(ts []model.Todo) []string {
	out := make([]string, 0, len(ts))
	for _, t := range ts {
		out = append(out, t.Title)
	}
	slices.Sort(out)
	return out
}

// The all-projects board has the tasks of every project of the caller's
// org, with their questions, and the merged ones of the last week only;
// never another org's tasks or requests, however they are asked for.
func TestAllTodosAcrossProjects(t *testing.T) {
	s, _, web := boardServer(t)
	h := s.Routes()
	owner := loggedIn(t, h)
	api, err := raw(s).CreateProject(model.Project{Name: "api"})
	if err != nil {
		t.Fatal(err)
	}
	setTodo(t, s, web, func(x *model.Todo) { x.Title = "draft" })
	setTodo(t, s, web, func(x *model.Todo) { x.Title, x.Status, x.FinishedAt = "review", model.StatusReview, at(-time.Hour) })
	asking := setTodo(t, s, api, func(x *model.Todo) { x.Title, x.Status = "running", model.StatusInProgress })
	setTodo(t, s, api, func(x *model.Todo) { x.Title, x.Status, x.FinishedAt = "landed", model.StatusMerged, at(-2*time.Hour) })
	setTodo(t, s, api, func(x *model.Todo) {
		x.Title, x.Status, x.FinishedAt = "landed long ago", model.StatusMerged, at(-30*24*time.Hour)
	})
	askPerm(t, s, asking.ID, api.ID, "Bash", `{"command":"make"}`)

	// Another org, with a member of its own who isn't in the first one.
	acc := raw(s).Accounts()
	first := ownerSession(t, s)
	two, err := acc.CreateOrg(first.User.ID, "Two")
	if err != nil {
		t.Fatal(err)
	}
	theirs, err := raw(s).CreateProject(model.Project{Name: "theirs", OrgID: two.ID})
	if err != nil {
		t.Fatal(err)
	}
	secret := setTodo(t, s, theirs, func(x *model.Todo) { x.Title, x.Status = "their task", model.StatusInProgress })
	askPerm(t, s, secret.ID, theirs.ID, "Bash", `{"command":"cat secrets"}`)
	member(t, s, two.ID, "bob", store.RoleMember)
	bob := loginAs(t, h, "bob", "long-enough-bob")

	got := getAllTodos(t, owner)
	if want := []string{"draft", "landed", "review", "running"}; !slices.Equal(titles(got.Todos), want) {
		t.Errorf("owner's board has %v, want %v", titles(got.Todos), want)
	}
	if got.OlderMerged != 1 {
		t.Errorf("older_merged = %d, want 1", got.OlderMerged)
	}
	if slices.Contains(got.Projects, theirs.ID) || !slices.Contains(got.Projects, web.ID) || !slices.Contains(got.Projects, api.ID) {
		t.Errorf("owner's projects = %v, want web and api, not theirs", got.Projects)
	}
	if len(got.Perms) != 1 || got.Perms[0].TodoID != asking.ID {
		t.Errorf("owner's requests = %+v, want the one of %s only", got.Perms, asking.ID)
	}

	// Bob sees his org's board: none of the first org's tasks or requests.
	got = getAllTodos(t, bob)
	if want := []string{"their task"}; !slices.Equal(titles(got.Todos), want) {
		t.Errorf("bob's board has %v, want %v", titles(got.Todos), want)
	}
	if !slices.Equal(got.Projects, []string{theirs.ID}) {
		t.Errorf("bob's projects = %v, want only %s", got.Projects, theirs.ID)
	}
	if len(got.Perms) != 1 || got.Perms[0].TodoID != secret.ID {
		t.Errorf("bob's requests = %+v, want the one of %s only", got.Perms, secret.ID)
	}
	// A project or task of the first org named outright is no more his.
	for _, path := range []string{"/api/todos/" + asking.ID, "/api/projects/" + web.ID + "/todos"} {
		if w := do(t, bob, "GET", path, ""); w.Code != http.StatusNotFound {
			t.Errorf("bob GET %s: %d, want 404", path, w.Code)
		}
	}
}

// Merged tasks past allMergedMax are left out, the newest kept, and the
// rest counted.
func TestAllTodosMergedCap(t *testing.T) {
	s, _, web := boardServer(t)
	for i := range allMergedMax + 3 {
		setTodo(t, s, web, func(x *model.Todo) {
			x.Status, x.FinishedAt = model.StatusMerged, at(-time.Duration(i+1)*time.Minute)
		})
	}
	got := s.allTodos(s.as(ownerCaller(t, s)), false, time.Now())
	if len(got.Todos) != allMergedMax || got.OlderMerged != 3 {
		t.Fatalf("got %d merged and %d left out, want %d and 3", len(got.Todos), got.OlderMerged, allMergedMax)
	}
	for i := 1; i < len(got.Todos); i++ {
		if mergedAt(got.Todos[i]).After(mergedAt(got.Todos[i-1])) {
			t.Fatalf("merged task %d is newer than %d: not newest first", i, i-1)
		}
	}
}

// A project's drafts and failed tasks past allLaneMax are left out, the
// newest kept and the rest counted; another project's aren't touched.
func TestAllTodosLaneCap(t *testing.T) {
	s, _, web := boardServer(t)
	api, err := raw(s).CreateProject(model.Project{Name: "api"})
	if err != nil {
		t.Fatal(err)
	}
	for range allLaneMax + 2 {
		setTodo(t, s, web, func(x *model.Todo) { x.Title = "draft" })
	}
	for i := range allLaneMax + 3 {
		setTodo(t, s, web, func(x *model.Todo) {
			x.Title, x.Status, x.FinishedAt = "failed", model.StatusFailed, at(-time.Duration(i+1)*time.Minute)
		})
	}
	setTodo(t, s, web, func(x *model.Todo) { x.Title, x.Status = "review", model.StatusReview })
	setTodo(t, s, api, func(x *model.Todo) { x.Title = "api draft" })
	got := s.allTodos(s.as(ownerCaller(t, s)), false, time.Now())
	if got.MoreDrafts != 2 || got.MoreFailed != 3 {
		t.Errorf("left out %d drafts and %d failed, want 2 and 3", got.MoreDrafts, got.MoreFailed)
	}
	n := map[string]int{}
	var oldest time.Time
	for _, td := range got.Todos {
		n[td.Title]++
		if td.Status == model.StatusFailed && (oldest.IsZero() || td.FinishedAt.Before(oldest)) {
			oldest = *td.FinishedAt
		}
	}
	if n["draft"] != allLaneMax || n["failed"] != allLaneMax || n["review"] != 1 || n["api draft"] != 1 {
		t.Errorf("board has %v", n)
	}
	if want := time.Now().Add(-time.Duration(allLaneMax+1) * time.Minute); oldest.Before(want) {
		t.Errorf("oldest failed kept finished %v: not the newest kept", oldest)
	}
}

// Only members see the board: no one signed out, and not a planner, who
// sees Planning only.
func TestAllTodosAccess(t *testing.T) {
	s, _, web := boardServer(t)
	setTodo(t, s, web, func(x *model.Todo) { x.Title = "private" })
	h := s.Routes()
	if w := do(t, h, "GET", "/api/todos", ""); w.Code != http.StatusUnauthorized {
		t.Errorf("signed out: %d, want 401", w.Code)
	}
	member(t, s, ownerSession(t, s).Org.ID, "pat", store.RolePlanner)
	if w := do(t, loginAs(t, h, "pat", "long-enough-pat"), "GET", "/api/todos", ""); w.Code != http.StatusForbidden {
		t.Errorf("planner: %d %s, want 403", w.Code, w.Body)
	}
	w := httptest.NewRecorder()
	s.mux().ServeHTTP(w, asOwner(t, s, httptest.NewRequest("GET", "/api/todos", nil)))
	if w.Code != http.StatusOK {
		t.Errorf("owner: %d %s", w.Code, w.Body)
	}
}

// A runner answers its hub's GET /api/todos with its own projects' tasks:
// not those of the hub's projects linked to it, which the hub has itself.
func TestAllTodosOnARunner(t *testing.T) {
	s, h, p := runnerServer(t)
	linked, err := raw(s).CreateProject(model.Project{Name: "linked", HubProjectID: "hub1", HubCheckout: "c1"})
	if err != nil {
		t.Fatal(err)
	}
	setTodo(t, s, p, func(x *model.Todo) { x.Title = "its own" })
	setTodo(t, s, linked, func(x *model.Todo) { x.Title = "the hub's" })
	w := hubCall(h, "GET", "/api/todos", "")
	if w.Code != http.StatusOK {
		t.Fatalf("GET /api/todos over the tunnel: %d %s", w.Code, w.Body)
	}
	var got allTodos
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if want := []string{"its own"}; !slices.Equal(titles(got.Todos), want) {
		t.Errorf("the runner's board has %v, want %v", titles(got.Todos), want)
	}
	if slices.Contains(got.Projects, linked.ID) {
		t.Errorf("projects %v include the hub's linked project", got.Projects)
	}
}
