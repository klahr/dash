package api

import (
	"encoding/json"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/klahr/dash/internal/ci"
	"github.com/klahr/dash/internal/model"
)

// GET /ci sends the successful runs of the latest saved release builds as
// release_history, for the Builds sheet's progress bars on release-only
// workflows: not failed runs or runs without times, not the runs of the
// release followed now (they are in release), and from the last
// ci.HistoryBuilds builds only.
func TestCIStatusReleaseHistory(t *testing.T) {
	parallel(t)

	s, _, p := boardServer(t)
	s.CI = &ci.Watcher{Store: raw(s)}
	h := loggedIn(t, s.Routes())
	base := time.Now().Add(-48 * time.Hour)
	// run is a passed run of the Release workflow that took 8 minutes.
	run := func(id int64, at time.Time) model.CIRun {
		return model.CIRun{ID: id, Workflow: "Release", Status: "completed", Conclusion: "success", Event: "push",
			CreatedAt: at, StartedAt: at, UpdatedAt: at.Add(8 * time.Minute)}
	}
	build := func(i int, tag, state string, runs ...model.CIRun) {
		t.Helper()
		at := base.Add(time.Duration(i) * time.Hour)
		if err := raw(s).PutReleaseBuild(model.ReleaseBuild{ProjectID: p.ID, Tag: tag, SHA: tag, State: state, Runs: runs, Pushed: at}); err != nil {
			t.Fatal(err)
		}
	}
	// 1.0.0 is the oldest, past the last ci.HistoryBuilds builds.
	for i, tag := range []string{"1.0.0", "1.1.0", "1.2.0", "1.3.0", "1.4.0"} {
		build(i, tag, ci.ReleasePublished, run(int64(100+i), base.Add(time.Duration(i)*time.Hour)))
	}
	build(5, "1.5.0", ci.ReleaseFailed,
		run(105, base.Add(5*time.Hour)),
		model.CIRun{ID: 205, Workflow: "Deploy", Status: "completed", Conclusion: "failure", CreatedAt: base, StartedAt: base, UpdatedAt: base.Add(time.Minute)},
		model.CIRun{ID: 305, Workflow: "Docs", Status: "completed", Conclusion: "success", CreatedAt: base}) // no times: an older Dash
	// 1.6.0 is the release followed now: its runs are in release, so they
	// aren't sent twice. (Published, so Resume doesn't poll GitHub for it.)
	build(6, "1.6.0", ci.ReleasePublished, run(106, base.Add(6*time.Hour)))
	s.CI.Resume() // follows the newest, 1.6.0, as after a restart

	var st struct {
		Release        *model.ReleaseBuild `json:"release"`
		ReleaseHistory []ci.HistoryRun     `json:"release_history"`
	}
	w := do(t, h, "GET", "/api/projects/"+p.ID+"/ci", "")
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &st) != nil {
		t.Fatalf("GET /ci: %d %s", w.Code, w.Body)
	}
	if st.Release == nil || st.Release.Tag != "1.6.0" {
		t.Fatalf("release: %+v", st.Release)
	}
	var ids []int64
	for _, r := range st.ReleaseHistory {
		ids = append(ids, r.ID)
		if r.Workflow != "Release" || r.Status != "completed" || r.Conclusion != "success" || r.UpdatedAt.Sub(r.StartedAt) != 8*time.Minute {
			t.Errorf("history run: %+v", r)
		}
	}
	slices.Sort(ids)
	if want := []int64{101, 102, 103, 104, 105}; !slices.Equal(ids, want) {
		t.Fatalf("history runs %v, want %v", ids, want)
	}
	// Only the fields the progress bars need are sent.
	var fields struct {
		ReleaseHistory []map[string]any `json:"release_history"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &fields); err != nil || len(fields.ReleaseHistory) == 0 {
		t.Fatalf("fields: %v %s", err, w.Body)
	}
	for k := range fields.ReleaseHistory[0] {
		if !slices.Contains([]string{"id", "workflow", "status", "conclusion", "created_at", "started_at", "updated_at"}, k) {
			t.Errorf("history run has field %q", k)
		}
	}
}
