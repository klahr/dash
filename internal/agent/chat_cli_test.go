package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/klahr/dash/internal/mcptools"
	"github.com/klahr/dash/internal/model"
	"github.com/klahr/dash/internal/perm"
	"github.com/klahr/dash/internal/testbin"
)

// flag returns the value after name in args, and whether name is there.
func flag(args []string, name string) (string, bool) {
	i := slices.Index(args, name)
	if i < 0 || i+1 >= len(args) {
		return "", i >= 0
	}
	return args[i+1], true
}

func TestChatArgsReadOnly(t *testing.T) {
	for _, c := range []ClaudeCodeChat{{}, {Tools: ChatReadOnly, AllowedTools: []string{"Bash(ls *)"}}} {
		args := c.args("", nil, false)
		if tools, _ := flag(args, "--tools"); tools != "Read,Grep,Glob" {
			t.Errorf("%q: --tools %q", c.Tools, tools)
		}
		for _, f := range []string{"--mcp-config", "--permission-prompt-tool", "--allowedTools"} {
			if _, ok := flag(args, f); ok {
				t.Errorf("%q: read-only chat should not pass %s", c.Tools, f)
			}
		}
		if _, ok := flag(args, "--strict-mcp-config"); !ok {
			t.Error("--strict-mcp-config missing")
		}
		if sys, _ := flag(args, "--system-prompt"); !strings.Contains(sys, "cannot edit files or run commands") {
			t.Errorf("system prompt: %q", sys)
		}
	}
}

// The system prompt names the Dash task tools only when the turn has them:
// a board without a caller adds no server.
func TestChatArgsBoardPrompt(t *testing.T) {
	c := ClaudeCodeChat{Board: &mcptools.Tokens{}, BoardURL: "http://127.0.0.1:1"}
	if sys, _ := flag(c.args("", nil, false), "--system-prompt"); strings.Contains(sys, mcptools.ServerName) {
		t.Errorf("system prompt without the board server names its tools: %q", sys)
	}
	servers := map[string]any{mcptools.ServerName: mcptools.ServerConfig("http://127.0.0.1:1", "tok")}
	if sys, _ := flag(c.args("", servers, false), "--system-prompt"); !strings.Contains(sys, mcptools.ServerName) {
		t.Errorf("system prompt with the board server: %q", sys)
	}
}

func TestChatArgsShell(t *testing.T) {
	c := ClaudeCodeChat{Tools: ChatShell, AllowedTools: []string{"Bash(ssh defaultuser@phone *)", "Read"}}
	servers := map[string]any{perm.ServerName: perm.ServerConfig("http://127.0.0.1:1", "tok")}
	b, _ := json.Marshal(map[string]any{"mcpServers": servers})
	cfg := string(b)
	args := c.args("/repo", servers, false)
	// Same access as `claude` in a terminal: all tools, the user's settings and MCP servers.
	for _, f := range []string{"--tools", "--strict-mcp-config", "--setting-sources"} {
		if _, ok := flag(args, f); ok {
			t.Errorf("shell chat should not pass %s", f)
		}
	}
	if got, _ := flag(args, "--mcp-config"); got != cfg {
		t.Errorf("--mcp-config %q", got)
	}
	if got, _ := flag(args, "--permission-prompt-tool"); got != perm.PromptTool {
		t.Errorf("--permission-prompt-tool %q", got)
	}
	var allowed []string
	for i, a := range args {
		if a == "--allowedTools" {
			allowed = append(allowed, args[i+1])
		}
	}
	if !slices.Equal(allowed, c.AllowedTools) {
		t.Errorf("--allowedTools %q", allowed)
	}
	sys, _ := flag(args, "--system-prompt")
	if !strings.Contains(sys, "Bash") || strings.Contains(sys, "cannot edit") || !strings.Contains(sys, "project's checkout") {
		t.Errorf("system prompt: %q", sys)
	}

	// Without a prompt server, nothing is wired up to ask.
	if _, ok := flag(c.args("", nil, false), "--permission-prompt-tool"); ok {
		t.Error("--permission-prompt-tool without --mcp-config")
	}
	if _, ok := flag(args, "--permission-mode"); ok {
		t.Error("--permission-mode without one set")
	}

	// A permission mode keeps the prompt tool for what it doesn't approve.
	c.PermissionMode = "auto"
	args = c.args("/repo", servers, false)
	if m, _ := flag(args, "--permission-mode"); m != "auto" {
		t.Errorf("--permission-mode %q", m)
	}
	if got, _ := flag(args, "--permission-prompt-tool"); got != perm.PromptTool {
		t.Errorf("--permission-prompt-tool %q", got)
	}
	if _, ok := flag((ClaudeCodeChat{PermissionMode: "auto"}).args("", nil, false), "--permission-mode"); ok {
		t.Error("read-only chat should not pass --permission-mode")
	}
}

// The Dash task tools are wired up in both modes: readonly may create, change
// and queue tasks without asking, shell mode asks for create_todo and
// queue_todo like for any other tool. update_project asks the user itself
// (it blocks on the chat's approver), so Claude Code passes it in both.
func TestChatArgsBoard(t *testing.T) {
	board := mcptools.ServerConfig("http://127.0.0.1:1", "b")
	allowed := func(args []string) []string {
		var out []string
		for i, a := range args {
			if a == "--allowedTools" {
				out = append(out, args[i+1])
			}
		}
		return out
	}
	ro := ClaudeCodeChat{Tools: ChatReadOnly, AllowedTools: []string{"Bash(ls *)"}}.args("", map[string]any{mcptools.ServerName: board}, false)
	if cfg, _ := flag(ro, "--mcp-config"); !strings.Contains(cfg, `"`+mcptools.ServerName+`"`) || !strings.Contains(cfg, "/mcp/dash") {
		t.Errorf("readonly --mcp-config %q", cfg)
	}
	if _, ok := flag(ro, "--strict-mcp-config"); !ok {
		t.Error("--strict-mcp-config missing")
	}
	if got := allowed(ro); !slices.Equal(got, []string{"mcp__dash_board__list_projects", "mcp__dash_board__list_todos",
		"mcp__dash_board__get_todo", "mcp__dash_board__create_todo", "mcp__dash_board__queue_todo",
		"mcp__dash_board__stop_todo", "mcp__dash_board__restart_todo", "mcp__dash_board__update_todo", "mcp__dash_board__delete_todo",
		"mcp__dash_board__combine_todos", "mcp__dash_board__group_todos", "mcp__dash_board__group_under_parent", "mcp__dash_board__get_project", "mcp__dash_board__update_project",
		"mcp__dash_board__report_issue", "mcp__dash_board__read_try_terminal",
		"mcp__dash_board__list_goals", "mcp__dash_board__get_goal", "mcp__dash_board__create_goal", "mcp__dash_board__update_goal",
		"mcp__dash_board__pause_goal", "mcp__dash_board__resume_goal", "mcp__dash_board__stop_goal",
		"mcp__dash_board__delete_goal", "mcp__dash_board__accept_goal_plan", "mcp__dash_board__reject_goal_plan", "mcp__dash_board__message_goal",
		"mcp__dash_board__list_cards", "mcp__dash_board__get_card", "mcp__dash_board__create_card", "mcp__dash_board__update_card",
		"mcp__dash_board__comment_card", "mcp__dash_board__start_card", "mcp__dash_board__link_card", "mcp__dash_board__list_deploys",
		"mcp__dash_board__show_image", "mcp__dash_board__show_file"}) {
		t.Errorf("readonly --allowedTools %q", got)
	}
	if _, ok := flag(ro, "--permission-prompt-tool"); ok {
		t.Error("readonly chat should not pass --permission-prompt-tool")
	}

	sh := ClaudeCodeChat{Tools: ChatShell, AllowedTools: []string{"Read"}}.args("", map[string]any{
		mcptools.ServerName: board, perm.ServerName: perm.ServerConfig("http://127.0.0.1:1", "p")}, false)
	var cfg struct{ MCPServers map[string]any }
	raw, _ := flag(sh, "--mcp-config")
	if err := json.Unmarshal([]byte(raw), &cfg); err != nil || len(cfg.MCPServers) != 2 {
		t.Errorf("shell --mcp-config %q", raw)
	}
	if got := allowed(sh); !slices.Equal(got, []string{"mcp__dash_board__list_projects", "mcp__dash_board__list_todos",
		"mcp__dash_board__get_todo", "mcp__dash_board__get_project", "mcp__dash_board__read_try_terminal",
		"mcp__dash_board__list_goals", "mcp__dash_board__get_goal", "mcp__dash_board__list_cards", "mcp__dash_board__get_card", "mcp__dash_board__list_deploys",
		"mcp__dash_board__show_image", "mcp__dash_board__show_file", "mcp__dash_board__update_project", "Read"}) {
		t.Errorf("shell --allowedTools %q", got)
	}
	if got, _ := flag(sh, "--permission-prompt-tool"); got != perm.PromptTool {
		t.Errorf("--permission-prompt-tool %q", got)
	}
}

// A goal's coordinator only reads the code, with its own system prompt, and
// may call its goal's tools without asking.
func TestCoordinatorArgs(t *testing.T) {
	board := mcptools.ServerConfig("http://127.0.0.1:1", "b")
	args := ClaudeCodeChat{Tools: ChatReadOnly}.args("/repo", map[string]any{mcptools.ServerName: board}, true)
	if got, _ := flag(args, "--system-prompt"); got != CoordinatorSystem {
		t.Errorf("--system-prompt %q", got)
	}
	if got, _ := flag(args, "--tools"); got != "Read,Grep,Glob" {
		t.Errorf("--tools %q", got)
	}
	var allowed []string
	for i, a := range args {
		if a == "--allowedTools" {
			allowed = append(allowed, args[i+1])
		}
	}
	for _, tool := range []string{"propose_plan", "send_back", "finish_goal", "create_todo"} {
		if !slices.Contains(allowed, "mcp__dash_board__"+tool) {
			t.Errorf("%s not allowed: %v", tool, allowed)
		}
	}
	if !strings.Contains(CoordinatorSystem, "never approve or merge") {
		t.Error("the coordinator isn't told it never approves or merges")
	}
}

func TestToolBlockDeltas(t *testing.T) {
	var ev struct {
		Message struct{ Content []contentBlock } `json:"message"`
	}
	line := `{"message":{"content":[
		{"type":"text","text":"hi"},
		{"type":"tool_use","id":"t1","name":"Bash","input":{"command":"uname -a"}},
		{"type":"tool_result","tool_use_id":"t1","content":"Linux"},
		{"type":"tool_result","tool_use_id":"t2","content":[{"type":"text","text":"a"},{"type":"text","text":"b"}],"is_error":true}]}}`
	if err := json.Unmarshal([]byte(line), &ev); err != nil {
		t.Fatal(err)
	}
	var got []ChatDelta
	for _, b := range ev.Message.Content {
		if d, ok := b.delta(); ok {
			got = append(got, d)
		}
	}
	if len(got) != 3 {
		t.Fatalf("got %d deltas: %+v", len(got), got)
	}
	if got[0].Kind != "tool_use" || got[0].ID != "t1" || got[0].Tool != "Bash" || string(got[0].Input) != `{"command":"uname -a"}` {
		t.Errorf("tool_use: %+v", got[0])
	}
	if got[1].Kind != "tool_result" || got[1].ID != "t1" || got[1].Text != "Linux" || got[1].IsError {
		t.Errorf("tool_result: %+v", got[1])
	}
	if got[2].Text != "ab" || !got[2].IsError {
		t.Errorf("tool_result parts: %+v", got[2])
	}
}

// TestCreatedTaskDelta: a create_todo result that worked carries the task
// it made, read from the whole result even when the chat's copy is cut;
// other tools' results and failed calls carry none.
func TestCreatedTaskDelta(t *testing.T) {
	testbin.SkipOnWindows(t, "runs a #!/bin/sh stand-in for claude")
	long := strings.Repeat("x", 2*maxToolOutput)
	result, _ := json.Marshal(fmt.Sprintf("{\n  \"id\": \"t42\",\n  \"title\": \"Fix login\",\n  \"prompt\": %q,\n  \"status\": \"draft\"\n}", long))
	msg := func(role, content string) string {
		return fmt.Sprintf(`{"type":%q,"message":{"content":[%s]}}`, role, content)
	}
	lines := []string{
		msg("assistant", `{"type":"tool_use","id":"u1","name":"mcp__dash_board__create_todo","input":{"title":"Fix login"}}`),
		msg("user", `{"type":"tool_result","tool_use_id":"u1","content":`+string(result)+`}`),
		msg("assistant", `{"type":"tool_use","id":"u2","name":"mcp__dash_board__get_todo","input":{"todo":"t42"}}`),
		msg("user", `{"type":"tool_result","tool_use_id":"u2","content":"{\"id\":\"t42\"}"}`),
		msg("assistant", `{"type":"tool_use","id":"u3","name":"mcp__dash_board__create_todo","input":{}}`),
		msg("user", `{"type":"tool_result","tool_use_id":"u3","content":"title or prompt is required","is_error":true}`),
		`{"type":"result","subtype":"success","is_error":false,"result":""}`,
	}
	var script strings.Builder
	script.WriteString("#!/bin/sh\ncat >/dev/null\ncat <<'EOF'\n")
	for _, l := range lines {
		script.WriteString(l + "\n")
	}
	script.WriteString("EOF\n")
	bin := filepath.Join(t.TempDir(), "claude")
	testbin.Write(t, bin, script.String())
	tasks := map[string]*model.ChatTask{}
	err := ClaudeCodeChat{Bin: bin}.Stream(context.Background(), t.TempDir(), []ChatMessage{{Role: "user", Content: "q"}}, func(d ChatDelta) {
		if d.Kind == "tool_result" {
			tasks[d.ID] = d.Task
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := tasks["u1"]; got == nil || got.ID != "t42" || got.Title != "Fix login" {
		t.Errorf("create_todo's task: %+v", got)
	}
	if len(tasks) != 3 || tasks["u2"] != nil || tasks["u3"] != nil {
		t.Errorf("tasks on other results: %+v", tasks)
	}
}

func TestCreatedTask(t *testing.T) {
	for in, want := range map[string]*model.ChatTask{
		`{"id":"a1","title":"Fix login","status":"draft"}`:                 {ID: "a1", Title: "Fix login"},
		`{"id":"a1","title":"","prompt":"Add a test\nfor the login page"}`: {ID: "a1", Title: "Add a test"},
		`{"id":"a1","waiting":"pace","title":"Paced"}`:                     {ID: "a1", Title: "Paced"},
		`{"id":"a1","prompt":"\n# Faster   search\nbody"}`:                 {ID: "a1", Title: "Faster search"},
		`{"title":"no id"}`: nil,
		`created task a1`:   nil,
	} {
		got := CreatedTask(in)
		if (got == nil) != (want == nil) || got != nil && *got != *want {
			t.Errorf("CreatedTask(%q) = %+v, want %+v", in, got, want)
		}
	}
}

// A note of what the user did from a task's card shows to them as "You
// queued *…*." and reaches Claude as something they did, with the task's id.
func TestTranscriptShowsActionNotes(t *testing.T) {
	q := model.ChatAction{Kind: model.ChatQueued, Todo: "t1", Title: "Fix *login*"}
	d := model.ChatAction{Kind: model.ChatDiscarded, Todo: "t2", Title: "Old idea"}
	if got := ChatActionNote(q); got != "You queued *Fix login*." {
		t.Errorf("note: %q", got)
	}
	if got := ChatActionNote(d); got != "You discarded *Old idea*." {
		t.Errorf("note: %q", got)
	}
	history := []ChatMessage{
		{Role: "user", Content: "make two tasks"},
		{Role: "assistant", Content: "done", Tasks: []model.ChatTask{{ID: "t1"}, {ID: "t2"}}},
		{Role: "user", Content: ChatActionNote(q), Action: &q},
		{Role: "user", Content: ChatActionNote(d), Action: &d},
		{Role: "user", Content: "anything else?"},
	}
	got := transcript(history)
	for _, want := range []string{`I queued the draft task "Fix *login*" (id t1) myself`, "don't queue it again", `I discarded the draft task "Old idea" (id t2)`} {
		if !strings.Contains(got, want) {
			t.Errorf("transcript lacks %q:\n%s", want, got)
		}
	}
	if plain := WithShellText(history); plain[2].Action != nil || !strings.Contains(plain[2].Content, "id t1") || history[2].Action == nil {
		t.Errorf("WithShellText: %+v", plain[2])
	}
}

// TestChatUsage: the turn's tokens come from the result event, and the time
// between a thinking block's start and stop counts as thinking.
func TestChatUsage(t *testing.T) {
	testbin.SkipOnWindows(t, "runs a #!/bin/sh stand-in for claude")
	bin := filepath.Join(t.TempDir(), "claude")
	script := `#!/bin/sh
cat >/dev/null
echo '{"type":"stream_event","event":{"type":"message_start"}}'
echo '{"type":"stream_event","event":{"type":"content_block_start","content_block":{"type":"thinking"}}}'
echo '{"type":"stream_event","event":{"type":"content_block_delta","delta":{"type":"thinking_delta","thinking":"hmm"}}}'
sleep 0.3
echo '{"type":"stream_event","event":{"type":"content_block_stop"}}'
echo '{"type":"stream_event","event":{"type":"content_block_start","content_block":{"type":"text"}}}'
echo '{"type":"stream_event","event":{"type":"content_block_delta","delta":{"type":"text_delta","text":"hi"}}}'
echo '{"type":"stream_event","event":{"type":"content_block_stop"}}'
echo '{"type":"result","subtype":"success","is_error":false,"result":"hi","duration_ms":4200,"usage":{"input_tokens":12,"output_tokens":345,"cache_read_input_tokens":1000,"cache_creation_input_tokens":50}}'
`
	testbin.Write(t, bin, script)
	var got []ChatDelta
	err := ClaudeCodeChat{Bin: bin}.Stream(context.Background(), t.TempDir(), []ChatMessage{{Role: "user", Content: "q"}}, func(d ChatDelta) { got = append(got, d) })
	if err != nil {
		t.Fatal(err)
	}
	if n := len(got); n < 2 || got[n-1].Kind != "done" || got[n-2].Kind != "usage" {
		t.Fatalf("want usage then done at the end, got %+v", got)
	}
	u := got[len(got)-2].Usage
	if u.InputTokens != 12 || u.OutputTokens != 345 || u.CacheReadTokens != 1000 || u.CacheCreationTokens != 50 || u.DurationMS != 4200 {
		t.Errorf("usage: %+v", u)
	}
	if u.ThinkingMS < 250 || u.ThinkingMS > 2000 {
		t.Errorf("thinking ms = %d, want about 300", u.ThinkingMS)
	}
}

// TestChatResultFails: a chat turn fails on the same results a task run
// does, error_max_turns with is_error false among them.
func TestChatResultFails(t *testing.T) {
	for line, fails := range map[string]bool{
		`{"type":"result","subtype":"success","is_error":false,"result":"hi"}`:               false,
		`{"type":"result","subtype":"success","is_error":true,"result":"boom"}`:              true,
		`{"type":"result","subtype":"error_max_turns","is_error":false,"result":"no turns"}`: true,
	} {
		s := &chatStreamState{emit: func(ChatDelta) {}}
		s.line(line)
		if (s.resultErr != nil) != fails {
			t.Errorf("%s: err = %v, want fails %v", line, s.resultErr, fails)
		}
		ev, _ := parseStreamLine(line)
		if run := resultErr(ev); (run != nil) != (s.resultErr != nil) {
			t.Errorf("%s: a run's err %v and a chat's %v disagree", line, run, s.resultErr)
		}
		if s.usage == nil {
			t.Errorf("%s: no usage", line)
		}
	}
}

// The user's own remote MCP servers (mcptools.ExtPrefix) are allowed
// outright in a chat nobody can be asked in, and asked for in shell mode.
func TestChatArgsExtServers(t *testing.T) {
	servers := map[string]any{
		mcptools.ServerName:           mcptools.ServerConfig("http://127.0.0.1:1", "tok"),
		mcptools.ExtPrefix + "issues": map[string]any{"type": "http", "url": "http://127.0.0.1:1" + mcptools.ExtPath + "abc"},
	}
	allowed := func(args []string) []string {
		var out []string
		for i, a := range args {
			if a == "--allowedTools" {
				out = append(out, args[i+1])
			}
		}
		return out
	}
	if got := allowed((ClaudeCodeChat{}).args("", servers, false)); !slices.Contains(got, "mcp__ext_issues") {
		t.Errorf("read-only chat: --allowedTools %q", got)
	}
	if got := allowed((ClaudeCodeChat{Tools: ChatShell}).args("", servers, false)); slices.Contains(got, "mcp__ext_issues") {
		t.Errorf("shell chat allows the server without asking: %q", got)
	}
}

// TestBoardResult: only a call that worked of the Dash board's own
// create_todo or show_file carries a task or a file. Claude Code's bare tool
// names count as the board's; a call naming no server (as a Codex item may)
// or another server does not.
func TestBoardResult(t *testing.T) {
	md := filepath.Join(t.TempDir(), "notes.md")
	if err := os.WriteFile(md, []byte("# Notes\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	input, _ := json.Marshal(map[string]string{"path": md})
	const task = `{"id":"a1","title":"T"}`
	bare, _ := claudeTool("create_todo")
	cases := []struct {
		name, server, tool string
		isError            bool
		wantTask, wantFile bool
	}{
		{"board create_todo", mcptools.ServerName, "create_todo", false, true, false},
		{"board show_file", mcptools.ServerName, mcptools.ShowFileTool, false, false, true},
		{"claude bare name", bare, "create_todo", false, true, false},
		{"failed call", mcptools.ServerName, "create_todo", true, false, false},
		{"failed show_file", mcptools.ServerName, mcptools.ShowFileTool, true, false, false},
		{"other server", "other", "create_todo", false, false, false},
		{"other server show_file", "other", mcptools.ShowFileTool, false, false, false},
		{"no server", "", "create_todo", false, false, false},
		{"no server show_file", "", mcptools.ShowFileTool, false, false, false},
		{"other board tool", mcptools.ServerName, "get_todo", false, false, false},
	}
	for _, c := range cases {
		d := ChatDelta{Kind: "tool_result", IsError: c.isError}
		boardResult(&d, c.server, c.tool, input, task)
		if got := d.Task != nil; got != c.wantTask {
			t.Errorf("%s: task %+v, want one: %v", c.name, d.Task, c.wantTask)
		} else if got && d.Task.ID != "a1" {
			t.Errorf("%s: task %+v", c.name, d.Task)
		}
		if got := d.File != nil; got != c.wantFile {
			t.Errorf("%s: file %v, want one: %v", c.name, d.File, c.wantFile)
		}
	}
}
