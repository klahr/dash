package store

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/klahr/dash/internal/model"
)

// TestQueuedAt checks the store stamps QueuedAt, from which dispatch measures
// a task's wait for a preferred runner: set when a task is created queued or
// moved into queued, kept while it stays queued, reset when it is queued again.
func TestQueuedAt(t *testing.T) {
	s := openTest(t, filepath.Join(t.TempDir(), "dash.db"))
	p, err := s.CreateProject(model.Project{Name: "p"})
	if err != nil {
		t.Fatal(err)
	}

	q, err := s.CreateQueuedTodo(model.Todo{ProjectID: p.ID, Title: "q"})
	if err != nil {
		t.Fatal(err)
	}
	if q.QueuedAt == nil || !q.QueuedAt.Equal(q.CreatedAt) {
		t.Fatalf("created queued: QueuedAt %v, want %v", q.QueuedAt, q.CreatedAt)
	}

	stale := time.Now().Add(-time.Hour)
	d, err := s.CreateTodo(model.Todo{ProjectID: p.ID, Title: "d", QueuedAt: &stale})
	if err != nil {
		t.Fatal(err)
	}
	if d.QueuedAt != nil {
		t.Fatalf("created draft: QueuedAt %v, want nil", d.QueuedAt)
	}

	before := time.Now()
	d, err = s.UpdateTodo(d.ID, func(td *model.Todo) error { td.Status = model.StatusQueued; return nil })
	if err != nil {
		t.Fatal(err)
	}
	if d.QueuedAt == nil || d.QueuedAt.Before(before) {
		t.Fatalf("draft → queued: QueuedAt %v, want at or after %v", d.QueuedAt, before)
	}

	// Backdate it, as if it had waited an hour, then edit it while queued:
	// neither edit may restart its wait.
	old := time.Now().Add(-time.Hour)
	if _, err := s.UpdateTodo(d.ID, func(td *model.Todo) error { td.QueuedAt = &old; return nil }); err != nil {
		t.Fatal(err)
	}
	d, err = s.UpdateTodo(d.ID, func(td *model.Todo) error { td.Title = "renamed"; return nil })
	if err != nil {
		t.Fatal(err)
	}
	if d.QueuedAt == nil || !d.QueuedAt.Equal(old) {
		t.Fatalf("title edit while queued: QueuedAt %v, want unchanged %v", d.QueuedAt, old)
	}

	// Queued but with no QueuedAt (a task stored before the field): stamped now.
	d, err = s.UpdateTodo(d.ID, func(td *model.Todo) error { td.QueuedAt = nil; return nil })
	if err != nil {
		t.Fatal(err)
	}
	if d.QueuedAt == nil || !d.QueuedAt.After(old) {
		t.Fatalf("queued without QueuedAt: QueuedAt %v, want set after %v", d.QueuedAt, old)
	}

	// Fail it and queue it again: its wait starts over.
	if _, err := s.UpdateTodo(d.ID, func(td *model.Todo) error { td.QueuedAt = &old; return nil }); err != nil {
		t.Fatal(err)
	}
	if _, err := s.UpdateTodo(d.ID, func(td *model.Todo) error { td.Status = model.StatusFailed; return nil }); err != nil {
		t.Fatal(err)
	}
	d, err = s.UpdateTodo(d.ID, func(td *model.Todo) error { td.Status = model.StatusQueued; return nil })
	if err != nil {
		t.Fatal(err)
	}
	if d.QueuedAt == nil || !d.QueuedAt.After(old) {
		t.Fatalf("failed → queued: QueuedAt %v, want moved forward from %v", d.QueuedAt, old)
	}
}
