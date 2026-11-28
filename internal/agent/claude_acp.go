package agent

import (
	"context"
	"errors"
	"os/exec"
	"strings"

	"github.com/klahr/dash/internal/claudecli"
	"github.com/klahr/dash/internal/clicheck"
	"github.com/klahr/dash/internal/localrun"
)

// ClaudeACPProvider is the registered name of Claude Code over ACP, and
// its runners' label. It is not DefaultProvider's: a task meant for the
// native Claude Code provider never goes to it.
const ClaudeACPProvider = "claude-acp"

// ClaudeACPBin is the ACP translator's binary, from the
// @agentclientprotocol/claude-agent-acp package.
const ClaudeACPBin = "claude-agent-acp"

// ClaudeACP is the ACP profile of Claude Code through its translator,
// `claude-agent-acp` (the Claude Agent SDK behind ACP). It is there to
// compare the two paths: the native provider (ClaudeCode) stays the
// default, and does more (see docs/acp.md):
//
//   - No tool rules, so scans don't run on it; no account rate limits; no
//     turn limit; no prompt without tools. The ACP provider declares none
//     of them.
//   - What it can do beyond tasks (load, resume, fork, MCP over HTTP) comes
//     from its initialize answer, as for every ACP agent.
//   - Its modes are Claude Code's permission modes. Tasks run in
//     acceptEdits, as the native provider's do: Dash is asked about
//     commands.
//   - A tool call's _meta.claudeCode.toolName is Claude Code's own name for
//     the tool (Bash, Write, mcp__dash__run_tests), so saved grants match
//     the native provider's.
//   - It signs in with Claude Code's login, or ANTHROPIC_API_KEY, and can't
//     say over ACP whether it has one: the check asks `claude auth status`.
//   - Model names are Claude's (opus, claude-…), passed as they are.
var ClaudeACP = &ACPProfile{
	Name:  ClaudeACPProvider,
	Title: "Claude Code (ACP)",
	Bin:   ClaudeACPBin,
	Install: "install the ACP translator with `npm install -g @agentclientprotocol/claude-agent-acp`, " +
		"and Claude Code with `npm install -g @anthropic-ai/claude-code`",
	Login:          "claude",
	KeyEnv:         claudecli.KeyEnv,
	HomeEnv:        "CLAUDE_CONFIG_DIR",
	LoginEnv:       claudecli.LoginEnv,
	TaskMode:       "acceptEdits",
	UnattendedMode: "default",
	ChatMode:       "default",
	Model:          claudeModel,
	ToolNameMeta:   "claudeCode",
	SignIn:         claudeSignIn,
	AlternativeTo:  DefaultProvider,
}

func init() { RegisterACPProfile(ClaudeACP) }

// claudeModel is a Dash model name for Claude Code over ACP: a Claude one
// as it is, any other "" (its default).
func claudeModel(m string) string {
	m = strings.TrimSpace(m)
	if strings.EqualFold(m, "default") || codexModel(m) != "" {
		return ""
	}
	return m
}

// claudeAuthStatus runs `claude auth status` (tests replace it).
var claudeAuthStatus = func(ctx context.Context) (string, error) {
	if _, err := exec.LookPath(localrun.Claude); err != nil {
		return "", err
	}
	return clicheck.Run(ctx, localrun.Environ(), localrun.Claude, "auth", "status")
}

// claudeSignIn is ClaudeACP's sign-in check: signed in with
// ANTHROPIC_API_KEY set, else as `claude auth status` says. When it can't
// tell, it counts as signed out: the agent is offered only once Claude Code
// is known to be signed in.
func claudeSignIn(ctx context.Context) (loggedOut bool, warn string) {
	if claudecli.HasKey() {
		return false, ""
	}
	out, err := claudeAuthStatus(ctx)
	auth := claudecli.ParseAuth([]byte(out))
	switch {
	case auth == nil && errors.Is(err, exec.ErrNotFound):
		return true, "Claude Code (`claude`) isn't installed, so Dash can't tell whether it is signed in: install it and run `claude` to sign in, or set " + claudecli.KeyEnv
	case auth == nil && err != nil:
		return true, "Couldn't ask Claude Code whether it is signed in (`claude auth status`): " + err.Error()
	case auth == nil:
		return true, "Couldn't read `claude auth status`: run `claude` to sign in"
	}
	return auth.Method == claudecli.AuthNone, ""
}
