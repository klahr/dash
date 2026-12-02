package queue

import (
	"context"
	"slices"
	"testing"

	"github.com/klahr/dash/internal/model"
)

// Live names only the tasks with work in this process (Claude, tests or a
// merge job), not those whose stored status alone says running or merging,
// as one left by a crash is: a runner's update waits for Live alone.
func TestLiveIsWorkInThisProcessNotStoredStatus(t *testing.T) {
	parallel(t)

	e, st, _, p := pacedEngine(t)
	stuck := queued(t, st, p)
	if _, err := st.SetStatus(stuck.ID, model.StatusInProgress, ""); err != nil {
		t.Fatal(err)
	}
	merging := queued(t, st, p)
	if _, err := st.SetStatus(merging.ID, model.StatusMerging, ""); err != nil {
		t.Fatal(err)
	}
	m := &MergeQueue{Store: st}
	if got := e.Live(); len(got) != 0 {
		t.Errorf("tasks only marked running are live: %v", got)
	}
	if got := m.Live(); len(got) != 0 {
		t.Errorf("tasks only marked merging are live: %v", got)
	}

	// A running task and its tests count once; a queued merge job counts.
	_, cancel := context.WithCancel(context.Background())
	defer cancel()
	e.mu.Lock()
	e.running["a"], e.running["test:a"], e.running["test:b"] = cancel, cancel, cancel
	e.mu.Unlock()
	if got := e.Live(); !slices.Equal(got, []string{"a", "b"}) {
		t.Errorf("live %v, want a and b", got)
	}
	m.track(merging.ID, 1)
	if got := m.Live(); !slices.Equal(got, []string{merging.ID}) {
		t.Errorf("merging %v, want %s", got, merging.ID)
	}
	m.track(merging.ID, -1)
	if got := m.Live(); len(got) != 0 {
		t.Errorf("after its job: %v", got)
	}
}
