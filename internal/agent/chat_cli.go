package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"os/exec"
	"slices"
	"strings"
	"time"

	"github.com/klahr/dash/internal/claudecli"
	"github.com/klahr/dash/internal/localrun"
	"github.com/klahr/dash/internal/mcptools"
	"github.com/klahr/dash/internal/model"
	"github.com/klahr/dash/internal/perm"
	"github.com/klahr/dash/internal/textutil"
)

// Chatter streams one assistant reply to a conversation. dir is the working
// directory to answer from (a project's main checkout), or "" for the default.
type Chatter interface {
	Stream(ctx context.Context, dir string, history []ChatMessage, emit func(ChatDelta)) error
}

// Chat tool modes for ClaudeCodeChat.Tools.
const (
	ChatReadOnly = "readonly" // Read, Grep, Glob
	ChatShell    = "shell"    // every tool, settings and MCP servers, as `claude` in a terminal
)

// ClaudeCodeChat answers chat through the Claude Code CLI, so it bills the
// account `claude` is logged into (e.g. a Pro/Max subscription) instead of an
// API key. Each turn is a fresh `claude -p` run with the conversation so far
// in the prompt.
type ClaudeCodeChat struct {
	Bin   string // default "claude"
	Dir   string // working directory of the global chat (Stream gets no dir); default os.TempDir()
	Tools string // ChatReadOnly (default) or ChatShell
	// AllowedTools run without asking in shell mode (--allowedTools), e.g. "Bash(git status *)".
	AllowedTools []string
	// PermissionMode is passed as --permission-mode in shell mode, e.g. "auto".
	// Stream takes it from ctx (WithPermissionMode).
	PermissionMode string
	// Perms and PermURL serve the --permission-prompt-tool in shell mode. A
	// turn whose ctx carries an approver (WithApprover) asks it before every
	// tool call that isn't allowed already; without one, those calls are denied.
	Perms   *perm.Broker
	PermURL string
	// Board and BoardURL serve the Dash task tools (mcptools.ServerName) to
	// every turn; a turn whose ctx carries a project (WithProject) defaults to it.
	Board    *mcptools.Tokens
	BoardURL string
	// OnRateLimit receives the rate_limit_info of every rate_limit_event.
	OnRateLimit func(json.RawMessage)
	// CLI collects what looks changed about the Claude Code CLI (optional).
	CLI *claudecli.Monitor
}

type approverKey struct{}

// WithApprover makes chat turns run with ctx ask before each shell-mode tool call.
func WithApprover(ctx context.Context, ask perm.AskFunc) context.Context {
	return context.WithValue(ctx, approverKey{}, ask)
}

func approverFrom(ctx context.Context) perm.AskFunc {
	ask, _ := ctx.Value(approverKey{}).(perm.AskFunc)
	return ask
}

type permissionModeKey struct{}

// WithPermissionMode makes chat turns run with ctx use --permission-mode mode
// in shell mode; "" keeps the default.
func WithPermissionMode(ctx context.Context, mode string) context.Context {
	return context.WithValue(ctx, permissionModeKey{}, mode)
}

type projectKey struct{}

// WithProject makes chat turns run with ctx use projectID when a Dash tool
// call names no project.
func WithProject(ctx context.Context, projectID string) context.Context {
	return context.WithValue(ctx, projectKey{}, projectID)
}

type coordinatorKey struct{}

// AsCoordinator makes chat turns run with ctx a goal's coordinator: read-only
// (Read, Grep, Glob, whatever the chat's mode), with the coordinator's
// system prompt. Its Dash tools are the goal's (see mcptools.WithGoal).
func AsCoordinator(ctx context.Context) context.Context {
	return context.WithValue(ctx, coordinatorKey{}, true)
}

func coordinatorFrom(ctx context.Context) bool {
	b, _ := ctx.Value(coordinatorKey{}).(bool)
	return b
}

type readOnlyKey struct{}

// ReadOnly makes chat turns run with ctx read-only (Read, Grep, Glob),
// whatever the chat's mode: a turn nobody watches, such as the automatic
// review of a finished task, has nobody to approve a tool call.
func ReadOnly(ctx context.Context) context.Context {
	return context.WithValue(ctx, readOnlyKey{}, true)
}

// IsReadOnly says whether ctx was made read-only with ReadOnly.
func IsReadOnly(ctx context.Context) bool {
	b, _ := ctx.Value(readOnlyKey{}).(bool)
	return b
}

func (c ClaudeCodeChat) shell() bool { return c.Tools == ChatShell }

// CoordinatorSystem is a goal coordinator's system prompt.
const CoordinatorSystem = "You are the coordinator of a goal in Dash, an AI-native development environment where each task runs Claude Code " +
	"in its own git worktree, and a person reviews and merges what it did. You run in the project's checkout and can read the code with Read, Grep and Glob; " +
	"you cannot edit files or run commands. You plan the work towards the goal and dispatch it as tasks with the " + mcptools.ServerName + " tools, " +
	"and when a task of the goal enters review, fails or is merged you are woken to look at it. You never approve or merge a task: the user does. " +
	"On a wake-up, read the task's diff (get_diff) or log (get_log), then do what the goal needs: send it back with notes (send_back) when it isn't right, " +
	"post a short review note for the user (post_review_note) when it is ready for them, add a follow-up (create_todo), or drop or rework planned tasks " +
	"(delete_todo, update_todo). Keep within the goal's budget. Record every decision with add_log, saying what and why. " +
	"When everything the goal needs is merged, call finish_goal; when you can't go on without the user, call ask_user. Keep your replies short."

// chatTools is what the chat's tools can do, for its system prompt.
func (c ClaudeCodeChat) chatTools() string {
	if c.shell() {
		return " and have all of Claude Code's tools, e.g. Read, Grep, Glob, Bash, Edit, Write, web access and the user's MCP servers. " +
			"The user approves each tool call their settings don't already allow in the chat before it runs; if they deny one, don't retry it, ask what to do instead."
	}
	return " and can read files with Read, Grep and Glob. You cannot edit files or run commands."
}

// chatSystemFor is a chat turn's system prompt: CoordinatorSystem for a
// goal's coordinator, else chatSystem. board says whether the turn has the
// Dash task tools' server.
func chatSystemFor(coordinator bool, dir, tools string, board bool) string {
	if coordinator {
		return CoordinatorSystem
	}
	return chatSystem(dir, tools, board)
}

// chatSystem is a chat's system prompt: where it runs (dir: a project's
// checkout, else the home directory), what its tools can do (tools, a
// sentence after "You run in …"), and, with board, the Dash task tools.
func chatSystem(dir, tools string, board bool) string {
	where := " You run in the user's home directory"
	if dir != "" {
		where = " You run in the project's checkout"
	}
	s := (&Chat{}).defaultSystem() + where + tools
	if dir != "" {
		s += " Look at the code before answering questions about it."
	}
	if board {
		s += " You can list, create, queue, change and delete Dash tasks with the " + mcptools.ServerName + " tools; create them as drafts and queue a draft (queue_todo) only when the user asks for it to run. " +
			"Fix a task's title, prompt, priority or dependencies with update_todo; delete a task (delete_todo) only when the user asks to remove it. " +
			"queue_todo also retries a failed task. Stop a queued or running task (stop_todo), or stop it, change its prompt and run it again (restart_todo), " +
			"only when the user explicitly asks to stop, restart or rerun it. " +
			"When the user decides to build or change something, create a Dash task for it instead of editing code yourself. " +
			"To show the user a file you made or found, call show_file with its absolute path: an image (PNG, JPEG, GIF, WebP or SVG) shows in your reply, " +
			"and a PDF or a text file (.txt, .md, .log, .json, .csv) as a file under it, which the user can open. show_image shows images only. " +
			"Don't open files in another viewer: the user may be on another computer."
	}
	return s
}

// args builds the `claude -p` flags. servers are Dash's MCP servers for
// --mcp-config, by name: the task tools (mcptools.ServerName) and, in shell
// mode, the permission prompt (perm.ServerName). Shell mode gets what
// `claude` has in a terminal: every tool, the user's settings, hooks and MCP
// servers.
func (c ClaudeCodeChat) args(dir string, servers map[string]any, coordinator bool) []string {
	args := []string{
		"-p", "--output-format", "stream-json", "--verbose", "--include-partial-messages",
		"--no-session-persistence",
		"--system-prompt", chatSystemFor(coordinator, dir, c.chatTools(), servers[mcptools.ServerName] != nil),
	}
	if !c.shell() {
		args = append(args,
			"--tools", "Read,Grep,Glob",
			"--strict-mcp-config",   // don't load the user's MCP servers
			"--setting-sources", "", // nor their settings/hooks
		)
	}
	args = append(args, mcptools.ConfigArgs(servers)...)
	if servers[mcptools.ServerName] != nil {
		// Readonly has no one to ask, so creating tasks is allowed outright there;
		// shell mode asks for create_todo and queue_todo like for any other tool.
		// AskTools (create_release, the deploy tools) publish to origin or
		// deploy: shell mode asks for them, read-only mode never gets them.
		allow := readOnlyBoardAllow(coordinator)
		if c.shell() {
			allow = boardAllow(mcptools.ReadTools, coordinator)
		}
		args = append(args, mcptools.AllowedToolArgs(mcptools.ServerName, allow...)...)
	}
	if !c.shell() {
		// The user's own remote MCP servers (Account → MCP servers): nobody
		// can be asked in this mode, and the user connected them for their
		// chats. Shell mode asks for them like for any other tool.
		for _, name := range slices.Sorted(maps.Keys(servers)) {
			if strings.HasPrefix(name, mcptools.ExtPrefix) {
				args = append(args, "--allowedTools", "mcp__"+name)
			}
		}
	}
	if c.shell() {
		if servers[perm.ServerName] != nil {
			args = append(args, "--permission-prompt-tool", perm.PromptTool)
		}
		for _, t := range c.AllowedTools {
			args = append(args, "--allowedTools", t)
		}
		if c.PermissionMode != "" {
			args = append(args, "--permission-mode", c.PermissionMode)
		}
	}
	return args
}

func (c ClaudeCodeChat) Stream(ctx context.Context, dir string, history []ChatMessage, emit func(ChatDelta)) error {
	if len(history) == 0 {
		return fmt.Errorf("empty conversation")
	}
	if err := checkLocal(); err != nil {
		return err
	}
	bin := c.Bin
	if bin == "" {
		bin = localrun.Claude
	}
	if mode, ok := ctx.Value(permissionModeKey{}).(string); ok {
		c.PermissionMode = mode
	}
	coordinator := coordinatorFrom(ctx)
	if coordinator || IsReadOnly(ctx) {
		c.Tools = ChatReadOnly // a coordinator only reads the code; its tasks change it
	}
	servers, release := c.chatServers(ctx)
	defer release()
	cmd := exec.CommandContext(ctx, bin, c.args(dir, servers, coordinator)...)
	cmd.Env = localrun.Environ()
	if len(servers) > 0 {
		// Claude waits on the MCP tool while the user decides; don't let it time out first.
		cmd.Env = append(cmd.Env, "MCP_TOOL_TIMEOUT=3600000")
	}
	stdout, stderr, err := startChat(cmd, dir, c.Dir, history, emit)
	if err != nil {
		return err
	}

	st := &chatStreamState{
		emit:        emit,
		onRateLimit: c.OnRateLimit,
		started:     time.Now(),
		think:       newThinkClock(),
		tools:       map[string]string{},
		inputs:      map[string]json.RawMessage{},
	}
	check := c.CLI.Stream()
	pumpLines(stdout, func(line string) {
		check.Line(line) // the chat has no log: the Runners page shows them
		st.line(line)
	})
	err = cmd.Wait()
	localrun.Reap(cmd)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if st.resultErr != nil {
			return st.resultErr
		}
		return fmt.Errorf("claude exited: %w: %s", err, strings.TrimSpace(stderr.String()))
	}
	if st.resultErr != nil {
		return st.resultErr
	}
	check.End()
	emit(usageDelta(st.finishUsage()))
	emit(ChatDelta{Kind: "done"})
	return nil
}

// chatServers are Dash's MCP servers for a chat turn run with ctx, by name
// (see args), and the release of their tokens. The tools and permission
// prompts act as the user the turn runs for, in their org; a turn without
// one (no signed-in user) gets neither.
func (c ClaudeCodeChat) chatServers(ctx context.Context) (map[string]any, func()) {
	servers := map[string]any{}
	var releases []func()
	if cfg, ext, release := chatBoard(ctx, c.Board, c.BoardURL); cfg != nil {
		releases = append(releases, release)
		servers[mcptools.ServerName] = cfg
		maps.Copy(servers, ext)
	}
	caller, hasCaller := mcptools.CallerFrom(ctx)
	if ask := approverFrom(ctx); c.shell() && ask != nil && c.Perms != nil && c.PermURL != "" && hasCaller {
		token, release := c.Perms.RegisterFunc(caller, ask)
		releases = append(releases, release)
		servers[perm.ServerName] = perm.ServerConfig(c.PermURL, token)
	}
	return servers, func() {
		for i := len(releases) - 1; i >= 0; i-- {
			releases[i]()
		}
	}
}

// chatStreamState turns the stream-json lines of one chat turn into
// ChatDeltas, and keeps what the turn ends with: its error and usage.
type chatStreamState struct {
	emit        func(ChatDelta)
	onRateLimit func(json.RawMessage)
	started     time.Time
	think       *thinkClock

	wroteText, newMessage bool
	usage                 *model.ChatUsage
	tools                 map[string]string          // tool_use id → tool
	inputs                map[string]json.RawMessage // tool_use id → input, of show_image and show_file calls
	resultErr             error
}

// line handles one stream-json line. Lines that aren't stream-json events
// are skipped.
func (s *chatStreamState) line(line string) {
	ev, ok := parseStreamLine(line)
	if !ok {
		return
	}
	switch ev.Type {
	case "rate_limit_event":
		rateLimit(ev, s.onRateLimit)
	case "stream_event":
		s.streamEvent(&ev)
	case "assistant", "user":
		s.message(ev.Message.Content)
	case "result":
		s.resultErr = resultErr(ev) // the same rule as a task run's: see resultFailed
		u := resultUsage(ev)
		s.usage = &u
	}
}

// streamEvent handles a partial message event: text and thinking deltas.
func (s *chatStreamState) streamEvent(ev *streamEvent) {
	switch ev.Event.Type {
	case "message_start":
		s.newMessage = true
	case "content_block_start":
		if t := ev.Event.ContentBlock.Type; t == "thinking" || t == "redacted_thinking" {
			s.think.begin()
		}
	case "content_block_stop":
		s.think.end()
	case "content_block_delta":
		switch d := ev.Event.Delta; d.Type {
		case "text_delta":
			text := d.Text
			// Tool use splits a reply across messages; keep their text apart.
			if s.newMessage && s.wroteText {
				text = "\n\n" + text
			}
			s.newMessage, s.wroteText = false, true
			s.emit(ChatDelta{Kind: "text", Text: text})
		case "thinking_delta":
			if d.Thinking != "" {
				s.emit(ChatDelta{Kind: "thinking", Text: d.Thinking})
			}
		}
	}
}

// message handles the tool_use and tool_result blocks of a complete message.
func (s *chatStreamState) message(content []contentBlock) {
	for _, b := range content {
		d, ok := b.delta()
		if !ok {
			continue
		}
		if b.Type == "tool_use" {
			s.tools[b.ID] = b.Name
			if server, tool := claudeTool(b.Name); boardTool(server) && (tool == mcptools.ShowImageTool || tool == mcptools.ShowFileTool) {
				s.inputs[b.ID] = b.Input
			}
		}
		if b.Type == "tool_result" && !b.IsError {
			server, tool := claudeTool(s.tools[b.ToolUseID])
			boardResult(&d, server, tool, s.inputs[b.ToolUseID], b.resultText())
		}
		s.emit(d)
	}
}

// finishUsage is the turn's usage, with its duration measured here when
// the result didn't report one, and the time spent thinking.
func (s *chatStreamState) finishUsage() model.ChatUsage {
	var u model.ChatUsage
	if s.usage != nil {
		u = *s.usage
	}
	if u.DurationMS == 0 {
		u.DurationMS = time.Since(s.started).Milliseconds()
	}
	u.ThinkingMS = s.think.ms()
	return u
}

// chatBoard is the config of the Dash task tools' server for a chat turn
// run with ctx, acting as its caller (in its project, goal or hub), the
// configs of the caller's remote MCP servers (mcptools.Tokens.ExtServers,
// by name), and the release of its token; nil without a board or a caller.
func chatBoard(ctx context.Context, board *mcptools.Tokens, url string) (cfg, ext map[string]any, release func()) {
	caller, ok := mcptools.CallerFrom(ctx)
	if board == nil || url == "" || !ok {
		return nil, nil, nil
	}
	pid, _ := ctx.Value(projectKey{}).(string)
	var token string
	goal := mcptools.GoalFrom(ctx)
	hp, hub := mcptools.HubFrom(ctx)
	switch {
	case hub && goal != "":
		token, release = board.RegisterHubGoal(caller, hp, goal)
	case hub:
		token, release = board.RegisterHub(caller, hp, boardApprover(ctx)) // a turn for this runner's hub uses the hub's board
	case goal != "":
		token, release = board.RegisterGoal(caller, pid, goal) // a coordinator never gets update_project
	default:
		token, release = board.Register(caller, pid, boardApprover(ctx))
	}
	return mcptools.ServerConfig(url, token), board.ExtServers(ctx, token, url), release
}

// boardApprover asks the user of the chat turn run with ctx to approve a
// mcptools.SelfAskTools call, in any mode; nil without an approver.
func boardApprover(ctx context.Context) mcptools.Approver {
	ask := approverFrom(ctx)
	if ask == nil {
		return nil
	}
	return func(c context.Context, tool string, input json.RawMessage) (bool, string) {
		a := ask(c, tool, input)
		return a.Allow, a.Message
	}
}

// maxToolOutput caps the tool output sent to the chat per call.
const maxToolOutput = 20_000

// contentBlock is a text or tool_use (assistant) or tool_result (user) block
// of a complete stream-json message. The chat takes text from deltas instead.
type contentBlock struct {
	Type      string          `json:"type"`
	Text      string          `json:"text"`
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Input     json.RawMessage `json:"input"`
	ToolUseID string          `json:"tool_use_id"`
	Content   json.RawMessage `json:"content"` // a string or [{"type":"text","text":…}, …]
	IsError   bool            `json:"is_error"`
}

func (b contentBlock) delta() (ChatDelta, bool) {
	switch b.Type {
	case "tool_use":
		return ChatDelta{Kind: "tool_use", ID: b.ID, Tool: b.Name, Input: b.Input}, true
	case "tool_result":
		return ChatDelta{Kind: "tool_result", ID: b.ToolUseID, Text: clipToolOutput(b.resultText()), IsError: b.IsError}, true
	}
	return ChatDelta{}, false
}

// resultText is a tool_result block's text, in full.
func (b contentBlock) resultText() string {
	var text string
	if json.Unmarshal(b.Content, &text) == nil {
		return text
	}
	var parts []struct{ Type, Text string }
	_ = json.Unmarshal(b.Content, &parts)
	var sb strings.Builder
	for _, p := range parts {
		if p.Type == "text" {
			sb.WriteString(p.Text)
		}
	}
	return sb.String()
}

// claudeTool is the MCP server and tool name names, as Claude Code names
// it ("mcp__dash_board__show_file"). A bare name ("show_file") counts as
// the Dash board's: Claude Code names its own tools ("Read") that way, and
// the board's names none of them.
func claudeTool(name string) (server, tool string) {
	if s, t, ok := mcptools.SplitToolName(name); ok {
		return s, t
	}
	return mcptools.ServerName, name
}

// boardTool reports whether MCP server server is the Dash board's. A call
// that names no server ("", as a Codex item may) is not.
func boardTool(server string) bool { return server == mcptools.ServerName }

// boardResult adds to d, the result of a call of tool on MCP server server
// (see boardTool) with input, what the Dash board's tools give the chat: the
// file show_image or show_file showed, or the task create_todo made, read
// from its whole result text (d's copy may be cut short). A failed call
// gives nothing.
func boardResult(d *ChatDelta, server, tool string, input json.RawMessage, text string) {
	if d.IsError || !boardTool(server) {
		return
	}
	switch tool {
	case mcptools.ShowImageTool, mcptools.ShowFileTool:
		d.File = ShownFile(tool, input)
	case "create_todo":
		d.Task = CreatedTask(text)
	}
}

// planItem is an item of an agent's plan, as Claude Code's TodoWrite takes
// it: Status is pending, in_progress or completed.
type planItem struct {
	Content string `json:"content"`
	Status  string `json:"status"`
}

// todoWriteDeltas show a version of an agent's plan as Claude Code's would
// be: a TodoWrite call with id, and its result.
func todoWriteDeltas(id string, items []planItem) []ChatDelta {
	if items == nil {
		items = []planItem{}
	}
	input, _ := json.Marshal(map[string]any{"todos": items})
	return []ChatDelta{{Kind: "tool_use", ID: id, Tool: "TodoWrite", Input: input}, {Kind: "tool_result", ID: id}}
}

// ShownFile is the file a call of tool (mcptools.ShowImageTool or
// ShowFileTool) that worked (with input) showed, read again here, where
// the chat runs; nil when it can't be read now.
func ShownFile(tool string, input json.RawMessage) *mcptools.File {
	var in struct {
		Path string `json:"path"`
	}
	if json.Unmarshal(input, &in) != nil {
		return nil
	}
	f, err := mcptools.ReadShown(tool, in.Path)
	if err != nil {
		return nil
	}
	return &f
}

// createdTitleLen is how long the title CreatedTask makes from an untitled
// task's prompt may be, in runes.
const createdTitleLen = 60

// CreatedTask is the task a create_todo result (the task, as JSON) names,
// or nil when it names none.
func CreatedTask(result string) *model.ChatTask {
	var t struct {
		ID     string `json:"id"`
		Title  string `json:"title"`
		Prompt string `json:"prompt"`
	}
	if json.Unmarshal([]byte(result), &t) != nil || t.ID == "" {
		return nil
	}
	title := t.Title
	if strings.TrimSpace(title) == "" {
		title = textutil.TitleLine(t.Prompt, createdTitleLen)
	}
	return &model.ChatTask{ID: t.ID, Title: title}
}

// transcript renders the conversation as one prompt. A single question is
// passed through as-is. A "!" command the user ran is shown as theirs, with
// its output (ShellText).
func transcript(history []ChatMessage) string {
	if len(history) == 1 {
		return ShellText(history[0])
	}
	var b strings.Builder
	b.WriteString("Here is our conversation so far:\n\n<conversation>\n")
	for _, m := range history[:len(history)-1] {
		fmt.Fprintf(&b, "<%s>\n%s\n</%s>\n", m.Role, ShellText(m), m.Role)
	}
	b.WriteString("</conversation>\n\nReply to my latest message:\n\n")
	b.WriteString(ShellText(history[len(history)-1]))
	return b.String()
}
