package agent

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/klahr/dash/internal/localrun"
	"github.com/klahr/dash/internal/mcptools"
)

// ACPChat answers chat through an ACP agent. Each turn is a fresh session
// with the conversation so far in the prompt, as ClaudeCodeChat's are.
//
// It only reads: Dash rejects every permission request the agent sends,
// but for the Dash task tools that need no approval. Reads the agent
// doesn't ask about still happen.
type ACPChat struct {
	Provider ACP
	Dir      string // working directory of the global chat; default os.TempDir()
	Board    *mcptools.Tokens
	BoardURL string
}

// ReadOnly: the chat changes nothing.
func (ACPChat) ReadOnly() bool { return true }

// Chat is the read-only chat of the agent.
func (a ACP) Chat(cfg ChatConfig) Chatter {
	return ACPChat{Provider: a, Dir: cfg.Dir, Board: cfg.Board, BoardURL: cfg.BoardURL}
}

func (c ACPChat) Stream(ctx context.Context, dir string, history []ChatMessage, emit func(ChatDelta)) error {
	if len(history) == 0 {
		return fmt.Errorf("empty conversation")
	}
	if err := checkLocal(); err != nil {
		return err
	}
	a, p := c.Provider, c.Provider.Profile
	if err := a.ready(); err != nil {
		return err
	}
	cwd, err := chatCwd(dir, c.Dir, emit)
	if err != nil {
		return err
	}
	coordinator := coordinatorFrom(ctx)
	servers := map[string]any{}
	var allow []string
	if cfg, _, release := chatBoard(ctx, c.Board, c.BoardURL); cfg != nil {
		defer release()
		servers[mcptools.ServerName] = cfg
		allow = readOnlyBoardAllow(coordinator)
	}
	name, args := a.command(nil, false)
	started := time.Now()
	sess, err := a.startSession(ctx, acpSessionSpec{
		Name: name, Args: args, Dir: cwd, Env: localrun.Environ(), Stream: true,
		OnDelta: func(d ChatDelta) {
			if d.Kind != acpStatus { // the chat has no log
				emit(d)
			}
		},
		Allow: func(tc *acpToolCall) bool {
			s, t, ok := tc.mcpTool()
			return ok && s == mcptools.ServerName && slices.Contains(allow, t)
		},
	})
	if err != nil {
		return err
	}
	proc := sess.proc
	defer proc.close()
	mcp, _ := acpServers(servers, "", proc.init.caps().HTTP)
	info, err := sess.open(ctx, acpOpen{Cwd: cwd, Servers: mcp, Key: p.key()})
	if errors.Is(err, errACPLoggedOut) {
		return a.signedOut()
	}
	if err != nil {
		return fmt.Errorf("%s: %w%s", p.Title, err, tail(sess.stderr.get()))
	}
	proc.configure(ctx, info, p.ChatMode, "", "")
	system := chatSystemFor(coordinator, dir, " and can read files. You cannot edit files or run commands: Dash can't ask the user before a change in this chat.",
		servers[mcptools.ServerName] != nil)
	prompt := withSystemInstructions(system, transcript(history))
	stop, usage, err := proc.prompt(ctx, info.SessionID, prompt)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		return fmt.Errorf("%s: %w%s", p.Title, err, tail(sess.stderr.get()))
	}
	if stop == "refusal" {
		emit(ChatDelta{Kind: "error", Text: p.Title + " declined this request."})
	}
	chatDone(usageOf(usage), started, emit)
	return nil
}
