package dispatch

import (
	"encoding/json"
	"testing"

	"github.com/klahr/dash/internal/perm"
)

// The hub allows a task's call to a remote MCP server once per approval of
// that very call (same tool, same input), or every call to a tool approved
// "always", and nothing else.
func TestExtCallAllowed(t *testing.T) {
	d := &Dispatcher{}
	tool := ExtToolName("ext_tracker", "delete_issue")
	if d.ExtCallAllowed("t1", "p", tool, json.RawMessage(`{"id":7}`)) {
		t.Fatal("allowed with no approval")
	}
	d.grantExt(perm.Request{TodoID: "t1", ProjectID: "p", Tool: "mcp__ext_tracker__delete_issue", Input: json.RawMessage(`{"id": 7, "why": "dup"}`)}, false, false)
	if d.ExtCallAllowed("t1", "p", tool, json.RawMessage(`{"id":8,"why":"dup"}`)) {
		t.Fatal("allowed with other input")
	}
	if d.ExtCallAllowed("t2", "p", tool, json.RawMessage(`{"why":"dup","id":7}`)) {
		t.Fatal("allowed for another task")
	}
	if !d.ExtCallAllowed("t1", "p", tool, json.RawMessage(`{"why":"dup","id":7}`)) {
		t.Fatal("the approved call refused")
	}
	if d.ExtCallAllowed("t1", "p", tool, json.RawMessage(`{"why":"dup","id":7}`)) {
		t.Fatal("one approval allowed two calls")
	}

	d.grantExt(perm.Request{TodoID: "t1", ProjectID: "p", Tool: "mcp__ext_tracker__list_issues"}, true, false)
	list := ExtToolName("ext_tracker", "list_issues")
	for range 2 {
		if !d.ExtCallAllowed("t1", "p", list, json.RawMessage(`{"q":"x"}`)) {
			t.Fatal("a tool allowed always refused")
		}
	}
	if d.ExtCallAllowed("t1", "p", tool, nil) {
		t.Fatal("always for one tool allowed another")
	}
}
