package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/klahr/dash/internal/model"
)

// groupSmall is a SmallClaude that groups drafts with a set reply.
type groupSmall struct {
	fakeSmall
	reply string
	err   error
	input string
}

func (g *groupSmall) Group(_ context.Context, input string) (string, error) {
	g.input = input
	return g.reply, g.err
}

// Proposing groups changes nothing; combining them makes one task of each
// group, the most severe draft kept; the drafts in no group stay.
func TestGroupAndCombineEndpoints(t *testing.T) {
	parallel(t)

	s, _, p := boardServer(t)
	h := loggedIn(t, s.Routes())
	issue := func(title, file string, sev model.Severity) string {
		o, err := raw(s).ReportFinding(model.Issue{ProjectID: p.ID, Title: title, Type: model.IssueBug, Severity: sev, File: file, Source: "scan:lint"})
		if err != nil {
			t.Fatal(err)
		}
		return o.Todo.ID
	}
	a1 := issue("Unchecked error in a1", "pkg/a/one.go", model.SevLow)
	a2 := issue("Unchecked error in a2", "pkg/a/two.go", model.SevHigh)
	a3 := issue("Unchecked error in a3", "pkg/a/three.go", model.SevMedium)
	b1 := issue("Dead code in b1", "pkg/b/one.go", model.SevLow)
	b2 := issue("Dead code in b2", "pkg/b/two.go", model.SevMedium)
	c1 := issue("Typo in README", "README.md", model.SevInfo)
	all := []string{a1, a2, a3, b1, b2, c1}
	ids, _ := json.Marshal(all)
	base := "/api/projects/" + p.ID + "/todos"

	propose := func() model.GroupProposal {
		t.Helper()
		w := do(t, h, "POST", base+"/group", `{"ids":`+string(ids)+`}`)
		var out model.GroupProposal
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil || w.Code != http.StatusOK {
			t.Fatalf("propose: %d %s", w.Code, w.Body)
		}
		return out
	}

	// Without Claude here, the rules group them: by directory.
	got := propose()
	if got.By != model.GroupedByRules || len(got.Groups) != 2 ||
		!slices.Equal(got.Groups[0].IDs, []string{a2, a3, a1}) || !slices.Equal(got.Groups[1].IDs, []string{b2, b1}) ||
		!slices.Equal(got.Alone, []string{c1}) {
		t.Fatalf("by rules: %+v", got)
	}
	// Proposing changed nothing.
	for _, id := range all {
		if td, err := raw(s).GetTodo(id); err != nil || td.Status != model.StatusDraft {
			t.Fatalf("after proposing, %s: %+v %v", id, td, err)
		}
	}

	// Claude's answer is used when it is valid…
	g := &groupSmall{reply: `[{"name":"Error handling","ids":["` + a1 + `","` + b1 + `"]}]`}
	s.Small = g
	got = propose()
	if got.By != model.GroupedByClaude || len(got.Groups) != 1 || got.Groups[0].Name != "Error handling" || len(got.Alone) != 4 {
		t.Fatalf("by Claude: %+v", got)
	}
	if !strings.Contains(g.input, `"file":"pkg/a/one.go"`) || !strings.Contains(g.input, `"id":"`+c1+`"`) {
		t.Errorf("Claude was sent %q", g.input)
	}
	// … and the rules' when it names a draft not asked about, or fails.
	g.reply = `[{"name":"x","ids":["` + a1 + `","someone-else"]}]`
	if got = propose(); got.By != model.GroupedByRules {
		t.Fatalf("an unknown id: %+v", got)
	}
	g.err = errors.New("offline")
	if got = propose(); got.By != model.GroupedByRules {
		t.Fatalf("Claude failed: %+v", got)
	}

	// Bad requests: one draft, another project's or an unknown task, a draft in two groups.
	if w := do(t, h, "POST", base+"/group", `{"ids":["`+a1+`"]}`); w.Code != http.StatusBadRequest {
		t.Fatalf("one draft: %d %s", w.Code, w.Body)
	}
	if w := do(t, h, "POST", base+"/group", `{"ids":["`+a1+`","nope"]}`); w.Code != http.StatusNotFound {
		t.Fatalf("unknown: %d %s", w.Code, w.Body)
	}
	two := `{"groups":[{"name":"x","ids":["` + a1 + `","` + a2 + `"]},{"name":"y","ids":["` + a2 + `","` + b1 + `"]}]}`
	if w := do(t, h, "POST", base+"/combine-groups", two); w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "y:") {
		t.Fatalf("a draft in two groups: %d %s", w.Code, w.Body)
	}
	single := `{"groups":[{"name":"x","ids":["` + a1 + `","` + a2 + `"]},{"name":"y","ids":["` + b1 + `"]}]}`
	if w := do(t, h, "POST", base+"/combine-groups", single); w.Code != http.StatusBadRequest {
		t.Fatalf("a group of one: %d %s", w.Code, w.Body)
	}
	// Nothing was combined by the refused requests: every group is checked first.
	if td, err := raw(s).GetTodo(a1); err != nil || len(td.Finding.Issues) != 1 {
		t.Fatalf("a1 after refused combines: %+v %v", td, err)
	}

	// Combine the rules' groups, given least severe first: the most severe is kept.
	body, _ := json.Marshal(map[string]any{"groups": []model.DraftGroup{{Name: "pkg/a", IDs: []string{a1, a3, a2}}, {Name: "pkg/b", IDs: []string{b1, b2}}}})
	w := do(t, h, "POST", base+"/combine-groups", string(body))
	var out CombinedGroups
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil || w.Code != http.StatusOK {
		t.Fatalf("combine: %d %s", w.Code, w.Body)
	}
	if out.Drafts != 5 || len(out.Tasks) != 2 || out.Tasks[0].ID != a2 || out.Tasks[1].ID != b2 ||
		len(out.Tasks[0].Finding.Issues) != 3 || len(out.Tasks[1].Finding.Issues) != 2 {
		t.Fatalf("combined: %+v", out)
	}
	for _, id := range []string{a1, a3, b1} {
		if _, err := raw(s).GetTodo(id); err == nil {
			t.Errorf("%s is still there", id)
		}
	}
	if td, err := raw(s).GetTodo(c1); err != nil || td.Status != model.StatusDraft {
		t.Errorf("the draft alone: %+v %v", td, err)
	}
}
