package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/anthropics/anthropic-sdk-go/v2"
	"github.com/anthropics/anthropic-sdk-go/v2/option"

	"github.com/klahr/dash/internal/localrun"
	"github.com/klahr/dash/internal/mcptools"
	"github.com/klahr/dash/internal/model"
)

const DefaultModel = "claude-opus-5-5"

// ChatMessage is the wire format the frontend sends: the full conversation so far.
type ChatMessage = model.ChatMessage

// ChatDelta is one streamed fragment sent back to the frontend.
type ChatDelta struct {
	// "thinking" | "text" | "tool_use" | "tool_result" | "permission" |
	// "permission_decided" | "cwd" | "usage" | "done" | "error", and for a
	// "!" command "shell_output" (Text: output as it comes) and "shell_done"
	// (Shell: the result)
	Kind string `json:"kind"`
	// Usage is set on "usage", sent just before "done".
	Usage *model.ChatUsage `json:"usage,omitempty"`
	Text  string           `json:"text,omitempty"` // tool_result: the output; permission_decided: allow|deny|timeout; cwd: the directory
	// ID is the tool_use id (tool_use, tool_result) or the permission request id.
	ID      string           `json:"id,omitempty"`
	Tool    string           `json:"tool,omitempty"`
	Input   json.RawMessage  `json:"input,omitempty"`
	IsError bool             `json:"is_error,omitempty"`
	Shell   *model.ChatShell `json:"shell,omitempty"`
	// Task is set on the tool_result of a create_todo call that worked: the
	// task it made, read from the result.
	Task *model.ChatTask `json:"task,omitempty"`
	// File is set on the tool_result of a show_image or show_file call that
	// worked: the file, read where the chat runs. The Dash that keeps the
	// conversation stores it as an upload and sends the client Attachment
	// in its place. Its JSON name is "image", as when only images were
	// shown, so runners and hubs of either version understand each other.
	File *mcptools.File `json:"image,omitempty"`
	// Attachment is the upload of File, on the delta the client gets,
	// which shows it in the reply.
	Attachment *model.Attachment `json:"attachment,omitempty"`
	// Turn is the client's number for the turn ("send" or "shell") the
	// delta belongs to, echoed back so the client can drop a stopped
	// turn's deltas that arrive after it sent the next one.
	Turn uint64 `json:"turn,omitempty"`
}

// Chat answers through the Anthropic Messages API (billed to an API key).
// See ClaudeCodeChat for subscription billing.
type Chat struct {
	Model  string
	System string

	opts   []option.RequestOption
	once   sync.Once
	client anthropic.Client
}

// NewChat uses the SDK's default credential chain (ANTHROPIC_API_KEY,
// ANTHROPIC_AUTH_TOKEN, or an `ant auth login` profile). The credentials
// are read on the first turn this Dash may run itself (see checkLocal), not
// before.
func NewChat(opts ...option.RequestOption) *Chat {
	return &Chat{
		opts:   opts,
		Model:  DefaultModel,
		System: (&Chat{}).defaultSystem(),
	}
}

func (*Chat) defaultSystem() string {
	return "You are the assistant inside Dash, an AI-native development environment. " +
		"Answer questions about the user's projects and code concisely. " + svgHint
}

// svgHint tells the chat how to show a drawing: the chat renders an svg
// code block as a picture.
const svgHint = "To show a drawing (a diagram, a sketch, an icon), put its SVG in a ```svg code block in your reply: " +
	"the chat shows it as a picture, with its code a click away. Give the <svg> a viewBox; scripts and external files in it don't run or load."

// Stream sends the conversation to Claude and calls emit for every delta.
func (c *Chat) Stream(ctx context.Context, _ string, history []ChatMessage, emit func(ChatDelta)) error {
	if err := checkLocal(); err != nil {
		return err
	}
	c.once.Do(func() { c.client = anthropic.NewClient(c.opts...) })
	msgs := make([]anthropic.BetaMessageParam, 0, len(history))
	for _, m := range history {
		block := anthropic.NewBetaTextBlock(ShellText(m))
		switch m.Role {
		case "user":
			msgs = append(msgs, anthropic.NewBetaUserMessage(block))
		case "assistant":
			msgs = append(msgs, anthropic.BetaMessageParam{OfAssistant: &anthropic.BetaAssistantMessageParam{
				Content: []anthropic.BetaContentBlockParamUnion{block},
			}})
		default:
			return fmt.Errorf("unknown role %q", m.Role)
		}
	}

	stream := c.client.Beta.Messages.NewStreaming(ctx, anthropic.BetaMessageNewParams{
		Model:     anthropic.Model(c.Model),
		MaxTokens: 64000,
		System:    []anthropic.BetaTextBlockParam{{Text: c.System}},
		Messages:  msgs,
		Thinking: anthropic.BetaThinkingConfigParamUnion{OfAdaptive: &anthropic.BetaThinkingConfigAdaptiveParam{
			Display: anthropic.BetaThinkingConfigAdaptiveDisplaySummarized,
		}},
		OutputConfig: anthropic.BetaOutputConfigParam{Effort: anthropic.BetaOutputConfigEffortMedium},
		// Server-side refusal fallback: if a safety classifier declines, the
		// API re-serves the request on a fallback model within the same call.
		Fallbacks: anthropic.BetaFallbacksParamOfDefault(),
		Betas:     []anthropic.AnthropicBeta{anthropic.AnthropicBetaServerSideFallback2026_07_01},
	})
	defer stream.Close()

	started := time.Now()
	think := newThinkClock()
	var usage model.ChatUsage
	for stream.Next() {
		switch ev := stream.Current().AsAny().(type) {
		case anthropic.BetaRawMessageStartEvent:
			u := ev.Message.Usage
			usage.InputTokens, usage.OutputTokens = u.InputTokens, u.OutputTokens
			usage.CacheReadTokens, usage.CacheCreationTokens = u.CacheReadInputTokens, u.CacheCreationInputTokens
		case anthropic.BetaRawContentBlockStartEvent:
			if t := ev.ContentBlock.Type; t == "thinking" || t == "redacted_thinking" {
				think.begin()
			}
		case anthropic.BetaRawContentBlockStopEvent:
			think.end()
		case anthropic.BetaRawContentBlockDeltaEvent:
			switch d := ev.Delta.AsAny().(type) {
			case anthropic.BetaTextDelta:
				emit(ChatDelta{Kind: "text", Text: d.Text})
			case anthropic.BetaThinkingDelta:
				emit(ChatDelta{Kind: "thinking", Text: d.Thinking})
			}
		case anthropic.BetaRawMessageDeltaEvent:
			// The counts here are cumulative; zero means not reported.
			if u := ev.Usage; u.OutputTokens > 0 {
				usage.OutputTokens = u.OutputTokens
			}
			if u := ev.Usage; u.InputTokens > 0 {
				usage.InputTokens = u.InputTokens
				usage.CacheReadTokens, usage.CacheCreationTokens = u.CacheReadInputTokens, u.CacheCreationInputTokens
			}
			if ev.Delta.StopReason == anthropic.BetaStopReasonRefusal {
				emit(ChatDelta{Kind: "error", Text: "Claude declined this request."})
			}
		}
	}
	if err := stream.Err(); err != nil {
		var apiErr *anthropic.Error
		if errors.As(err, &apiErr) {
			switch apiErr.StatusCode {
			case 401, 403:
				return fmt.Errorf("anthropic auth failed (set ANTHROPIC_API_KEY or run `ant auth login`): %w", err)
			case 429:
				return fmt.Errorf("rate limited, try again shortly: %w", err)
			}
		}
		return err
	}
	usage.ThinkingMS = think.ms()
	chatDone(usage, started, emit)
	return nil
}

// startChat starts a chat's CLI process: in dir, else fallback, else a
// temporary directory (made when it is dir or fallback and missing), which
// it emits as a "cwd" delta, with the transcript of history as its input
// and in its own process group (SIGTERM, then a kill 5s later). It returns
// the process's output and what it printed to stderr so far, a builder
// read after the output ends.
func startChat(cmd *exec.Cmd, dir, fallback string, history []ChatMessage, emit func(ChatDelta)) (io.ReadCloser, *strings.Builder, error) {
	cwd, err := chatCwd(dir, fallback, emit)
	if err != nil {
		return nil, nil, err
	}
	cmd.Dir = cwd
	cmd.Stdin = strings.NewReader(transcript(history))
	localrun.Group(cmd, syscall.SIGTERM, 5*time.Second)
	stderr := new(strings.Builder)
	cmd.Stderr = stderr
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, nil, err
	}
	if err := localrun.Start(cmd); err != nil {
		return nil, nil, fmt.Errorf("start %s: %w", cmd.Args[0], err)
	}
	return stdout, stderr, nil
}

// chatCwd is a chat's working folder: dir, else fallback, else a temporary
// directory. It makes the folder when it is dir or fallback and missing,
// and emits it as a "cwd" delta.
func chatCwd(dir, fallback string, emit func(ChatDelta)) (string, error) {
	cwd := dir
	if cwd == "" {
		cwd = fallback
	}
	if cwd == "" {
		cwd = os.TempDir()
	} else if err := os.MkdirAll(cwd, 0o755); err != nil {
		return "", err
	}
	emit(ChatDelta{Kind: "cwd", Text: cwd})
	return cwd, nil
}

// readOnlyBoardAllow is the board tools a read-only chat may call without
// asking: nobody can approve a call there. See boardAllow.
func readOnlyBoardAllow(coordinator bool) []string {
	return boardAllow(mcptools.BoardTools, coordinator)
}

// boardAllow is the board tools of base that a chat allows outright:
// without AskTools (they publish or deploy, and must be asked for); with
// SelfAskTools, which ask the user themselves every time, so the user
// isn't asked twice; and for a coordinator, the goal's tools as well.
func boardAllow(base []string, coordinator bool) []string {
	allow := slices.DeleteFunc(slices.Clone(base), func(t string) bool { return slices.Contains(mcptools.AskTools, t) })
	if coordinator {
		return append(allow, mcptools.GoalToolNames...) // the goal's server has no others
	}
	for _, t := range mcptools.SelfAskTools {
		if !slices.Contains(allow, t) {
			allow = append(allow, t)
		}
	}
	return allow
}

// chatDone ends a chat's turn that began at started: it emits usage, with
// the turn's duration, then "done".
func chatDone(usage model.ChatUsage, started time.Time, emit func(ChatDelta)) {
	usage.DurationMS = time.Since(started).Milliseconds()
	emit(usageDelta(usage))
	emit(ChatDelta{Kind: "done"})
}
