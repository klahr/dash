package mcptools

import "testing"

func TestSplitToolName(t *testing.T) {
	for _, c := range []struct {
		name, server, tool string
		ok                 bool
	}{
		{ToolName("dash_board", "create_todo"), "dash_board", "create_todo", true},
		{"mcp__lsp__find__refs", "lsp", "find__refs", true},
		{"create_todo", "", "", false},
		{"mcp__dash_board", "", "", false},
		{"mcp____tool", "", "", false},
		{"mcp__server__", "", "", false},
	} {
		s, tl, ok := SplitToolName(c.name)
		if s != c.server || tl != c.tool || ok != c.ok {
			t.Errorf("SplitToolName(%q) = %q, %q, %v; want %q, %q, %v", c.name, s, tl, ok, c.server, c.tool, c.ok)
		}
	}
}
