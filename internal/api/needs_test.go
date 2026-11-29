package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/klahr/dash/internal/model"
	"github.com/klahr/dash/internal/perm"
	"github.com/klahr/dash/internal/store"
)

// askPerm has the run of task todo in project p ask for tool with input, and
// waits until the request is pending. The request stays open until the test
// ends.
func askPerm(t *testing.T, s *Server, todo, project, tool, input string) {
	t.Helper()
	token, release := s.Perms.Register(testOwner(t, s), todo, project)
	t.Cleanup(release)
	before := len(s.Perms.Pending(""))
	go func() {
		body := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"` + perm.ToolName +
			`","arguments":{"tool_name":"` + tool + `","input":` + input + `}}}`
		r := httptest.NewRequest("POST", "/mcp/permissions", strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer "+token)
		s.Perms.ServeMCP(httptest.NewRecorder(), r)
	}()
	eventually(t, tool+" to wait", func() bool { return len(s.Perms.Pending("")) > before })
}

// Needs you lists every project's reviews, failures, questions and
// permission requests, oldest first, and nothing that doesn't wait on a
// person or is another org's.
func TestNeedsAcrossProjects(t *testing.T) {
	s, _, web := boardServer(t)
	other, err := raw(s).CreateProject(model.Project{Name: "api"})
	if err != nil {
		t.Fatal(err)
	}
	setTodo(t, s, web, func(x *model.Todo) {
		x.Title, x.Status, x.FinishedAt = "old review", model.StatusReview, at(-3*time.Hour)
	})
	setTodo(t, s, other, func(x *model.Todo) { x.Title, x.Status, x.FinishedAt = "broke", model.StatusFailed, at(-2*time.Hour) })
	setTodo(t, s, web, func(x *model.Todo) {
		x.Title, x.Status, x.FinishedAt = "new review", model.StatusReview, at(-5*time.Minute)
	})
	// A pull request that waits on its checks, not on a person, as on the Wall.
	setTodo(t, s, web, func(x *model.Todo) {
		x.Title, x.Status, x.FinishedAt, x.PR = "on GitHub", model.StatusReview, at(-4*time.Hour), &model.PullRequest{Number: 3, State: "OPEN"}
	})
	setTodo(t, s, web, func(x *model.Todo) { x.Title, x.Status = "running", model.StatusInProgress })
	setTodo(t, s, web, func(x *model.Todo) { x.Title, x.Status, x.FinishedAt = "landed", model.StatusMerged, at(-time.Hour) })
	asking := setTodo(t, s, other, func(x *model.Todo) { x.Title, x.Status = "asking", model.StatusInProgress })
	askPerm(t, s, asking.ID, other.ID, perm.AskTool, `{"questions":[{"question":"Which color?","options":[{"label":"Red"},{"label":"Blue"}]}]}`)
	askPerm(t, s, asking.ID, other.ID, "Bash", `{"command":"make deploy"}`)
	// Another org's review never shows.
	owner := testOwner(t, s)
	two, err := s.Auth.Accounts().CreateOrg(owner.User, "Two")
	if err != nil {
		t.Fatal(err)
	}
	theirs, _ := raw(s).CreateProject(model.Project{Name: "theirs", OrgID: two.ID})
	setTodo(t, s, theirs, func(x *model.Todo) {
		x.Title, x.Status, x.FinishedAt = "their review", model.StatusReview, at(-10*time.Hour)
	})

	w := httptest.NewRecorder()
	s.mux().ServeHTTP(w, asOwner(t, s, httptest.NewRequest("GET", "/api/needs", nil)))
	if w.Code != http.StatusOK {
		t.Fatalf("GET /api/needs: %d %s", w.Code, w.Body)
	}
	var got []need
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	type row struct{ kind, project, title string }
	want := []row{
		{"review", web.ID, "old review"},
		{"failed", other.ID, "broke"},
		{"review", web.ID, "new review"},
		{"question", other.ID, "asking"},
		{"permission", other.ID, "asking"},
	}
	if len(got) != len(want) {
		t.Fatalf("got %d needs, want %d: %s", len(got), len(want), w.Body)
	}
	for i, n := range got {
		title := ""
		if n.Todo != nil {
			title = n.Todo.Title
		}
		if (row{n.Kind, n.ProjectID, title}) != want[i] {
			t.Errorf("need %d is %v, want %v", i, row{n.Kind, n.ProjectID, title}, want[i])
		}
		if (n.Kind == "question" || n.Kind == "permission") != (n.Perm != nil) {
			t.Errorf("need %d (%s): perm %v", i, n.Kind, n.Perm)
		}
		if i > 0 && n.Since.Before(got[i-1].Since) {
			t.Errorf("need %d waited longer than need %d: not oldest first", i, i-1)
		}
	}
}

// A deploy awaiting approval needs those who may approve it, by the rules
// approve checks: an approver sees it, a member (who may not approve) doesn't,
// nor does the one who asked for it, unless the org has a single admin; a
// freeze lists it with why Approve is refused for now; once decided, it is gone.
func TestNeedsDeploysAwaitingApproval(t *testing.T) {
	s, _, web := boardServer(t)
	h := s.Routes()
	owner := loggedIn(t, h)
	if _, err := raw(s).UpdateProject(web.ID, func(p *model.Project) error {
		p.Environments = []model.Environment{{Name: "staging", DeployCommand: "true"}, {Name: "production", DeployCommand: "true"}}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	ownerID := testOwner(t, s).User
	awaiting := func(env string, by int64, name string) model.Deploy {
		t.Helper()
		d, err := raw(s).CreateDeploy(model.Deploy{ProjectID: web.ID, Environment: env, Ref: "abc1234", Trigger: model.DeployByUser,
			By: by, ByName: name, Status: model.DeployAwaiting, NeedsApproval: model.RoleAdmin})
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	deployNeeds := func(as http.Handler, query string) []need {
		t.Helper()
		w := do(t, as, "GET", "/api/needs"+query, "")
		if w.Code != http.StatusOK {
			t.Fatalf("GET /api/needs%s: %d %s", query, w.Code, w.Body)
		}
		var all, out []need
		if err := json.Unmarshal(w.Body.Bytes(), &all); err != nil {
			t.Fatal(err)
		}
		for _, n := range all {
			if n.Kind == "deploy" {
				out = append(out, n)
			}
		}
		return out
	}
	ids := func(ns []need) []string {
		out := []string{}
		for _, n := range ns {
			if n.Deploy == nil || n.ProjectID != web.ID {
				t.Errorf("deploy need without its deploy: %+v", n)
				continue
			}
			out = append(out, n.Deploy.ID)
		}
		return out
	}
	same := func(what string, got []string, want ...string) {
		t.Helper()
		if strings.Join(got, ",") != strings.Join(want, ",") {
			t.Errorf("%s: got %v, want %v", what, got, want)
		}
	}

	// Alone, the owner is the org's only admin: their own deploy waits on them.
	mine := awaiting("production", ownerID, "u")
	same("the single admin's own deploy", ids(deployNeeds(owner, "")), mine.ID)
	// A queued deploy waits on nobody.
	if _, err := raw(s).CreateDeploy(model.Deploy{ProjectID: web.ID, Environment: "staging", Trigger: model.DeployByUser, By: ownerID}); err != nil {
		t.Fatal(err)
	}

	member := joinAs(t, s, h, "mia", store.RoleMember)
	admin := joinAs(t, s, h, "ada", store.RoleAdmin)
	ada, _, err := raw(s).Accounts().UserByEmail("ada@example.com")
	if err != nil {
		t.Fatal(err)
	}
	theirs := awaiting("production", ada.ID, "ada")

	// Two admins now: someone else approves one's own.
	same("the owner sees", ids(deployNeeds(owner, "")), theirs.ID)
	same("the other admin sees", ids(deployNeeds(admin, "")), mine.ID)
	same("a member sees", ids(deployNeeds(member, "")))
	same("the owner asks about theirs", ids(deployNeeds(owner, "?deploy="+theirs.ID)), theirs.ID)
	same("the owner asks about their own", ids(deployNeeds(owner, "?deploy="+mine.ID)))
	same("a member asks about theirs", ids(deployNeeds(member, "?deploy="+theirs.ID)))

	// A freeze refuses Approve for now: still listed (it may be rejected), with why.
	now := time.Now().UTC()
	if _, err := raw(s).UpdateProject(web.ID, func(p *model.Project) error {
		p.Environments[1].Freezes = []model.Freeze{{From: now.Add(-time.Hour).Format("2006-01-02 15:04"), To: now.Add(time.Hour).Format("2006-01-02 15:04"), Note: "release party"}}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if got := deployNeeds(owner, ""); len(got) != 1 || !strings.Contains(strings.Join(got[0].Blocked, " "), "release party") {
		t.Errorf("a frozen deploy's need: %+v", got)
	}

	// Decided, it is gone: rejected through the API, approved (queued).
	if w := do(t, admin, "POST", "/api/deploys/"+mine.ID+"/reject", `{"note":"not today"}`); w.Code != http.StatusOK {
		t.Fatalf("reject: %d %s", w.Code, w.Body)
	}
	same("the other admin, once rejected", ids(deployNeeds(admin, "")))
	if _, err := raw(s).UpdateDeploy(theirs.ID, func(d *model.Deploy) error {
		d.SetStatus(model.DeployQueued, time.Now())
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	same("the owner, once approved", ids(deployNeeds(owner, "")))
	same("the owner asks about it, once approved", ids(deployNeeds(owner, "?deploy="+theirs.ID)))
}
