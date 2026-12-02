package model

import (
	"fmt"
	"strings"
)

// Parent tasks group related tasks on the Board under one card that opens
// and closes. A parent (Kind KindParent) has a title and an optional
// description (its Prompt) and never runs Claude: it has no worktree,
// branch, diff, queue or review. Its children name it in their ParentID.
// One level only: a parent can't have a parent.
//
// A parent is a draft while it is open. Its status on the Board comes from
// its children (ParentRollup); when every child is merged or deleted it
// closes on its own: merged when one of them was, deleted when none is left.
//
// A parent queued as one (Queue all) is Held: its tasks stay on its card in
// Drafts as they run, instead of each going to its own column, and the card
// moves to Done only once they are all merged.

// KindParent is the Kind of a parent task.
const KindParent = "parent"

// IsParent reports whether t is a parent task.
func (t Todo) IsParent() bool { return t.Kind == KindParent }

// ParentStatus is a parent's status as its children make it.
type ParentStatus struct {
	// Children is how many children it has; Counts how many are in each
	// status.
	Children int                `json:"children"`
	Counts   map[TodoStatus]int `json:"counts"`
	// Severity is the worst severity of the children's findings or
	// severity tags ("" for none).
	Severity Severity `json:"severity,omitempty"`
	// Summary is Counts in words: "3 drafts · 1 running · 2 done".
	Summary string `json:"summary"`
}

// Done reports whether every child is merged (and there is at least one):
// the parent then closes.
func (p ParentStatus) Done() bool {
	return p.Children > 0 && p.Counts[StatusMerged] == p.Children
}

// parentSummaryOrder is the order, and the words, of ParentStatus.Summary.
var parentSummaryOrder = []struct {
	status         TodoStatus
	single, plural string
}{
	{StatusDraft, "draft", "drafts"},
	{StatusQueued, "queued", "queued"},
	{StatusInProgress, "running", "running"},
	{StatusReview, "in review", "in review"},
	{StatusMerging, "merging", "merging"},
	{StatusFailed, "failed", "failed"},
	{StatusMerged, "done", "done"},
}

// ParentRollup is the status children give their parent.
func ParentRollup(children []Todo) ParentStatus {
	out := ParentStatus{Children: len(children), Counts: map[TodoStatus]int{}}
	for _, c := range children {
		out.Counts[c.Status]++
		if sev := TodoSeverity(c); sev != "" && (out.Severity == "" || sev.Rank() < out.Severity.Rank()) {
			out.Severity = sev
		}
	}
	var parts []string
	for _, o := range parentSummaryOrder {
		n := out.Counts[o.status]
		switch {
		case n == 1:
			parts = append(parts, "1 "+o.single)
		case n > 1:
			parts = append(parts, fmt.Sprintf("%d %s", n, o.plural))
		}
	}
	if len(parts) == 0 {
		out.Summary = "no tasks"
	} else {
		out.Summary = strings.Join(parts, " · ")
	}
	return out
}

// TodoSeverity is t's severity: its finding's worst, else a severity tag
// ("" for none).
func TodoSeverity(t Todo) Severity {
	if sev := t.Finding.Severity(); sev != "" {
		return sev
	}
	var worst Severity
	for _, tag := range t.Tags {
		s := Severity(strings.ToLower(tag))
		if s.Rank() < 5 && (worst == "" || s.Rank() < worst.Rank()) {
			worst = s
		}
	}
	return worst
}

// ParentTitle is a short title for a new parent grouping tasks, when it
// isn't given one: the first titled task's name, else "Group".
func ParentTitle(tasks ...Todo) string {
	for _, t := range tasks {
		if name := strings.TrimSpace(t.Name(60)); name != "" {
			return name
		}
	}
	return "Group"
}
