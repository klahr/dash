package dispatch

import (
	"testing"

	"github.com/klahr/dash/internal/model"
)

// A runner's merge step reaches the hub with the task ahead by its hub id,
// and with no name at all when that task isn't one of the hub's.
func TestHubMergeStep(t *testing.T) {
	if hubMergeStep(nil) != nil {
		t.Error("no step should stay none")
	}
	in := &model.MergeStep{Step: model.MergeStepWaiting, Position: 2,
		Ahead: &model.TaskRef{ID: "r1", HubID: "h1", Name: "Fix X"}}
	got := hubMergeStep(in)
	if got.Position != 2 || got.Ahead == nil || got.Ahead.ID != "h1" || got.Ahead.Name != "Fix X" {
		t.Errorf("got %+v (ahead %+v), want position 2 after h1 Fix X", got, got.Ahead)
	}
	if in.Ahead.ID != "r1" {
		t.Error("the runner's step was changed")
	}
	local := hubMergeStep(&model.MergeStep{Step: model.MergeStepWaiting, Position: 2,
		Ahead: &model.TaskRef{ID: "r2", Name: "Owner's own task"}})
	if local.Ahead != nil || local.Position != 2 {
		t.Errorf("a task ahead that isn't the hub's must not be named: %+v", local.Ahead)
	}
}
