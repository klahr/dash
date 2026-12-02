package store

import (
	"errors"
	"testing"

	"github.com/klahr/dash/internal/model"
)

func parentStore(t *testing.T) (*Store, model.Project) {
	t.Helper()
	s, p, _ := findingStore(t)
	return s, p
}

func mustDraft(t *testing.T, s *Store, pid, title string) model.Todo {
	t.Helper()
	td, err := s.CreateTodo(model.Todo{ProjectID: pid, Title: title, Prompt: "do it"})
	if err != nil {
		t.Fatal(err)
	}
	return td
}

func mustGet(t *testing.T, s *Store, id string) model.Todo {
	t.Helper()
	td, err := s.GetTodo(id)
	if err != nil {
		t.Fatalf("task %s: %v", id, err)
	}
	return td
}

func TestGroupTodosMakesAParent(t *testing.T) {
	t.Parallel()
	s, p := parentStore(t)
	a, b := mustDraft(t, s, p.ID, "Fix login"), mustDraft(t, s, p.ID, "Fix logout")
	parent, err := s.GroupTodos(p.ID, "", "", []string{a.ID, b.ID})
	if err != nil {
		t.Fatal(err)
	}
	if !parent.IsParent() || parent.Title != "Fix login" || parent.Status != model.StatusDraft {
		t.Fatalf("parent: %+v", parent)
	}
	for _, id := range []string{a.ID, b.ID} {
		if got := mustGet(t, s, id).ParentID; got != parent.ID {
			t.Errorf("%s's parent: %q", id, got)
		}
	}
	if kids := s.Children(parent.ID); len(kids) != 2 || kids[0].ID != a.ID {
		t.Fatalf("children: %+v", kids)
	}
	// A third joins it.
	c := mustDraft(t, s, p.ID, "Fix signup")
	if _, err := s.GroupTodos(p.ID, parent.ID, "", []string{c.ID}); err != nil {
		t.Fatal(err)
	}
	if len(s.Children(parent.ID)) != 3 {
		t.Fatal("the third didn't join")
	}
}

func TestParentRules(t *testing.T) {
	t.Parallel()
	s, p := parentStore(t)
	a, b := mustDraft(t, s, p.ID, "a"), mustDraft(t, s, p.ID, "b")
	parent, err := s.GroupTodos(p.ID, "", "Group", []string{a.ID, b.ID})
	if err != nil {
		t.Fatal(err)
	}
	other, err := s.CreateProject(model.Project{Name: "other", Path: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	for name, try := range map[string]func() error{
		"queue a parent": func() error { _, err := s.SetStatus(parent.ID, model.StatusQueued, ""); return err },
		"a parent of a parent": func() error {
			_, err := s.UpdateTodo(parent.ID, func(x *model.Todo) error { x.ParentID = parent.ID; return nil })
			return err
		},
		"a draft as a parent": func() error {
			_, err := s.CreateTodo(model.Todo{ProjectID: p.ID, Title: "x", ParentID: a.ID})
			return err
		},
		"a parent in another project": func() error {
			_, err := s.CreateTodo(model.Todo{ProjectID: other.ID, Title: "x", ParentID: parent.ID})
			return err
		},
		"a parent created queued": func() error {
			_, err := s.CreateQueuedTodo(model.Todo{ProjectID: p.ID, Title: "x", Kind: model.KindParent})
			return err
		},
		"group a parent": func() error { _, err := s.GroupTodos(p.ID, "", "", []string{parent.ID, a.ID}); return err },
		"an unknown kind": func() error {
			_, err := s.CreateTodo(model.Todo{ProjectID: p.ID, Title: "x", Kind: "epic"})
			return err
		},
	} {
		if err := try(); !errors.Is(err, ErrBadParent) {
			t.Errorf("%s: %v, want ErrBadParent", name, err)
		}
	}
	// Kind can't change.
	if td, err := s.UpdateTodo(parent.ID, func(x *model.Todo) error { x.Kind = ""; return nil }); err != nil || !td.IsParent() {
		t.Errorf("kind changed: %+v %v", td, err)
	}
	// Only drafts are grouped.
	c := mustDraft(t, s, p.ID, "c")
	if _, err := s.SetStatus(c.ID, model.StatusQueued, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GroupTodos(p.ID, parent.ID, "", []string{c.ID}); !errors.Is(err, ErrBadParent) {
		t.Errorf("group a queued task: %v", err)
	}
	if _, err := s.MergeTodos([]string{parent.ID, a.ID}); !errors.Is(err, ErrBadMerge) {
		t.Errorf("combine a parent: %v", err)
	}
}

func TestParentClosesWhenItsTasksAreDone(t *testing.T) {
	t.Parallel()
	s, p := parentStore(t)
	a, b := mustDraft(t, s, p.ID, "a"), mustDraft(t, s, p.ID, "b")
	parent, err := s.GroupTodos(p.ID, "", "Group", []string{a.ID, b.ID})
	if err != nil {
		t.Fatal(err)
	}
	for _, st := range []model.TodoStatus{model.StatusQueued, model.StatusInProgress, model.StatusReview, model.StatusMerging, model.StatusMerged} {
		if _, err := s.SetStatus(a.ID, st, ""); err != nil {
			t.Fatalf("a → %s: %v", st, err)
		}
	}
	if got := mustGet(t, s, parent.ID); got.Status != model.StatusDraft {
		t.Fatalf("closed with a draft left: %s", got.Status)
	}
	if _, err := s.DeleteTodo(b.ID); err != nil {
		t.Fatal(err)
	}
	got := mustGet(t, s, parent.ID)
	if got.Status != model.StatusMerged || !got.NoChanges || got.FinishedAt == nil {
		t.Fatalf("parent once its last open task went: %+v", got)
	}
	// A closed parent takes no new task.
	c := mustDraft(t, s, p.ID, "c")
	if _, err := s.SetParent(c.ID, parent.ID); !errors.Is(err, ErrBadParent) {
		t.Errorf("join a closed parent: %v", err)
	}
}

func TestParentGoesWithItsLastTask(t *testing.T) {
	t.Parallel()
	s, p := parentStore(t)
	a, b := mustDraft(t, s, p.ID, "a"), mustDraft(t, s, p.ID, "b")
	parent, err := s.GroupTodos(p.ID, "", "Group", []string{a.ID, b.ID})
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{a.ID, b.ID} {
		if _, err := s.DeleteTodo(id); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.GetTodo(parent.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("an empty parent stayed: %v", err)
	}
}

func TestSetParentDissolvesAParentOfOne(t *testing.T) {
	t.Parallel()
	s, p := parentStore(t)
	a, b, c := mustDraft(t, s, p.ID, "a"), mustDraft(t, s, p.ID, "b"), mustDraft(t, s, p.ID, "c")
	parent, err := s.GroupTodos(p.ID, "", "Group", []string{a.ID, b.ID, c.ID})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetParent(c.ID, ""); err != nil {
		t.Fatal(err)
	}
	if mustGet(t, s, c.ID).ParentID != "" || len(s.Children(parent.ID)) != 2 {
		t.Fatal("c didn't leave")
	}
	if _, err := s.SetParent(b.ID, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetTodo(parent.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a parent of one stayed: %v", err)
	}
	if got := mustGet(t, s, a.ID).ParentID; got != "" {
		t.Fatalf("its last task kept the parent: %q", got)
	}
}

func TestDeleteParentUngroups(t *testing.T) {
	t.Parallel()
	s, p := parentStore(t)
	a, b := mustDraft(t, s, p.ID, "a"), mustDraft(t, s, p.ID, "b")
	parent, err := s.GroupTodos(p.ID, "", "Group", []string{a.ID, b.ID})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.DeleteTodo(parent.ID); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{a.ID, b.ID} {
		if got := mustGet(t, s, id).ParentID; got != "" {
			t.Errorf("%s still names the deleted parent", id)
		}
	}
	// And Ungroup does the same.
	parent, err = s.GroupTodos(p.ID, "", "Again", []string{a.ID, b.ID})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Ungroup(parent.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetTodo(parent.ID); !errors.Is(err, ErrNotFound) || mustGet(t, s, a.ID).ParentID != "" {
		t.Fatal("Ungroup left the parent")
	}
	if err := s.Ungroup(a.ID); !errors.Is(err, ErrBadParent) {
		t.Errorf("ungroup a task: %v", err)
	}
}

func TestParentsSurviveAReload(t *testing.T) {
	t.Parallel()
	s, p, path := findingStore(t)
	a, b := mustDraft(t, s, p.ID, "a"), mustDraft(t, s, p.ID, "b")
	parent, err := s.GroupTodos(p.ID, "", "Group", []string{a.ID, b.ID})
	if err != nil {
		t.Fatal(err)
	}
	s.Close()
	s2 := openTest(t, path)
	if got := mustGet(t, s2, parent.ID); !got.IsParent() {
		t.Fatalf("parent after a reload: %+v", got)
	}
	if got := mustGet(t, s2, a.ID).ParentID; got != parent.ID {
		t.Fatalf("child after a reload: %q", got)
	}
}

func TestScanFindingsGoUnderOneParent(t *testing.T) {
	t.Parallel()
	s, p := parentStore(t)
	known := mustReport(t, s, model.Issue{ProjectID: p.ID, Title: "Old one", Type: model.IssueBug, Severity: model.SevLow, File: "x.go", Source: "scan:security"}, model.UpsertNew)
	_, out, err := s.ReportFindingsUnder(p.ID, "scan:security", "Scan security, Dec 2", []model.Issue{
		{Title: "SQL injection", Type: model.IssueVuln, Severity: model.SevHigh, File: "db.go"},
		{Title: "Weak hash", Type: model.IssueVuln, Severity: model.SevMedium, File: "auth.go"},
		{Title: "Old one", Type: model.IssueBug, Severity: model.SevLow, File: "x.go"},
	})
	if err != nil {
		t.Fatal(err)
	}
	pid := out[0].Todo.ParentID
	if pid == "" || out[1].Todo.ParentID != pid {
		t.Fatalf("new drafts' parents: %q %q", pid, out[1].Todo.ParentID)
	}
	if out[2].Todo.ID != known.ID || out[2].Todo.ParentID != "" {
		t.Fatalf("a bumped draft moved: %+v", out[2].Todo)
	}
	parent := mustGet(t, s, pid)
	if !parent.IsParent() || parent.Title != "Scan security, Dec 2" || len(parent.Tags) != 1 || parent.Tags[0] != "scan:security" {
		t.Fatalf("scan parent: %+v", parent)
	}
	for _, o := range out[:2] {
		if !hasTags(o.Todo.Tags, "scan:security", "security") {
			t.Errorf("finding tags lost: %v", o.Todo.Tags)
		}
	}
	// A run that adds nothing new makes no parent.
	before := len(s.ListTodos(p.ID))
	if _, _, err := s.ReportFindingsUnder(p.ID, "scan:security", "Scan security, Dec 3", []model.Issue{{Title: "Old one", Type: model.IssueBug, Severity: model.SevLow, File: "x.go"}}); err != nil {
		t.Fatal(err)
	}
	if after := len(s.ListTodos(p.ID)); after != before {
		t.Fatalf("a run with nothing new added %d tasks", after-before)
	}
}

func hasTags(tags []string, want ...string) bool {
	for _, w := range want {
		found := false
		for _, x := range tags {
			if x == w {
				found = true
			}
		}
		if !found {
			return false
		}
	}
	return true
}
