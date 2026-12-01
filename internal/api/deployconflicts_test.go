package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/klahr/dash/internal/gitops"
	"github.com/klahr/dash/internal/model"
)

// Conflicting trigger settings save, and the settings' check and the
// Deploys page's cards say the same thing (model.TriggerConflicts).
func TestEnvTriggerConflicts(t *testing.T) {
	s, _, _ := boardServer(t)
	holdDeploys(s)
	s.Git = gitops.New(s.Hub)
	repo, _ := tagRepo(t)
	p, err := raw(s).CreateProject(model.Project{Name: "conflicts", OrgID: testOwner(t, s).Org, Path: repo, DefaultBranch: "main"})
	if err != nil {
		t.Fatal(err)
	}
	call := func(method, path, body string) *httptest.ResponseRecorder {
		t.Helper()
		w := httptest.NewRecorder()
		s.mux().ServeHTTP(w, asOwner(t, s, httptest.NewRequest(method, path, strings.NewReader(body))))
		return w
	}
	envs := []model.Environment{
		{Name: "staging", DeployCommand: "true"},
		{Name: "production", DeployCommand: "true", Trigger: model.EnvTriggerMerge, ReleaseTagsOnly: true},
	}
	b, _ := json.Marshal(map[string]any{"environments": envs})
	if w := call("PATCH", "/api/projects/"+p.ID, string(b)); w.Code != http.StatusOK {
		t.Fatalf("saving conflicting settings is not blocked: %d %s", w.Code, w.Body)
	}
	want := model.TriggerConflicts(envs, 1)
	if len(want) != 1 {
		t.Fatalf("model: %+v", want)
	}

	// The settings' check, of a draft not saved (no deploy command yet).
	draft, _ := json.Marshal(map[string]any{"environments": append(envs, model.Environment{Name: "", Trigger: model.EnvTriggerMerge, RequireLiveOn: "staging"})})
	w := call("POST", "/api/projects/"+p.ID+"/environments/conflicts", string(draft))
	if w.Code != http.StatusOK {
		t.Fatalf("check: %d %s", w.Code, w.Body)
	}
	var got struct {
		Conflicts [][]model.TriggerConflict `json:"conflicts"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Conflicts) != 3 || len(got.Conflicts[0]) != 0 || len(got.Conflicts[1]) != 1 || got.Conflicts[1][0] != want[0] ||
		len(got.Conflicts[2]) != 1 || got.Conflicts[2][0].Field != "require_live_on" {
		t.Errorf("check: %s", w.Body)
	}

	// The Deploys page's card.
	w = call("GET", "/api/projects/"+p.ID+"/environments", "")
	var cards []envStatus
	if err := json.Unmarshal(w.Body.Bytes(), &cards); err != nil || len(cards) != 2 {
		t.Fatalf("environments: %d %s", w.Code, w.Body)
	}
	if len(cards[0].Conflicts) != 0 || len(cards[1].Conflicts) != 1 || cards[1].Conflicts[0] != want[0] {
		t.Errorf("cards: %+v / %+v", cards[0].Conflicts, cards[1].Conflicts)
	}
}
