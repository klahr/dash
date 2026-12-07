package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/klahr/dash/internal/claudecli"
	"github.com/klahr/dash/internal/localrun"
	"github.com/klahr/dash/internal/model"
)

// errNotAPIKey is why a shared run stopped: Claude Code didn't sign in
// with the API key.
type errNotAPIKey struct{ source string }

func (e errNotAPIKey) Error() string {
	return mustUseKey(claudecli.KeyEnv) + ", but Claude Code signed in with " + e.source
}

// claudeShared is how Claude Code runs work for another member.
var claudeShared = sharedLogin{KeyEnv: claudecli.KeyEnv, HomeEnv: "CLAUDE_CONFIG_DIR", LoginEnv: claudecli.LoginEnv}

// ClaudeCode is the Claude Code provider (registered as "claude"): it runs
// `claude -p` with stream-json output in the worktree. Claude Code supplies
// the agent loop and file/bash tools; Dash supplies isolation (the
// worktree), the commit, tests and review. The stream-json format is read
// here and in ClaudeCodeChat only: the rest of Dash gets model.RunEvent and
// ChatDelta.
type ClaudeCode struct {
	Bin string // default "claude"
	// Args are extra flags for task runs (-claude-args), e.g. permission
	// mode / allowed tools; unattended runs (scans) go without them.
	Args []string
	// Sandbox, if set, is a command that runs Claude for Dash: Dash
	// starts Sandbox[0] with the rest of Sandbox, then Bin and its
	// arguments, in the worktree, e.g. a script that runs them as a user
	// with fewer rights or in a container (-claude-sandbox, see
	// docs/sandbox.md). The run's environment is passed to it, with
	// DASH_WORKTREE naming the worktree.
	Sandbox []string
	// OnRateLimit receives the rate_limit_info of every rate_limit_event.
	OnRateLimit func(json.RawMessage)
	// CLI collects what looks changed about the Claude Code CLI; the run's
	// log shows it too (optional).
	CLI *claudecli.Monitor
}

// cliWarning is how a Claude Code CLI warning shows in a task's log.
func cliWarning(w string) model.RunEvent {
	return model.RunEvent{Kind: "status", Text: "⚠ Claude Code CLI: " + w}
}

func (c ClaudeCode) Run(ctx context.Context, req ExecRequest, emit func(model.RunEvent)) (ExecResult, error) {
	if err := checkLocal(); err != nil {
		return ExecResult{}, err
	}
	env := localrun.Environ(runEnv(req)...)
	if req.Shared != "" {
		var err error
		if env, err = claudeShared.env(env, req.Shared); err != nil {
			return ExecResult{}, err
		}
	}
	ctx, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	var res ExecResult
	proc, err := startAgent(ctx, agentStart{
		Bin: c.bin(), Args: c.RunArgs(req), Env: env, Sandbox: c.Sandbox,
		OnStderr: func(l string) {
			if strings.Contains(l, "No conversation found with session ID") {
				res.ResumeFailed = true
			}
		},
	}, req, emit)
	if err != nil {
		return ExecResult{}, err
	}
	check := c.CLI.Stream()
	for _, w := range check.Start() {
		emit(cliWarning(w))
	}

	st := &claudeRunState{c: c, req: req, emit: emit, stop: stop, check: check, res: &res}
	skipped := pumpLines(proc.Stdout, st.line)
	if skipped > 0 {
		emit(model.RunEvent{Kind: "status", Text: skippedLines(skipped, "output")})
	}
	stderrTail, gitChanged, waitErr := proc.wait()
	if res.CostUSD == 0 && st.cost.total > 0 {
		// Stopped before its result event (a cap, a time limit, a crash):
		// what its messages' tokens cost, as an estimate.
		res.CostUSD, res.Estimated = st.cost.total, true
		if res.Usage == (model.ChatUsage{}) {
			res.Usage = st.cost.usage()
		}
	}
	if gitChanged {
		return res, gitChangedErr("claude")
	}
	if cause := context.Cause(ctx); errors.As(cause, new(errNotAPIKey)) {
		return res, cause
	}
	if ctx.Err() != nil {
		return res, ctx.Err()
	}
	if waitErr != nil {
		if st.resultErr != nil {
			return res, st.resultErr
		}
		return res, fmt.Errorf("claude exited: %w%s", waitErr, tail(stderrTail))
	}
	for _, w := range check.End() {
		emit(cliWarning(w))
	}
	return res, st.resultErr
}

// claudeRunState reads the stream-json lines of one task run into its
// result and events.
type claudeRunState struct {
	c     ClaudeCode
	req   ExecRequest
	emit  func(model.RunEvent)
	stop  context.CancelCauseFunc
	check *claudecli.Stream
	res   *ExecResult

	resultErr error
	cost      streamCost // the run's cost so far, estimated from its messages' tokens
	sawInit   bool       // Claude Code's system init message, which says how it signed in
}

// line handles one line of the run's stdout.
func (s *claudeRunState) line(l string) {
	for _, w := range s.check.Line(l) {
		s.emit(cliWarning(w))
	}
	ev, ok := parseStreamLine(l)
	if !ok {
		s.emit(model.RunEvent{Kind: "status", Text: l})
		return
	}
	if s.req.Shared != "" && !s.sawInit && ev.Type != "system" {
		s.stop(errNotAPIKey{source: "something Dash couldn't check (no init message)"})
		return
	}
	if ev.SessionID != "" && s.res.SessionID == "" {
		s.res.SessionID = ev.SessionID
	}
	switch ev.Type {
	case "rate_limit_event":
		rateLimit(ev, s.c.OnRateLimit)
		return
	case "system":
		if ev.Subtype == "init" {
			s.init(ev)
		}
	case "assistant":
		s.assistant(ev)
	case "result":
		s.result(ev)
	}
	for _, e := range events(ev) {
		s.emit(e)
	}
}

// init reads the system init event: the model, and, for a shared run, that
// Claude Code signed in with the runner's API key.
func (s *claudeRunState) init(ev streamEvent) {
	s.sawInit = true
	if ev.Model != "" {
		s.res.Model = ev.Model
	}
	if s.req.Shared != "" && ev.APIKeySource != claudecli.KeyEnv {
		// Before Claude does anything: not on the API key, not at all.
		src := ev.APIKeySource
		if src == "" || src == "none" {
			src = "a subscription login"
		}
		s.stop(errNotAPIKey{source: src})
	}
}

// assistant adds an assistant message's tokens to the run's estimated cost.
func (s *claudeRunState) assistant(ev streamEvent) {
	if ev.Message.Usage == nil {
		return
	}
	m := ev.Message.Model
	if m == "" {
		m = s.res.Model
	}
	usd := s.cost.add(ev.Message.ID, m, ev.Message.Usage.chatUsage())
	if s.req.OnCost != nil {
		s.req.OnCost(usd)
	}
}

// result reads the result event that ends the run.
func (s *claudeRunState) result(ev streamEvent) {
	res := s.res
	res.CostUSD, res.Turns, res.Stop, res.Result = ev.Cost, ev.NumTurns, ev.Subtype, ev.Result
	res.Usage = resultUsage(ev)
	s.resultErr = resultErr(ev)
}

// resultFailed says whether a result event ends a turn that failed. Claude
// Code can end a turn early without setting is_error: error_max_turns, for
// one, comes with is_error false. Only subtype "success" is a turn that ran to
// its end, so anything else fails a task run and a chat turn alike: the
// chat's reply may have stopped halfway, and the user should be told.
func resultFailed(ev streamEvent) bool {
	return ev.IsError || ev.Subtype != "success"
}

// resultErr is the error a result event ends its turn with, or nil when the
// turn succeeded.
func resultErr(ev streamEvent) error {
	if !resultFailed(ev) {
		return nil
	}
	return fmt.Errorf("claude reported %s: %s", ev.Subtype, strings.TrimSpace(ev.Result))
}

// resultUsage is the tokens and time a result event reports for its turn.
func resultUsage(ev streamEvent) model.ChatUsage {
	u := ev.Usage.chatUsage()
	u.DurationMS = ev.DurationMS
	return u
}

// rateLimit passes a rate_limit_event's info on to onRateLimit, if both are there.
func rateLimit(ev streamEvent, onRateLimit func(json.RawMessage)) {
	if onRateLimit != nil && len(ev.RateLimitInfo) > 0 {
		onRateLimit(ev.RateLimitInfo)
	}
}

// streamEvent is one line of Claude Code's stream-json output, for task runs
// and chat turns alike.
type streamEvent struct {
	Type          string          `json:"type"`
	Subtype       string          `json:"subtype"`
	SessionID     string          `json:"session_id"`
	IsError       bool            `json:"is_error"`
	Result        string          `json:"result"`
	Cost          float64         `json:"total_cost_usd"`
	NumTurns      int             `json:"num_turns"`
	DurationMS    int64           `json:"duration_ms"`
	Model         string          `json:"model"`        // system init
	APIKeySource  string          `json:"apiKeySource"` // system init: "ANTHROPIC_API_KEY", "none", …
	Usage         *cliUsage       `json:"usage"`        // result
	RateLimitInfo json.RawMessage `json:"rate_limit_info"`
	Event         struct {        // stream_event: a partial message, in a chat turn
		Type         string `json:"type"`
		ContentBlock struct {
			Type string `json:"type"`
		} `json:"content_block"`
		Delta struct {
			Type     string `json:"type"`
			Text     string `json:"text"`
			Thinking string `json:"thinking"`
		} `json:"delta"`
	} `json:"event"`
	Message struct {
		ID      string         `json:"id"`
		Model   string         `json:"model"`
		Usage   *cliUsage      `json:"usage"`
		Content []contentBlock `json:"content"`
	} `json:"message"`
}

func parseStreamLine(raw string) (streamEvent, bool) {
	var ev streamEvent
	if err := json.Unmarshal([]byte(raw), &ev); err != nil || ev.Type == "" {
		return ev, false
	}
	return ev, true
}

// events converts one stream-json event into the run's events: Claude's text,
// its tool calls with their full input, the tools' results and the result.
func events(ev streamEvent) []model.RunEvent {
	switch ev.Type {
	case "system":
		if ev.Subtype == "init" {
			return []model.RunEvent{{Kind: "status", Text: "▶ Claude Code session started"}}
		}
	case "assistant", "user":
		var out []model.RunEvent
		for _, b := range ev.Message.Content {
			if b.Type == "text" {
				if ev.Type == "assistant" && strings.TrimSpace(b.Text) != "" {
					out = append(out, model.RunEvent{Kind: "text", Text: b.Text})
				}
				continue
			}
			if d, ok := b.delta(); ok {
				out = append(out, model.RunEvent{Kind: d.Kind, Text: d.Text, ID: d.ID, Tool: d.Tool, Input: d.Input, IsError: d.IsError})
			}
		}
		return out
	case "result":
		e := model.RunEvent{Kind: "result", Text: ev.Result, Turns: ev.NumTurns, CostUSD: ev.Cost}
		if resultFailed(ev) {
			e.IsError, e.Text = true, fmt.Sprintf("%s: %s", ev.Subtype, ev.Result)
		}
		return []model.RunEvent{e}
	}
	return nil
}
