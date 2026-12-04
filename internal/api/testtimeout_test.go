package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	"github.com/klahr/dash/internal/dispatch"
	"github.com/klahr/dash/internal/gitops"
	"github.com/klahr/dash/internal/model"
)

// Project settings → Tests' time limit is kept between 0 (the default) and
// model.MaxTestTimeoutMinutes.
func TestTestTimeoutSettingIsClamped(t *testing.T) {
	parallel(t)

	s, _, p := boardServer(t)
	s.Git = gitops.New(nil)
	h := loggedIn(t, s.Routes())
	for _, c := range []struct{ send, want int }{
		{90, 90},
		{5000, model.MaxTestTimeoutMinutes},
		{-3, 0},
		{model.MaxTestTimeoutMinutes, model.MaxTestTimeoutMinutes},
	} {
		body := fmt.Sprintf(`{"test_timeout_minutes":%d}`, c.send)
		if w := do(t, h, "PATCH", "/api/projects/"+p.ID, body); w.Code != http.StatusOK {
			t.Fatalf("PATCH %s: %d %s", body, w.Code, w.Body)
		}
		if got, err := raw(s).GetProject(p.ID); err != nil || got.TestTimeoutMinutes != c.want {
			t.Errorf("sent %d: stored %d, want %d (%v)", c.send, got.TestTimeoutMinutes, c.want, err)
		}
	}
	// Other settings leave it as it is.
	do(t, h, "PATCH", "/api/projects/"+p.ID, `{"test_timeout_minutes":45}`)
	do(t, h, "PATCH", "/api/projects/"+p.ID, `{"name":"renamed"}`)
	if got, _ := raw(s).GetProject(p.ID); got.TestTimeoutMinutes != 45 {
		t.Errorf("a rename changed the limit to %d", got.TestTimeoutMinutes)
	}
}

// A runner's copy of a hub project takes the hub's test time limit,
// clamped the same way, and keeps its own when an older hub sends none.
func TestHubLinkCarriesTestTimeout(t *testing.T) {
	parallel(t)

	s, h, remote := runnerSide(t, 7)
	link := func(minutes *int) model.Project {
		t.Helper()
		b, _ := json.Marshal(dispatch.Link{Name: "Shared App", RemoteURL: remote, DefaultBranch: "main", OrgID: 7,
			TestTimeoutMinutes: minutes})
		w := send(h, "PUT", "/api/hub/projects/hub-p1", string(b))
		var linked dispatch.Linked
		if w.Code/100 != 2 || json.Unmarshal(w.Body.Bytes(), &linked) != nil {
			t.Fatalf("link: %d %s", w.Code, w.Body)
		}
		p, err := raw(s).GetProject(linked.ProjectID)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	ninety, huge, negative := 90, 5000, -3
	if p := link(&ninety); p.TestTimeoutMinutes != 90 {
		t.Errorf("created from the link: %d minutes, want 90", p.TestTimeoutMinutes)
	}
	if p := link(&huge); p.TestTimeoutMinutes != model.MaxTestTimeoutMinutes {
		t.Errorf("too long a limit from the hub: %d minutes, want %d", p.TestTimeoutMinutes, model.MaxTestTimeoutMinutes)
	}
	if p := link(&negative); p.TestTimeoutMinutes != 0 {
		t.Errorf("negative limit from the hub: %d minutes, want 0", p.TestTimeoutMinutes)
	}
	link(&ninety)
	if p := link(nil); p.TestTimeoutMinutes != 90 {
		t.Errorf("link from an older hub: %d minutes, want the runner's 90", p.TestTimeoutMinutes)
	}
}

// Project settings → Approval & push → Tests at merge is stored as "short"
// or "" (full); anything else is full. A runner's copy of a hub project
// takes the hub's, and keeps its own when an older hub sends none.
func TestMergeTestsSetting(t *testing.T) {
	parallel(t)

	s, _, p := boardServer(t)
	s.Git = gitops.New(nil)
	h := loggedIn(t, s.Routes())
	if got, _ := raw(s).GetProject(p.ID); got.MergeTests != model.MergeTestsFull {
		t.Fatalf("a new project's tests at merge are %q, want full", got.MergeTests)
	}
	for _, c := range []struct{ send, want string }{
		{"short", model.MergeTestsShort},
		{"", model.MergeTestsFull},
		{"SHORT", model.MergeTestsShort},
		{"quick", model.MergeTestsFull},
	} {
		body := fmt.Sprintf(`{"merge_tests":%q}`, c.send)
		if w := do(t, h, "PATCH", "/api/projects/"+p.ID, body); w.Code != http.StatusOK {
			t.Fatalf("PATCH %s: %d %s", body, w.Code, w.Body)
		}
		if got, err := raw(s).GetProject(p.ID); err != nil || got.MergeTests != c.want {
			t.Errorf("sent %q: stored %q, want %q (%v)", c.send, got.MergeTests, c.want, err)
		}
	}
	do(t, h, "PATCH", "/api/projects/"+p.ID, `{"merge_tests":"short"}`)
	do(t, h, "PATCH", "/api/projects/"+p.ID, `{"name":"renamed"}`)
	if got, _ := raw(s).GetProject(p.ID); got.MergeTests != model.MergeTestsShort {
		t.Errorf("a rename changed tests at merge to %q", got.MergeTests)
	}
}

func TestHubLinkCarriesMergeTests(t *testing.T) {
	parallel(t)

	s, h, remote := runnerSide(t, 7)
	link := func(v *string) model.Project {
		t.Helper()
		b, _ := json.Marshal(dispatch.Link{Name: "Shared App", RemoteURL: remote, DefaultBranch: "main", OrgID: 7, MergeTests: v})
		w := send(h, "PUT", "/api/hub/projects/hub-p1", string(b))
		var linked dispatch.Linked
		if w.Code/100 != 2 || json.Unmarshal(w.Body.Bytes(), &linked) != nil {
			t.Fatalf("link: %d %s", w.Code, w.Body)
		}
		p, err := raw(s).GetProject(linked.ProjectID)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	short, full := model.MergeTestsShort, model.MergeTestsFull
	if p := link(&short); !p.ShortMergeTests() {
		t.Errorf("created from the link: tests at merge %q, want short", p.MergeTests)
	}
	if p := link(nil); !p.ShortMergeTests() {
		t.Errorf("link from an older hub: %q, want the runner's short", p.MergeTests)
	}
	if p := link(&full); p.ShortMergeTests() {
		t.Errorf("hub turned it back to full, runner has %q", p.MergeTests)
	}
}

// A runner's copy of a hub project takes the hub's merge batch size, kept
// between 0 and model.MaxMergeBatch; an older hub that sends none leaves the
// runner's own.
func TestHubLinkCarriesMergeBatch(t *testing.T) {
	parallel(t)

	s, h, remote := runnerSide(t, 7)
	link := func(v *int) model.Project {
		t.Helper()
		b, _ := json.Marshal(dispatch.Link{Name: "Shared App", RemoteURL: remote, DefaultBranch: "main", OrgID: 7, MergeBatch: v})
		w := send(h, "PUT", "/api/hub/projects/hub-p1", string(b))
		var linked dispatch.Linked
		if w.Code/100 != 2 || json.Unmarshal(w.Body.Bytes(), &linked) != nil {
			t.Fatalf("link: %d %s", w.Code, w.Body)
		}
		p, err := raw(s).GetProject(linked.ProjectID)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	n := func(v int) *int { return &v }
	if p := link(n(4)); p.MergeBatch != 4 {
		t.Errorf("created from the link: merge batch %d, want 4", p.MergeBatch)
	}
	if p := link(nil); p.MergeBatch != 4 {
		t.Errorf("link from an older hub: merge batch %d, want the runner's 4", p.MergeBatch)
	}
	if p := link(n(999)); p.MergeBatch != model.MaxMergeBatch {
		t.Errorf("hub sent 999: merge batch %d, want %d", p.MergeBatch, model.MaxMergeBatch)
	}
	if p := link(n(-1)); p.MergeBatch != 0 {
		t.Errorf("hub sent -1: merge batch %d, want 0", p.MergeBatch)
	}
}
