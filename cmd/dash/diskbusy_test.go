package main

import (
	"path/filepath"
	"testing"

	"github.com/klahr/dash/internal/model"
	"github.com/klahr/dash/internal/queue"
	"github.com/klahr/dash/internal/runner"
	"github.com/klahr/dash/internal/store"
)

type nopPublisher struct{}

func (nopPublisher) Publish(model.Event) {}

// The disk monitor's Busy counts work running in this process, not stored
// statuses: a task left in progress or merging by a crash has nothing
// running and mustn't keep the Go build cache from being trimmed forever.
func TestDiskMonitorBusyIsLiveWorkNotStoredStatus(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "dash.db"), nopPublisher{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	p, err := st.CreateProject(model.Project{Name: "p", Path: t.TempDir(), DefaultBranch: "main"})
	if err != nil {
		t.Fatal(err)
	}
	for _, status := range []model.TodoStatus{model.StatusInProgress, model.StatusMerging} {
		td, err := st.CreateTodo(model.Todo{ProjectID: p.ID, Title: "x", Prompt: "x"})
		if err == nil {
			_, err = st.SetStatus(td.ID, model.StatusQueued, "")
		}
		if err == nil {
			_, err = st.SetStatus(td.ID, status, "")
		}
		if err != nil {
			t.Fatal(err)
		}
	}

	procs := runner.NewManager(nopPublisher{})
	t.Cleanup(procs.StopAll)
	merges := queue.NewMergeQueue(st, nil, nopPublisher{}, nil, 1)
	merges.WorktreeRoot = t.TempDir()
	a := &app{
		o:      &options{projectRoot: t.TempDir()},
		st:     st,
		procs:  procs,
		merges: merges,
		todos:  queue.NewTodoEngine(&queue.TodoEngine{Store: st}),
	}
	m := a.newDiskMonitor("x")

	if m.Busy() {
		t.Error("busy with only stored in-progress and merging rows")
	}

	if _, err := procs.StartTask(p.ID, "", "sleep 60"); err != nil {
		t.Fatal(err)
	}
	if !m.Busy() {
		t.Error("not busy while a task process runs")
	}
}
