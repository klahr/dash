package queue

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/klahr/dash/internal/model"
)

// waitStep waits for todo id's merge step to satisfy ok.
func (h *harness) waitStep(id, what string, ok func(*model.MergeStep) bool) model.Todo {
	h.t.Helper()
	deadline := time.Now().Add(waitTimeout)
	for {
		td, err := h.st.GetTodo(id)
		if err == nil && ok(td.MergeStep) {
			return td
		}
		if time.Now().After(deadline) {
			h.t.Fatalf("todo %s: want merge step %s, got %s (status %s, error %q)", id, what, stepString(td.MergeStep), td.Status, td.Error)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func stepString(s *model.MergeStep) string {
	if s == nil {
		return "none"
	}
	ahead := ""
	if s.Ahead != nil {
		ahead = " after #" + s.Ahead.ID + " " + s.Ahead.Name
	}
	return fmt.Sprintf("%s %d%s (batch %d)", s.Step, s.Position, ahead, s.Batch)
}

// waiting is a merge step check: waiting at pos, after ahead (nil: none).
func waiting(pos int, ahead *model.Todo) func(*model.MergeStep) bool {
	return func(s *model.MergeStep) bool {
		if s == nil || s.Step != model.MergeStepWaiting || s.Position != pos {
			return false
		}
		if ahead == nil {
			return s.Ahead == nil
		}
		return s.Ahead != nil && s.Ahead.ID == ahead.ID && s.Ahead.Name == ahead.Title
	}
}

func atStep(step string) func(*model.MergeStep) bool {
	return func(s *model.MergeStep) bool { return s != nil && s.Step == step }
}

// gate is a test command that waits while the file it returns exists.
func gate(t *testing.T) (cmd, file string) {
	file = filepath.ToSlash(filepath.Join(t.TempDir(), "hold"))
	return fmt.Sprintf("while [ -e '%s' ]; do sleep 0.05; done", file), file
}

// Tasks waiting in a project's merge queue know their place in it and the
// task ahead of them; as each one leaves, those behind it move up.
func TestMergeStepPositionsShiftAsTasksLand(t *testing.T) {
	slow(t)
	parallel(t)

	titles := []string{"a", "b", "c"}
	cmd, hold := gate(t)
	h := newHarness(t, byTitle(t, titles, ownFile), model.Project{Name: "p", TestCommand: cmd})
	tds := h.reviewed(titles...)
	a, b, c := tds[0], tds[1], tds[2]

	release := h.holdMerges()
	for _, td := range tds {
		h.approve(td.ID)
	}
	h.waitStep(a.ID, "1st", waiting(1, nil))
	h.waitStep(b.ID, "2nd after a", waiting(2, &a))
	h.waitStep(c.ID, "3rd after b", waiting(3, &b))

	// a's tests passed on its commit in review, so it lands at once; b
	// has main with a in it to test, which waits on the gate.
	write(t, filepath.Dir(hold), "hold", "")
	release()
	h.waitFor(a.ID, model.StatusMerged)
	h.waitStep(b.ID, "testing", atStep(model.MergeStepTesting))
	h.waitStep(c.ID, "2nd after b", waiting(2, &b))

	if err := os.Remove(hold); err != nil {
		t.Fatal(err)
	}
	for _, td := range tds {
		if got := h.waitFor(td.ID, model.StatusMerged); got.MergeStep != nil {
			t.Errorf("%s still has merge step %s once merged", td.Title, stepString(got.MergeStep))
		}
	}
}

// Tasks tested together in a batch say so, and how many there are.
func TestMergeStepBatch(t *testing.T) {
	slow(t)
	parallel(t)

	titles := []string{"a", "b", "c"}
	cmd, hold := gate(t)
	h := newHarness(t, byTitle(t, titles, ownFile), model.Project{Name: "p", MergeBatch: 3, TestCommand: cmd})
	tds := h.reviewed(titles...)

	release := h.holdMerges()
	for _, td := range tds {
		h.approve(td.ID)
	}
	write(t, filepath.Dir(hold), "hold", "")
	release()
	for _, td := range tds {
		h.waitStep(td.ID, "a batch of 3", func(s *model.MergeStep) bool {
			return s != nil && s.Step == model.MergeStepBatch && s.Batch == 3
		})
	}
	if err := os.Remove(hold); err != nil {
		t.Fatal(err)
	}
	for _, td := range tds {
		if got := h.waitFor(td.ID, model.StatusMerged); got.MergeStep != nil {
			t.Errorf("%s still has merge step %s once merged", td.Title, stepString(got.MergeStep))
		}
	}
}

// A merge waiting for uncommitted changes in the project's folder says so,
// and the task behind it moves up meanwhile.
func TestMergeStepDirtyCheckout(t *testing.T) {
	slow(t)
	parallel(t)

	h := newHarness(t, byTitle(t, []string{"a", "b"}, ownFile), model.Project{Name: "p"})
	tds := h.reviewed("a", "b")
	a, b := tds[0], tds[1]
	write(t, h.proj.Path, "a.txt", "mine\n")

	release := h.holdMerges()
	h.approve(a.ID)
	h.waitStep(a.ID, "1st", waiting(1, nil))
	release()
	h.waitStep(a.ID, "dirty", atStep(model.MergeStepDirty))

	// b, queued while a waits outside the line, is first in it.
	h.approve(b.ID)
	h.waitFor(b.ID, model.StatusMerged)
	if got, _ := h.st.GetTodo(a.ID); got.MergeStep == nil || got.MergeStep.Step != model.MergeStepDirty {
		t.Errorf("a: merge step %s, want still dirty", stepString(got.MergeStep))
	}

	if err := os.Remove(filepath.Join(h.proj.Path, "a.txt")); err != nil {
		t.Fatal(err)
	}
	if got := h.waitFor(a.ID, model.StatusMerged); got.MergeStep != nil {
		t.Errorf("a still has merge step %s once merged", stepString(got.MergeStep))
	}
}
