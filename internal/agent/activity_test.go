package agent

import (
	"encoding/json"
	"testing"

	"github.com/klahr/dash/internal/model"
)

func TestActivityKind(t *testing.T) {
	t.Parallel()

	bash := func(cmd string) model.RunEvent {
		in, _ := json.Marshal(map[string]string{"command": cmd})
		return model.RunEvent{Kind: "tool_use", Tool: "Bash", Input: in}
	}
	tool := func(name, input string) model.RunEvent {
		return model.RunEvent{Kind: "tool_use", Tool: name, Input: json.RawMessage(input)}
	}
	for _, c := range []struct {
		ev   model.RunEvent
		want string
	}{
		{tool("Edit", `{"file_path":"a.go"}`), ActEdit},
		{tool("Write", `{"file_path":"a.go"}`), ActEdit},
		{tool("MultiEdit", `{}`), ActEdit},
		{tool("Read", `{"file_path":"a.go"}`), ActRead},
		{tool("Grep", `{"pattern":"x"}`), ActSearch},
		{tool("Glob", `{"pattern":"*.go"}`), ActSearch},
		{tool("WebFetch", `{"url":"https://example.com"}`), ActWeb},
		{tool("WebSearch", `{"query":"x"}`), ActWeb},
		{tool("Task", `{"description":"look"}`), ActTask},
		{tool("Agent", `{}`), ActTask},
		{tool("TodoWrite", `{"todos":[]}`), ActThink},
		{tool("ExitPlanMode", `{}`), ActThink},
		{tool("Task", `{"title":"Thinking","kind":"think"}`), ActThink}, // an ACP think call
		{tool("mcp__dash_board__run_tests", `{}`), ActTest},
		{tool("mcp__lsp__find_references", `{}`), ActSearch},
		{tool("mcp__dash_board__report_issue", `{}`), ""},
		{tool("Other", `{}`), ""},
		{tool("Bash", `{}`), ActShell},
		{tool("PowerShell", `{"command":"go test ./..."}`), ActTest},
		{model.RunEvent{Kind: "text", Text: "go test"}, ""},

		{bash("go test ./..."), ActTest},
		{bash("go test -short ./internal/api 2>&1 | tail -20"), ActTest},
		{bash("cd web && npm test"), ActTest},
		{bash("npm run lint"), ActTest},
		{bash("CGO_ENABLED=0 go vet ./..."), ActTest},
		{bash("go run honnef.co/go/tools/cmd/staticcheck@v0.8.2 ./..."), ActTest},
		{bash("gofmt -l ."), ActTest},
		{bash("./scripts/check.sh"), ActTest},
		{bash(`for f in web/static/*.js; do node --check "$f"; done`), ActTest},
		{bash("timeout 300 pytest -q"), ActTest},
		{bash("python -m pytest tests"), ActTest},
		{bash("cargo clippy"), ActTest},
		{bash("go build ./..."), ActBuild},
		{bash("npm run build"), ActBuild},
		{bash("npm ci"), ActBuild},
		{bash("make"), ActBuild},
		{bash("docker build -t x ."), ActBuild},
		{bash("git status"), ActGit},
		{bash("git diff | head -50"), ActGit},
		{bash("gh pr view 12"), ActGit},
		{bash("git stash && go test ./... "), ActTest},
		{bash("ls -la"), ActShell},
		{bash("cat go.mod"), ActShell},
		{bash("go run ./cmd/dash"), ActShell},
	} {
		if got := ActivityKind(c.ev); got != c.want {
			t.Errorf("%s %s: %q, want %q", c.ev.Tool, c.ev.Input, got, c.want)
		}
	}
}
