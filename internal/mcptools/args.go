package mcptools

import (
	"encoding/json"
	"strings"
)

// ToolName is how Claude Code names tool on MCP server server, in
// --allowedTools and permission rules.
func ToolName(server, tool string) string { return "mcp__" + server + "__" + tool }

// SplitToolName is the server and tool a name made by ToolName names,
// split at the first "__" after "mcp__"; ok is false for a name that isn't
// one, or that leaves the server or tool empty.
func SplitToolName(name string) (server, tool string, ok bool) {
	rest, ok := strings.CutPrefix(name, "mcp__")
	if !ok {
		return "", "", false
	}
	server, tool, ok = strings.Cut(rest, "__")
	if !ok || server == "" || tool == "" {
		return "", "", false
	}
	return server, tool, true
}

// AllowedToolArgs are the claude arguments that allow tools on server
// without asking: "--allowedTools", name, … for each one.
func AllowedToolArgs(server string, tools ...string) []string {
	out := make([]string, 0, 2*len(tools))
	for _, t := range tools {
		out = append(out, "--allowedTools", ToolName(server, t))
	}
	return out
}

// ConfigArgs are the claude arguments that give a run the MCP servers
// servers (name → server config); none when there are none.
func ConfigArgs(servers map[string]any) []string {
	if len(servers) == 0 {
		return nil
	}
	cfg, _ := json.Marshal(map[string]any{"mcpServers": servers})
	return []string{"--mcp-config", string(cfg)}
}
