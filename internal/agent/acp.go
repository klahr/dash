package agent

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/klahr/dash/internal/localrun"
	"github.com/klahr/dash/internal/model"
)

// ACPProfile is one agent CLI that speaks the Agent Client Protocol: how
// to start it and the strings that are its own. The ACP provider does the
// rest (see docs/acp.md). A new ACP agent is a new profile, registered
// with RegisterACPProfile.
type ACPProfile struct {
	// Name is the provider's registered name, e.g. "gemini"; Title its
	// name for people, e.g. "Gemini CLI".
	Name, Title string
	// Bin is the CLI's default binary and Args the flags that start it in
	// ACP mode, e.g. "gemini" and ["--acp"].
	Bin  string
	Args []string
	// Install and Login say how to install the CLI and sign it in, for
	// error messages.
	Install, Login string
	// KeyEnv is the API key a run for another member than the runner's
	// owner must use (ExecRequest.Shared). KeyAuthMethod is the agent's
	// authenticate method that signs in with it ("": the agent reads
	// KeyEnv itself). HomeEnv, if set, is the variable that moves the
	// CLI's config folder: such a run gets one of its own.
	KeyEnv, KeyAuthMethod, HomeEnv string
	// TaskMode is the session mode of a task run, UnattendedMode of a run
	// nobody watches, ChatMode of a chat turn ("": the agent's default).
	// Whatever mode, Dash answers each permission request the agent sends.
	TaskMode, UnattendedMode, ChatMode string
	// AddDirFlag, if set, is the flag that lets the agent read a directory
	// outside its working directory (ExecRequest.AddDirs).
	AddDirFlag string
	// Model maps a Dash model name to the agent's ("": its default); nil
	// passes every name but Claude's.
	Model func(string) string
	// Effort maps a Dash effort ("high") to the agent's thought_level
	// option value; one it lacks is left out.
	Effort map[string]string
	// Tools names a tool call by its ACP kind as Claude Code names its
	// tools, for saved grants and **Needs you** (acpToolNames by default).
	Tools map[string]string
	// ToolNameMeta, if set, is the key of a tool call's _meta whose
	// "toolName" is already Claude Code's name for the tool (an adapter
	// for Claude Code says it so): it wins over Tools.
	ToolNameMeta string
	// LoginEnv are the variables that hold the runner owner's login: a
	// run for another member goes without them.
	LoginEnv []string
	// SignIn, if set, checks the sign-in the agent can't report over ACP
	// (an adapter that signs in with another CLI's login), after the
	// check's test session: loggedOut, and a warning for **Runners**.
	SignIn func(ctx context.Context) (loggedOut bool, warn string)
	// AlternativeTo, if set, is the native provider this profile is
	// another way to run, for comparison ("claude"): it is never that
	// provider's fallback, nor suggested in its place.
	AlternativeTo string
}

// acpToolNames are Claude Code's names for ACP's tool kinds.
var acpToolNames = map[string]string{
	"read":        "Read",
	"edit":        "Edit",
	"delete":      "Edit",
	"move":        "Edit",
	"search":      "Grep",
	"execute":     "Bash",
	"fetch":       "WebFetch",
	"think":       "Task",
	"switch_mode": "ExitPlanMode",
}

// ToolName is a tool call's tool by its ACP kind: the profile's name, else
// Claude Code's, else "Other".
func (p *ACPProfile) ToolName(kind string) string {
	if n := p.Tools[kind]; n != "" {
		return n
	}
	if n := acpToolNames[kind]; n != "" {
		return n
	}
	return "Other"
}

func (p *ACPProfile) model(m string) string {
	if p.Model != nil {
		return p.Model(m)
	}
	return codexModel(m) // every name but Claude's
}

func (p *ACPProfile) warnPrefix() string { return "⚠ " + p.Title + ": " }

// RegisterACPProfile registers an ACP provider for p under p.Name.
func RegisterACPProfile(p *ACPProfile) {
	RegisterProvider(p.Name, func(cfg Config) Provider {
		return &ACP{Profile: p, Bin: cfg.Bin, Args: cfg.Args, Sandbox: cfg.Sandbox, CLI: &acpChecker{Profile: p, Bin: cfg.Bin}}
	})
}

// ACP runs an agent CLI over the Agent Client Protocol (v1): JSON-RPC on
// the agent's stdin and stdout. It starts the agent in the task's
// worktree, opens a session there with Dash's MCP servers, sends the
// prompt and turns the session's updates into Dash's events
// (acpTranslator). It answers the agent's permission requests through
// Dash's permission_prompt tool.
//
// What it can do beyond that it takes from the agent's initialize answer
// (ACPCaps), which its CLI checker keeps: resume (session/resume or
// session/load) and Dash's MCP servers (over HTTP). It has no per-tool
// rules (so scans don't run on it), no turn limit, no account rate limits
// and no tool-free one-shot prompt (titles and summaries stay on Claude
// Code or Codex).
type ACP struct {
	Profile *ACPProfile
	Bin     string   // default Profile.Bin
	Args    []string // extra flags for task runs, after Profile.Args
	// Sandbox, if set, is a command that runs the agent for Dash, as for
	// ClaudeCode.Sandbox.
	Sandbox []string
	CLI     *acpChecker
}

var (
	_ Provider       = (*ACP)(nil)
	_ Resumer        = ACP{}
	_ MCPConfigurer  = ACP{}
	_ PermissionHook = ACP{}
	_ StatusReporter = ACP{}
	_ DisplayNamer   = ACP{}
	_ Alternative    = ACP{}
)

func (a ACP) Name() string        { return a.Profile.Name }
func (a ACP) DisplayName() string { return a.Profile.Title }

// InstallHint and LoginHint are the profile's (SetupHinter).
func (a ACP) InstallHint() string { return a.Profile.Install }
func (a ACP) LoginHint() string   { return a.Profile.Login }

// AlternativeTo is the profile's (Alternative).
func (a ACP) AlternativeTo() string { return a.Profile.AlternativeTo }

// lastCaps are the abilities each profile's agent last said it has, by
// profile name: a provider built afresh (Providers) knows them too.
var lastCaps sync.Map

// Caps are what the agent said it can do when it was last checked.
func (a ACP) Caps() ACPCaps {
	if c := a.CLI.caps(); c.Known {
		return c
	}
	if c, ok := lastCaps.Load(a.Profile.Name); ok {
		return c.(ACPCaps)
	}
	return ACPCaps{}
}

// CanResume: the agent offers session/resume or session/load.
func (a ACP) CanResume() bool { c := a.Caps(); return c.Resume || c.Load }

// CanMCP: the agent takes MCP servers over HTTP, as Dash serves them.
func (a ACP) CanMCP() bool { return a.Caps().HTTP }

// CanPromptPermissions: every ACP agent asks with session/request_permission.
func (ACP) CanPromptPermissions() bool { return true }

// NoPrompts: an ACP agent can't answer a prompt without its tools.
func (ACP) NoPrompts() bool { return true }

func (a ACP) CLIChecker() CLIChecker {
	if a.CLI == nil {
		return nil
	}
	return a.CLI
}

func (a ACP) bin() string {
	if a.Bin != "" {
		return a.Bin
	}
	return a.Profile.Bin
}

// errACPPrompt is Prompt's error: titles and summaries use Claude Code or
// Codex (Set.Prompter skips ACP agents).
var errACPPrompt = errors.New("an ACP agent can't answer one-shot prompts without its tools: use Claude Code or Codex for titles and summaries")

func (a ACP) Prompt(context.Context, PromptRequest) (string, error) { return "", errACPPrompt }

// missing is the error of a run on a computer without the CLI.
func (a ACP) missing(err error) error {
	return fmt.Errorf("the %s (%s) isn't installed on this computer: %s, or pick another agent in Project settings → Agent & runners (%w)",
		a.Profile.Title, a.bin(), a.Profile.Install, err)
}

func (a ACP) loggedOut() error {
	msg := fmt.Sprintf("the %s isn't signed in on this computer: run `%s` and sign in", a.Profile.Title, a.Profile.Login)
	if a.Profile.KeyEnv != "" {
		msg += " (or set " + a.Profile.KeyEnv + ")"
	}
	return errors.New(msg + ", then try again")
}

// ready checks, before a run, that the CLI is there and signed in (as far
// as the checker knows).
func (a ACP) ready() error {
	if _, err := exec.LookPath(a.bin()); err != nil {
		return a.missing(err)
	}
	if st := a.CLI.CLIStatus(); st.Version != "" && st.LoggedOut {
		return a.loggedOut()
	}
	return nil
}

// command is the program and arguments that start the agent: the
// profile's ACP flags, then extra (Args, AddDirs), wrapped in the sandbox
// command if there is one.
func (a ACP) command(extra []string, sandbox bool) (string, []string) {
	args := append(slices.Clone(a.Profile.Args), extra...)
	if sandbox {
		return sandboxed(a.Sandbox, a.bin(), args)
	}
	return a.bin(), args
}

// RunArgs are the agent's arguments for a task run (after Sandbox).
func (a ACP) RunArgs(req ExecRequest) []string {
	_, args := a.command(a.runExtra(req), false)
	return args
}

// runExtra are a task run's flags after the profile's: Args (unless
// unattended) and AddDirs.
func (a ACP) runExtra(req ExecRequest) []string {
	var extra []string
	if !req.Unattended {
		extra = append(extra, a.Args...)
	}
	if a.Profile.AddDirFlag != "" {
		for _, d := range req.AddDirs {
			extra = append(extra, a.Profile.AddDirFlag, d)
		}
	}
	return extra
}

// sharedEnv is the environment of work for another member: the runner's
// API key, and a config folder of the agent's own when the profile can
// move it.
func (a ACP) sharedEnv(dir string) (env []string, key string, err error) {
	p := a.Profile
	if p.KeyEnv == "" {
		return nil, "", fmt.Errorf("stopped: this run is for another member than the runner's owner, and the %s has no API key setting for that", p.Title)
	}
	key = strings.TrimSpace(os.Getenv(p.KeyEnv))
	if key == "" {
		return nil, "", fmt.Errorf("stopped: this run is for another member than the runner's owner, so it must use the runner's API key (%s), which isn't set", p.KeyEnv)
	}
	if p.HomeEnv != "" {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return nil, "", err
		}
		env = append(env, p.HomeEnv+"="+dir)
	}
	return env, key, nil
}

// Run runs one task turn: a session (new, or continued from req.Resume),
// one prompt, the updates as events.
func (a ACP) Run(ctx context.Context, req ExecRequest, emit func(model.RunEvent)) (ExecResult, error) {
	if err := checkLocal(); err != nil {
		return ExecResult{}, err
	}
	if err := a.ready(); err != nil {
		return ExecResult{}, err
	}
	p := a.Profile
	res := ExecResult{Model: p.model(req.Model)}
	caps := a.Caps()
	if req.Resume != "" && (req.ForkSession && !caps.Fork || !req.ForkSession && caps.Known && !caps.Resume && !caps.Load) {
		// It can't continue that session without changing it, or at all:
		// the caller starts over with the full prompt.
		res.ResumeFailed = true
		return res, fmt.Errorf("the %s can't %s a session", p.Title, map[bool]string{true: "fork", false: "resume"}[req.ForkSession])
	}
	env, key, err := a.taskEnv(req)
	if err != nil {
		return res, err
	}
	name, args := a.command(a.runExtra(req), true)
	git := guardGit(len(a.Sandbox) > 0, req.Dir)

	// Updates arrive on the connection's reader, in order; a permission
	// request on a goroutine of its own. emit is called from both.
	var mu sync.Mutex
	send := func(e model.RunEvent) {
		mu.Lock()
		defer mu.Unlock()
		emit(e)
	}
	tr := acpTranslator{Profile: p, OnCost: req.OnCost}
	replaying := true // updates before the session is open: a loaded session's history
	var stderr stderrTail
	started := time.Now()
	proc, err := startACP(ctx, acpStart{
		Name: name, Args: args, Dir: req.Dir, Env: env,
		OnUpdate: func(u acpUpdate) {
			mu.Lock()
			defer mu.Unlock()
			if replaying {
				return
			}
			for _, d := range tr.Translate(u) {
				if d.Kind == acpStatus && strings.HasPrefix(d.Text, p.warnPrefix()) {
					a.CLI.observed([]string{strings.TrimPrefix(d.Text, p.warnPrefix())})
				}
				if e, ok := runEvent(d); ok {
					emit(e)
				}
			}
		},
		OnPermission: func(r acpPermRequest) bool {
			mu.Lock()
			tc := tr.known(r.ToolCall)
			mu.Unlock()
			return a.decide(ctx, req, tc, send)
		},
		OnStderr: func(l string) {
			stderr.add(l)
			send(model.RunEvent{Kind: "status", Text: "stderr: " + l})
		},
		OnOther: func(l string) { send(model.RunEvent{Kind: "status", Text: l}) },
	})
	if err != nil {
		if proc == nil {
			return res, err
		}
		return res, fmt.Errorf("%s: %w%s", p.Title, err, tail(stderr.get()))
	}
	a.CLI.initialized(proc.init)
	caps = proc.init.caps()
	defer func() {
		_ = proc.close()
		if n := proc.conn.skipped(); n > 0 {
			send(model.RunEvent{Kind: "status", Text: skippedLines(n, "output")})
		}
	}()
	for _, w := range a.CLI.CLIStatus().Warnings {
		send(model.RunEvent{Kind: "status", Text: p.warnPrefix() + w})
	}
	info, err := a.openSession(ctx, proc, req, key, caps.HTTP, &res, send)
	mu.Lock()
	replaying = false
	mu.Unlock()
	if err != nil {
		return res, err
	}
	a.configure(ctx, proc, info, req, res.Model, send)
	prompt := req.Prompt
	if req.AppendSystem != "" && req.Resume == "" {
		// ACP has no system prompt: it leads the first prompt.
		prompt = "<system-instructions>\n" + req.AppendSystem + "\n</system-instructions>\n\n" + prompt
	}
	stop, usage, perr := proc.prompt(ctx, info.SessionID, prompt)
	mu.Lock()
	for _, d := range tr.Flush() {
		if e, ok := runEvent(d); ok {
			emit(e)
		}
	}
	res.Result = tr.Last
	res.CostUSD = tr.Cost
	mu.Unlock()
	res.Usage = usageOf(usage)
	res.Usage.DurationMS = time.Since(started).Milliseconds()
	if git.changed() {
		return res, gitChangedErr(p.Title)
	}
	if ctx.Err() != nil {
		return res, ctx.Err()
	}
	why := acpStopWhy(stop)
	if perr != nil {
		why = perr.Error() + tail(stderr.get())
	}
	return finishRun(res, p.Title, why, tr.Last, send)
}

// taskEnv is a task run's environment, before the sandbox's DASH_WORKTREE,
// and the API key to sign in with ("" for none): req.Env, and for work for
// another member the runner's key, without the owner's login.
func (a ACP) taskEnv(req ExecRequest) (env []string, key string, err error) {
	p := a.Profile
	env = slices.Clone(req.Env)
	if p.KeyEnv != "" {
		key = strings.TrimSpace(os.Getenv(p.KeyEnv))
	}
	if req.Shared != "" {
		senv, k, err := a.sharedEnv(req.Shared)
		if err != nil {
			return nil, "", err
		}
		env, key = append(env, senv...), k
	}
	env = localrun.Environ(env...)
	if req.Shared != "" && len(p.LoginEnv) > 0 {
		// Without the owner's login; the config folder of its own, if
		// that is one of them, was set last and stays.
		home := ""
		if p.HomeEnv != "" {
			home = p.HomeEnv + "=" + req.Shared
		}
		env = slices.DeleteFunc(env, func(kv string) bool {
			k, _, _ := strings.Cut(kv, "=")
			return slices.Contains(p.LoginEnv, k) && kv != home
		})
	}
	if len(a.Sandbox) > 0 {
		env = append(env, "DASH_WORKTREE="+req.Dir)
	}
	return env, key, nil
}

// openSession opens the run's session on proc: a new one, or req.Resume
// continued or forked. It sets res's SessionID, or ResumeFailed when the
// agent doesn't have the session to resume.
func (a ACP) openSession(ctx context.Context, proc *acpProc, req ExecRequest, key string, http bool, res *ExecResult, send func(model.RunEvent)) (acpSessionInfo, error) {
	p := a.Profile
	servers, dropped := acpServers(req.MCPServers, req.PermissionTool.Server, http)
	if len(dropped) > 0 {
		send(model.RunEvent{Kind: "status", Text: fmt.Sprintf("the %s can't use MCP servers over HTTP: the run goes without %s", p.Title, strings.Join(dropped, ", "))})
	}
	open := acpOpen{Cwd: req.Dir, Servers: servers, Key: key, Always: req.Shared != ""}
	if req.Resume != "" {
		open.Resume, open.Fork = req.Resume, req.ForkSession
	}
	info, err := proc.open(ctx, p, open)
	if errors.Is(err, errACPLoggedOut) {
		a.CLI.signedOut()
		return info, a.loggedOut()
	}
	if err != nil {
		if req.Resume != "" && ctx.Err() == nil {
			// The agent doesn't have the session (it ran on another
			// computer, in another directory, or was deleted).
			res.ResumeFailed = true
		}
		return info, fmt.Errorf("%s: open the session: %w", p.Title, err)
	}
	res.SessionID = info.SessionID
	verb := "started"
	if req.Resume != "" {
		verb = "continued"
	}
	send(model.RunEvent{Kind: "status", Text: fmt.Sprintf("▶ %s session %s", p.Title, verb)})
	return info, nil
}

// configure sets the open session's mode, model and effort, and says which
// of the run's settings don't apply to the agent.
func (a ACP) configure(ctx context.Context, proc *acpProc, info acpSessionInfo, req ExecRequest, runModel string, send func(model.RunEvent)) {
	p := a.Profile
	mode := p.TaskMode
	if req.Unattended {
		mode = p.UnattendedMode
	}
	if req.Model != "" && runModel == "" {
		send(model.RunEvent{Kind: "status", Text: "model " + req.Model + " isn't one of the " + p.Title + "'s: it runs on its default model"})
	}
	for _, n := range proc.configure(ctx, info, mode, runModel, p.Effort[req.Effort]) {
		send(model.RunEvent{Kind: "status", Text: "⚠ " + n})
	}
	if req.Effort != "" && p.Effort[req.Effort] == "" {
		send(model.RunEvent{Kind: "status", Text: "effort " + req.Effort + " doesn't apply to the " + p.Title})
	}
	if req.MaxTurns > 0 {
		send(model.RunEvent{Kind: "status", Text: "the turn limit doesn't apply to the " + p.Title + ": the time limit does"})
	}
}

// acpStopWhys say why a turn that stopped for a reason other than its end
// failed, by ACP stop reason.
var acpStopWhys = map[string]string{
	"end_turn":          "",
	"":                  "",
	"max_tokens":        "the agent reached its output token limit",
	"max_turn_requests": "the agent reached its own limit of model requests in a turn",
	"refusal":           "the agent refused to go on",
	"cancelled":         "the agent cancelled the turn",
}

// acpStopWhy is why a turn that stopped for reason stop failed, or "" when
// it ended as it should.
func acpStopWhy(stop string) string {
	if why, ok := acpStopWhys[stop]; ok {
		return why
	}
	return "the turn stopped: " + stop
}
