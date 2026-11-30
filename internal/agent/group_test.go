package agent

import (
	"reflect"
	"strings"
	"testing"

	"github.com/klahr/dash/internal/model"
)

func groupDrafts() []GroupDraft {
	d := func(id, sev, source, file, rule string) GroupDraft {
		g := GroupDraft{ID: id, Title: "Fix " + id, Source: source, Severity: model.Severity(sev)}
		if file != "" || rule != "" {
			g.Issues = []GroupIssue{{File: file, Rule: rule}}
		}
		return g
	}
	return []GroupDraft{
		d("a", "low", "scan:quality", "web/static/app/tags.js", "dead-code/unused"),
		d("b", "high", "scan:quality", "web/static/app/board.js", "style/naming"),
		d("c", "medium", "scan:security", "web/static/app/tags.js", "xss"),
		d("d", "low", "scan:quality", "internal/api/x.go", "dead-code/param"),
		d("e", "low", "scan:quality", "internal/store/y.go", "dead-code:var"),
		d("f", "", "", "", ""),
		d("g", "info", "scan:quality", "README.md", "docs"),
	}
}

func TestParseGroups(t *testing.T) {
	drafts := groupDrafts()
	reply := "Here you go:\n```json\n" + `[
		{"name": "  \"Board UI fixes.\" ", "ids": ["a", "b", "a"]},
		{"name": "", "ids": ["d", "e", "b"]},
		{"name": "Lonely", "ids": ["c", "a"]}
	]` + "\n```"
	got, err := ParseGroups(reply, drafts)
	if err != nil {
		t.Fatal(err)
	}
	want := model.GroupProposal{
		By: model.GroupedByClaude,
		Groups: []model.DraftGroup{
			// Most severe first: b (high) before a (low); a named twice is in it once.
			{Name: "Board UI fixes", IDs: []string{"b", "a"}},
			// b was taken; a nameless group is named.
			{Name: "Group 2", IDs: []string{"d", "e"}},
		},
		// "Lonely" kept only c (a was taken): dropped, c alone.
		Alone: []string{"c", "f", "g"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("ParseGroups = %+v\nwant %+v", got, want)
	}

	for _, bad := range []string{
		`[{"name":"x","ids":["a","zzz"]}]`, // an id not asked about
		`no groups here`,
		`[{"name": 3}]`,
		`[{"name":"x","ids":[]}]`,
		`[{"title":"Add the users table","prompt":"…"}]`, // a split's answer
	} {
		if _, err := ParseGroups(bad, drafts); err == nil {
			t.Errorf("ParseGroups(%q) should fail", bad)
		}
	}
	// No group at all is a valid answer: every draft alone.
	if got, err := ParseGroups("[]", drafts); err != nil || len(got.Groups) != 0 || len(got.Alone) != len(drafts) {
		t.Errorf("ParseGroups([]) = %+v, %v", got, err)
	}
}

func TestHeuristicGroups(t *testing.T) {
	got := HeuristicGroups(groupDrafts())
	want := model.GroupProposal{
		By: model.GroupedByRules,
		Groups: []model.DraftGroup{
			// Same source and directory; c is in it too but from another scan.
			{Name: "web/static/app", IDs: []string{"b", "a"}},
			// The rest, by rule prefix: d and e are dead code in different directories.
			{Name: "dead-code", IDs: []string{"d", "e"}},
		},
		Alone: []string{"c", "f", "g"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("HeuristicGroups = %+v\nwant %+v", got, want)
	}

	// A large bucket is split into groups of at most six.
	var many []GroupDraft
	for _, id := range strings.Split("1 2 3 4 5 6 7 8 9 10 11 12 13 14", " ") {
		many = append(many, GroupDraft{ID: id, Source: "scan:q", Issues: []GroupIssue{{File: "pkg/f" + id + ".go"}}})
	}
	got = HeuristicGroups(many)
	if len(got.Groups) != 3 || len(got.Alone) != 0 {
		t.Fatalf("14 drafts in one directory: %+v", got)
	}
	n := 0
	for _, g := range got.Groups {
		if len(g.IDs) > 6 || len(g.IDs) < 2 || !strings.HasPrefix(g.Name, "pkg (") {
			t.Errorf("group %+v", g)
		}
		n += len(g.IDs)
	}
	if n != 14 {
		t.Errorf("%d drafts grouped, want 14", n)
	}
}

func TestGroupDraftOf(t *testing.T) {
	td := model.Todo{ID: "x", Title: " Fix it ", Tags: []string{"bug"}, Finding: &model.Finding{Issues: []model.Issue{
		{Severity: model.SevLow, Source: "scan:q", File: "a.go", Rule: "r1"},
		{Severity: model.SevHigh, Source: "manual"},
	}}}
	got := GroupDraftOf(td)
	want := GroupDraft{ID: "x", Title: "Fix it", Tags: []string{"bug"}, Issues: []GroupIssue{{File: "a.go", Rule: "r1"}}, Source: "scan:q", Severity: model.SevHigh}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("GroupDraftOf = %+v, want %+v", got, want)
	}
	if in := GroupInput([]GroupDraft{got}); in != `{"id":"x","title":"Fix it","tags":["bug"],"issues":[{"file":"a.go","rule":"r1"}]}`+"\n" {
		t.Errorf("GroupInput = %q", in)
	}
}
