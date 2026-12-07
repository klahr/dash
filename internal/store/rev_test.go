package store

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/klahr/dash/internal/model"
)

// Every write of a todo raises its Rev, even several in the same
// microsecond, and the Rev is kept with it across a reopen.
func TestTodoRevRisesOnEveryWrite(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "dash.db")
	s, err := Open(path, nil)
	if err != nil {
		t.Fatal(err)
	}
	p, err := s.CreateProject(model.Project{Name: "p"})
	if err != nil {
		t.Fatal(err)
	}
	td, err := s.CreateTodo(model.Todo{ProjectID: p.ID, Title: "t", Prompt: "p"})
	if err != nil {
		t.Fatal(err)
	}
	if td.Rev < time.Now().Add(-time.Minute).UnixMicro() {
		t.Fatalf("new todo's rev = %d, want about now in microseconds", td.Rev)
	}
	last := td.Rev
	for _, st := range []model.TodoStatus{model.StatusQueued, model.StatusInProgress, model.StatusReview, model.StatusMerging, model.StatusReview} {
		td, err = s.SetStatus(td.ID, st, "")
		if err != nil {
			t.Fatal(err)
		}
		if td.Rev <= last {
			t.Fatalf("to %s: rev %d, want above %d", st, td.Rev, last)
		}
		if got, _ := s.GetTodo(td.ID); got.Rev != td.Rev {
			t.Fatalf("stored rev %d, returned %d", got.Rev, td.Rev)
		}
		last = td.Rev
	}
	s.Close()

	s, err = Open(path, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if got, _ := s.GetTodo(td.ID); got.Rev != last {
		t.Fatalf("after a reopen: rev %d, want %d", got.Rev, last)
	}
	td, err = s.SetStatus(td.ID, model.StatusMerging, "")
	if err != nil || td.Rev <= last {
		t.Fatalf("after a reopen: rev %d (%v), want above %d", td.Rev, err, last)
	}
}

func TestNextRev(t *testing.T) {
	t.Parallel()

	now := time.UnixMicro(1_000_000)
	if got := model.NextRev(0, now); got != 1_000_000 {
		t.Errorf("first rev = %d", got)
	}
	if got := model.NextRev(1_000_000, now); got != 1_000_001 {
		t.Errorf("same microsecond: %d", got)
	}
	if got := model.NextRev(5_000_000, now); got != 5_000_001 {
		t.Errorf("clock went back: %d", got)
	}
}
