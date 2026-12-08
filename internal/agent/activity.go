package agent

import (
	"encoding/json"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/klahr/dash/internal/mcptools"
	"github.com/klahr/dash/internal/model"
)

// The kinds of thing an agent does, as ActivityKind names them. They say
// nothing about the code, so the wall shows them in public mode too.
const (
	ActEdit   = "edit"   // changes a file
	ActRead   = "read"   // reads a file
	ActSearch = "search" // looks for files or text
	ActTest   = "test"   // runs tests or checks (go test, npm test, a linter)
	ActBuild  = "build"  // builds or installs (go build, npm run build, make)
	ActShell  = "shell"  // runs another shell command
	ActGit    = "git"    // runs git or gh
	ActWeb    = "web"    // fetches a page or searches the web
	ActThink  = "think"  // plans: a to-do list, plan mode
	ActTask   = "task"   // starts a subagent
)

// ActivityKind is the kind of thing tool call e does (an Act… constant),
// from its tool and, for a shell, its command; "" when it isn't a tool
// call or the tool is one it doesn't know.
func ActivityKind(e model.RunEvent) string {
	if e.Kind != "tool_use" {
		return ""
	}
	var in struct {
		Command string `json:"command"`
		Kind    string `json:"kind"` // an ACP call's kind (acpToolCall.input)
	}
	_ = json.Unmarshal(e.Input, &in)
	if in.Kind == "think" {
		return ActThink
	}
	switch e.Tool {
	case "Edit", "MultiEdit", "Write", "NotebookEdit":
		return ActEdit
	case "Read", "NotebookRead":
		return ActRead
	case "Grep", "Glob", "LS", "ToolSearch":
		return ActSearch
	case "Bash", "PowerShell":
		return commandKind(in.Command)
	case "WebFetch", "WebSearch":
		return ActWeb
	case "Task", "Agent":
		return ActTask
	case "TodoWrite", "EnterPlanMode", "ExitPlanMode":
		return ActThink
	}
	if server, tool, ok := mcptools.SplitToolName(e.Tool); ok {
		switch {
		case strings.Contains(tool, "test"):
			return ActTest
		case server == "lsp":
			return ActSearch
		}
	}
	return ""
}

// commandKind is the kind of shell command cmd: a test if any of its parts
// runs tests or checks, else a build, else git, else a shell command.
func commandKind(cmd string) string {
	best := ActShell
	rank := map[string]int{ActShell: 0, ActGit: 1, ActBuild: 2, ActTest: 3}
	for _, part := range cmdSplit.Split(cmd, -1) {
		if k := partKind(strings.Fields(part)); rank[k] > rank[best] {
			best = k
		}
	}
	return best
}

// cmdSplit splits a command line into the commands it runs.
var cmdSplit = regexp.MustCompile(`&&|\|\||[;|&\n(){}]|\$\(|` + "`")

// envVar is a VAR=value before a command.
var envVar = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*=`)

// unwrap is command w past what only wraps it: VAR=x, sudo, env,
// timeout 60, npx, uv run…, and the shell's do, then, else.
func unwrap(w []string) []string {
	for len(w) > 0 {
		switch {
		case envVar.MatchString(w[0]), slices.Contains([]string{"sudo", "env", "time", "nohup", "exec", "npx", "bunx", "do", "then", "else", "!"}, w[0]):
			w = w[1:]
		case w[0] == "uv" && len(w) > 1 && w[1] == "run", w[0] == "timeout" && len(w) > 1:
			w = w[2:]
		default:
			return w
		}
	}
	return w
}

// partKind is the kind of one command, its words w.
func partKind(w []string) string {
	w = unwrap(w)
	if len(w) == 0 {
		return ActShell
	}
	name := strings.ToLower(path.Base(strings.ReplaceAll(w[0], `\`, "/")))
	name = strings.TrimSuffix(name, ".exe")
	sub := ""
	if len(w) > 1 {
		sub = strings.ToLower(w[1])
	}
	script := "" // what `npm run x` runs
	if sub == "run" && len(w) > 2 {
		script = strings.ToLower(w[2])
	}
	isTest := func(s string) bool {
		return strings.Contains(s, "test") || strings.Contains(s, "check") || strings.Contains(s, "lint") || strings.Contains(s, "vet")
	}
	switch name {
	case "git", "gh":
		return ActGit
	case "go":
		switch sub {
		case "test", "vet":
			return ActTest
		case "build", "install", "generate", "mod":
			return ActBuild
		case "run":
			if len(w) > 2 && strings.Contains(w[2], "staticcheck") {
				return ActTest
			}
		}
		return ActShell
	case "npm", "yarn", "pnpm", "bun", "deno":
		switch {
		case isTest(sub) || isTest(script):
			return ActTest
		case sub == "install" || sub == "i" || sub == "ci" || sub == "add" || strings.Contains(sub, "build") || strings.Contains(script, "build"):
			return ActBuild
		}
		return ActShell
	case "cargo", "dotnet", "mvn", "gradle", "./gradlew", "gradlew", "make", "ninja", "swift", "mix", "flutter", "dart":
		switch {
		case isTest(sub) || sub == "clippy" || sub == "verify":
			return ActTest
		case name == "make" || name == "ninja" || sub == "build" || sub == "install" || sub == "package" || sub == "compile" || sub == "assemble" || sub == "publish":
			return ActBuild
		}
		return ActShell
	case "docker", "podman":
		if sub == "build" {
			return ActBuild
		}
		return ActShell
	case "pytest", "jest", "vitest", "mocha", "playwright", "phpunit", "rspec", "ctest", "tox", "nox",
		"staticcheck", "golangci-lint", "eslint", "ruff", "mypy", "flake8", "pylint", "gofmt", "shellcheck", "tsc":
		if name == "tsc" && !slices.Contains(w, "--noEmit") {
			return ActBuild
		}
		return ActTest
	case "python", "python3", "py":
		if sub == "-m" && len(w) > 2 && (isTest(w[2]) || w[2] == "unittest" || w[2] == "mypy" || w[2] == "ruff") {
			return ActTest
		}
		return ActShell
	case "node":
		if sub == "--check" || sub == "--test" {
			return ActTest
		}
		return ActShell
	case "cmake", "webpack", "vite", "esbuild", "rollup", "msbuild", "bazel", "pip", "pip3":
		if (name == "bazel" || name == "cmake") && sub == "test" {
			return ActTest
		}
		return ActBuild
	}
	// A project's own script: ./scripts/check.sh, run_tests.ps1, build.sh.
	if strings.ContainsAny(w[0], `/\`) || strings.Contains(name, ".") {
		base := strings.TrimSuffix(name, path.Ext(name))
		switch {
		case isTest(base):
			return ActTest
		case strings.Contains(base, "build"):
			return ActBuild
		}
	}
	return ActShell
}
