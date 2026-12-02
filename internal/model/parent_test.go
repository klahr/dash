package model

import (
	"encoding/json"
	"testing"
)

func TestParentRollup(t *testing.T) {
	kids := []Todo{
		{Status: StatusDraft}, {Status: StatusDraft}, {Status: StatusDraft, Tags: []string{"low"}},
		{Status: StatusInProgress, Finding: &Finding{Issues: []Issue{{Severity: SevHigh}, {Severity: SevMedium}}}},
		{Status: StatusMerged}, {Status: StatusMerged},
	}
	r := ParentRollup(kids)
	if r.Summary != "3 drafts · 1 running · 2 done" {
		t.Errorf("summary: %q", r.Summary)
	}
	if r.Children != 6 || r.Counts[StatusDraft] != 3 || r.Severity != SevHigh || r.Done() {
		t.Errorf("rollup: %+v", r)
	}
	if one := ParentRollup([]Todo{{Status: StatusReview}}); one.Summary != "1 in review" {
		t.Errorf("one in review: %q", one.Summary)
	}
	if none := ParentRollup(nil); none.Summary != "no tasks" || none.Done() {
		t.Errorf("no children: %+v", none)
	}
	if done := ParentRollup([]Todo{{Status: StatusMerged}, {Status: StatusMerged}}); !done.Done() || done.Summary != "2 done" {
		t.Errorf("all merged: %+v", done)
	}
}

func TestTodoSeverityFromTags(t *testing.T) {
	if got := TodoSeverity(Todo{Tags: []string{"backend", "Medium", "critical"}}); got != SevCritical {
		t.Errorf("worst tag: %q", got)
	}
	if got := TodoSeverity(Todo{Tags: []string{"backend"}}); got != "" {
		t.Errorf("no severity: %q", got)
	}
}

func TestParentTitle(t *testing.T) {
	if got := ParentTitle(Todo{}, Todo{Prompt: "Fix the login\nmore"}); got != "Fix the login" {
		t.Errorf("from a prompt: %q", got)
	}
	if got := ParentTitle(Todo{}); got != "Group" {
		t.Errorf("nothing to go by: %q", got)
	}
}

// Old tasks, saved before parents, load as tasks with no parent.
func TestOldTaskHasNoParent(t *testing.T) {
	var td Todo
	if err := json.Unmarshal([]byte(`{"id":"a","title":"x","status":"draft","goal_id":"g"}`), &td); err != nil {
		t.Fatal(err)
	}
	if td.IsParent() || td.ParentID != "" || td.GoalID != "g" {
		t.Fatalf("old task: %+v", td)
	}
	b, _ := json.Marshal(Todo{ID: "b", Kind: KindParent})
	var back map[string]any
	_ = json.Unmarshal(b, &back)
	if back["kind"] != "parent" || back["parent_id"] != nil {
		t.Fatalf("a parent's JSON: %s", b)
	}
}
