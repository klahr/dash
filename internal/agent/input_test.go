package agent

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestCapInput(t *testing.T) {
	t.Parallel()

	small := json.RawMessage(`{"command":"ls <x> && pwd"}`)
	if got := CapInput(small, 100, 20, "…"); string(got) != string(small) {
		t.Errorf("input with nothing to cut changed: %s", got)
	}

	// Nested strings are cut too, and nested values kept: a MultiEdit's edits.
	long := strings.Repeat("x", 500)
	in := json.RawMessage(`{"file_path":"a.go","edits":[{"old_string":"` + long + `","new_string":"y"}]}`)
	var got struct {
		FilePath string `json:"file_path"`
		Edits    []struct {
			Old string `json:"old_string"`
			New string `json:"new_string"`
		} `json:"edits"`
	}
	b := CapInput(in, 1000, 20, "…")
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatalf("cut input %s: %v", b, err)
	}
	if got.FilePath != "a.go" || len(got.Edits) != 1 || got.Edits[0].New != "y" ||
		got.Edits[0].Old != strings.Repeat("x", 20)+"…" || !strings.HasSuffix(got.Edits[0].Old, "…") {
		t.Errorf("cut input: %+v", got)
	}

	if b := CapInput(in, 50, 20, "…"); b != nil {
		t.Errorf("input still too big once cut: %s", b)
	}
	if b := CapInput(json.RawMessage(`{"a":`+strings.Repeat(" ", 50)), 1000, 20, "…"); b != nil {
		t.Errorf("not JSON: %s", b)
	}
}
