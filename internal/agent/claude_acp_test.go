package agent

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/klahr/dash/internal/mcptools"
	"github.com/klahr/dash/internal/model"
	"github.com/klahr/dash/internal/perm"
	"github.com/klahr/dash/internal/testbin"
)

// fakeClaudeACP is the Claude Code over ACP profile on a fake translator
// that plays testdata/acp/<script>.jsonl (see fakeGemini), with `claude
// auth status` answering status.
func fakeClaudeACP(t *testing.T, script, status string) (ACP, string) {
	t.Helper()
	path, err := filepath.Abs(filepath.Join("testdata", "acp", script+".jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	log := filepath.Join(t.TempDir(), "agent.log")
	p := *ClaudeACP
	p.Name = "claude-acp-" + t.Name()
	lastCaps.Delete(p.Name)
	p.Bin = os.Args[0]
	p.Args = []string{"-fake-acp", path, log}
	t.Setenv("ANTHROPIC_API_KEY", "")
	authStatus(t, status, nil)
	return ACP{Profile: &p, CLI: &acpChecker{Profile: &p}}, log
}

// authStatus makes `claude auth status` answer out and err.
func authStatus(t *testing.T, out string, err error) {
	t.Helper()
	old := claudeAuthStatus
	claudeAuthStatus = func(context.Context) (string, error) { return out, err }
	t.Cleanup(func() { claudeAuthStatus = old })
}

const (
	claudeSignedIn  = `{"loggedIn":true,"authMethod":"claude.ai","subscriptionType":"max"}`
	claudeSignedOut = `{"loggedIn":false,"authMethod":"none"}`
)

func TestClaudeACPProvider(t *testing.T) {
	p, err := NewProvider(ClaudeACPProvider, Config{Args: []string{"--debug"}})
	if err != nil {
		t.Fatal(err)
	}
	a, ok := p.(*ACP)
	if !ok || a.DisplayName() != "Claude Code (ACP)" || a.bin() != "claude-agent-acp" {
		t.Fatalf("provider = %#v", p)
	}
	// Its own name and label: never the native agent's.
	if p.Name() == DefaultProvider || model.AgentLabel(p.Name()) == model.AgentLabel(model.DefaultAgent) {
		t.Errorf("name %q takes Claude Code's tasks", p.Name())
	}
	if a.AlternativeTo() != DefaultProvider || AlternativeTo(ClaudeACPProvider) != DefaultProvider || AlternativeTo("codex") != "" {
		t.Error("it isn't marked as another way to run Claude Code")
	}
	// What it lacks over ACP isn't declared.
	if CanRuleTools(p) {
		t.Error("tool rules over ACP")
	}
	if _, ok := p.(RateLimitReporter); ok {
		t.Error("rate limits over ACP")
	}
	if _, err := p.Prompt(context.Background(), PromptRequest{Input: "x"}); err == nil {
		t.Error("Prompt answered")
	}
	if args := a.RunArgs(ExecRequest{AddDirs: []string{"/att"}}); !slices.Equal(args, []string{"--debug"}) {
		t.Errorf("args = %v", args)
	}
	if args := a.RunArgs(ExecRequest{Unattended: true}); len(args) != 0 {
		t.Errorf("unattended args = %v", args)
	}
	for in, want := range map[string]string{"": "", "default": "", "opus": "opus", "claude-opus-5-5": "claude-opus-5-5",
		"sonnet[1m]": "sonnet[1m]", "gpt-5.5": "", "gemini-3-pro": ""} {
		if got := ClaudeACP.model(in); got != want {
			t.Errorf("model(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestClaudeACPNeverFallsBackForClaude(t *testing.T) {
	if got := FallbacksFor("", []string{ClaudeACPProvider, "codex"}); !slices.Equal(got, []string{"codex"}) {
		t.Errorf("for claude: %v", got)
	}
	if got := FallbacksFor(DefaultProvider, []string{ClaudeACPProvider}); len(got) != 0 {
		t.Errorf("for claude: %v", got)
	}
	if got := FallbacksFor("codex", []string{ClaudeACPProvider, "claude"}); !slices.Equal(got, []string{ClaudeACPProvider, "claude"}) {
		t.Errorf("for codex: %v", got)
	}
	i := slices.IndexFunc(Providers(), func(p ProviderInfo) bool { return p.Name == ClaudeACPProvider })
	if i < 0 || Providers()[i].AlternativeTo != DefaultProvider || Providers()[i].Default {
		t.Errorf("providers: %+v", Providers())
	}
	// Titles and summaries never go to it.
	c := &ACP{Profile: ClaudeACP, CLI: &acpChecker{Profile: ClaudeACP}}
	c.CLI.cli.Set("0.31.0", nil, func() bool { c.CLI.checked = time.Now(); return true })
	if p := (setPrompter{&Set{list: []Provider{c}}}).pick(); p.Name() != DefaultProvider {
		t.Errorf("titles go to %s", p.Name())
	}
}

func TestClaudeACPChecker(t *testing.T) {
	// Installed and signed in: ready, with the translator's version and
	// the abilities its initialize answer gives.
	a, _ := fakeClaudeACP(t, "claude-acp-check", claudeSignedIn)
	st := a.CLI.Check(context.Background())
	if st.Version != "0.31.0" || st.LoggedOut || st.SignInUnknown || len(st.Warnings) > 0 {
		t.Errorf("status = %+v", st)
	}
	if s := StatusOf(a); !s.Ready() || s.SignIn != model.SignedIn || s.Version != "0.31.0" {
		t.Errorf("agent status = %+v", s)
	}
	if f := Features(a); !slices.Equal(f, []string{model.FeatureResume, model.FeatureMCP, model.FeaturePermissionHook}) {
		t.Errorf("features = %v", f)
	}
	if c := a.Caps(); !c.Load || !c.Resume || !c.Fork || !c.HTTP {
		t.Errorf("caps = %+v", c)
	}

	// Claude Code signed out: the translator opens a session all the
	// same, but it isn't ready.
	out, _ := fakeClaudeACP(t, "claude-acp-check", claudeSignedOut)
	if st := out.CLI.Check(context.Background()); st.Version != "0.31.0" || !st.LoggedOut {
		t.Errorf("signed out: status = %+v", st)
	}
	if s := StatusOf(out); !s.Installed || s.LoggedIn || s.Ready() {
		t.Errorf("signed out: agent status = %+v", s)
	}

	// No claude to ask: not ready, and Runners says why.
	none, _ := fakeClaudeACP(t, "claude-acp-check", "")
	authStatus(t, "", &exec.Error{Name: "claude", Err: exec.ErrNotFound})
	st = none.CLI.Check(context.Background())
	if !st.LoggedOut || len(st.Warnings) != 1 || !strings.Contains(st.Warnings[0], "isn't installed") {
		t.Errorf("no claude: status = %+v", st)
	}

	// An API key signs it in.
	key, _ := fakeClaudeACP(t, "claude-acp-check", claudeSignedOut)
	t.Setenv("ANTHROPIC_API_KEY", "sk-test")
	if st := key.CLI.Check(context.Background()); st.LoggedOut {
		t.Errorf("with a key: status = %+v", st)
	}

	// The translator isn't installed.
	missing := &acpChecker{Profile: &ACPProfile{Name: "claude-acp-missing", Title: "Claude Code (ACP)", Bin: filepath.Join(t.TempDir(), "claude-agent-acp"),
		Install: ClaudeACP.Install, SignIn: func(context.Context) (bool, string) {
			t.Error("sign-in asked without the translator")
			return false, ""
		}}}
	if st := missing.Check(context.Background()); st.Version != "" || len(st.Warnings) != 1 || !strings.Contains(st.Warnings[0], "claude-agent-acp") {
		t.Errorf("missing: status = %+v", st)
	}
}

func TestClaudeACPRun(t *testing.T) {
	a, log := fakeClaudeACP(t, "claude-acp-task", claudeSignedIn)

	b := perm.NewBroker(nil)
	srv := httptest.NewServer(http.HandlerFunc(b.ServeMCP))
	defer srv.Close()
	token, release := b.Register(model.Owner{User: 1, Org: 1}, "t1", "p1")
	defer release()
	asked := make(chan perm.Request, 4)
	go func() {
		seen := map[string]bool{}
		for i := 0; i < 400; i++ {
			for _, r := range b.Pending("p1") {
				if seen[r.ID] {
					continue
				}
				seen[r.ID] = true
				asked <- r
				d := "deny"
				if r.Tool == "Bash" {
					d = "allow"
				}
				_ = b.Decide(r.ID, d, "Not that.")
			}
			time.Sleep(10 * time.Millisecond)
		}
	}()

	var rec recorder
	res, err := a.Run(context.Background(), ExecRequest{
		Dir: t.TempDir(), Prompt: "List the files", Model: "opus", Effort: "high", MaxTurns: 30,
		MCPServers: map[string]any{
			perm.ServerName:     perm.ServerConfig(srv.URL, token),
			mcptools.ServerName: mcptools.ServerConfig("http://127.0.0.1:1", "board-token"),
		},
		AllowMCPTools:  map[string][]string{mcptools.ServerName: {"run_tests"}},
		PermissionTool: MCPTool{Server: perm.ServerName, Tool: perm.ToolName},
	}, rec.emit)
	if err != nil {
		t.Fatalf("Run: %v\n%s", err, strings.Join(rec.lines(), "\n"))
	}
	if res.SessionID != "sess-c" || res.Result != "Done." || res.Model != "opus" || res.CostUSD != 0 || res.Stop != "success" {
		t.Errorf("result = %+v", res)
	}
	lines := strings.Join(rec.lines(), "\n")
	for _, want := range []string{
		"▶ Claude Code (ACP) session started",
		"effort high doesn't apply to the Claude Code (ACP)",
		"the turn limit doesn't apply to the Claude Code (ACP): the time limit does",
		"$ ls -la",
		"🔧 mcp__dash_board__run_tests",
		"🔧 Write /w/a.go",
		"⛔ Write: Not that.",
	} {
		if !strings.Contains(lines, want) {
			t.Errorf("log lacks %q:\n%s", want, lines)
		}
	}

	// Asked about by Claude Code's own tool names, though the requests
	// said only the call's id; run_tests is allowed without asking.
	close(asked)
	var tools []string
	for r := range asked {
		tools = append(tools, r.Tool)
	}
	if !slices.Equal(tools, []string{"Bash", "Write"}) {
		t.Errorf("asked about %v", tools)
	}

	ms := agentGot(t, log)
	if p := string(got(ms, "session/set_mode").Params); !strings.Contains(p, `"modeId":"acceptEdits"`) {
		t.Errorf("set_mode = %s", p)
	}
	if p := string(got(ms, "session/set_model").Params); !strings.Contains(p, `"modelId":"opus"`) {
		t.Errorf("set_model = %s", p)
	}
	for id, want := range map[string]string{"100": `"optionId":"allow"`, "101": `"optionId":"allow"`, "102": `"optionId":"reject"`} {
		if a := answerTo(ms, id); !strings.Contains(a, want) {
			t.Errorf("answer to %s = %s, want %s", id, a, want)
		}
	}
}

func TestClaudeACPRunSignedOut(t *testing.T) {
	a, log := fakeClaudeACP(t, "claude-acp-check", claudeSignedOut)
	a.CLI.Check(context.Background())
	_, err := a.Run(context.Background(), ExecRequest{Dir: t.TempDir(), Prompt: "x"}, func(model.RunEvent) {})
	if err == nil || !strings.Contains(err.Error(), "isn't signed in") || !strings.Contains(err.Error(), "`claude`") {
		t.Fatalf("err = %v", err)
	}
	if b, _ := os.ReadFile(log); strings.Contains(string(b), "session/prompt") {
		t.Error("a run went ahead signed out")
	}
}

// Work for another member runs on the runner's API key, without the
// owner's Claude login, in a Claude config folder of its own.
func TestClaudeACPShared(t *testing.T) {
	a, _ := fakeClaudeACP(t, "claude-acp-hello", claudeSignedIn)
	t.Setenv("ANTHROPIC_API_KEY", "sk-runner")
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "owner-token")
	t.Setenv("CLAUDE_CONFIG_DIR", "/home/owner/.claude")
	dir := t.TempDir()
	wrap := filepath.Join(dir, "wrap")
	testbin.Write(t, wrap, "#!/bin/sh\nenv > \""+dir+"/env\"\nexec \"$@\"\n")
	a.Sandbox = []string{wrap}
	shared := filepath.Join(dir, "shared")
	res, err := a.Run(context.Background(), ExecRequest{Dir: dir, Prompt: "x", Shared: shared}, func(model.RunEvent) {})
	if err != nil || res.Result != "Hi" {
		t.Fatalf("res = %+v, err = %v", res, err)
	}
	b, err := os.ReadFile(filepath.Join(dir, "env"))
	if err != nil {
		t.Fatal(err)
	}
	env := strings.Split(string(b), "\n")
	if slices.ContainsFunc(env, func(kv string) bool { return strings.HasPrefix(kv, "CLAUDE_CODE_OAUTH_TOKEN=") }) ||
		slices.Contains(env, "CLAUDE_CONFIG_DIR=/home/owner/.claude") {
		t.Errorf("the owner's login reached the run:\n%s", b)
	}
	if !slices.Contains(env, "CLAUDE_CONFIG_DIR="+shared) || !slices.Contains(env, "ANTHROPIC_API_KEY=sk-runner") {
		t.Errorf("env =\n%s", b)
	}

	// Without the key it stops.
	t.Setenv("ANTHROPIC_API_KEY", "")
	if _, err := a.Run(context.Background(), ExecRequest{Dir: dir, Prompt: "x", Shared: shared}, func(model.RunEvent) {}); err == nil ||
		!strings.Contains(err.Error(), "ANTHROPIC_API_KEY") {
		t.Errorf("err = %v", err)
	}
}

func TestClaudeSignIn(t *testing.T) {
	t.Setenv("ANTHROPIC_API_KEY", "")
	for _, c := range []struct {
		out  string
		err  error
		want bool
		warn bool
	}{
		{claudeSignedIn, nil, false, false},
		{`{"loggedIn":true,"authMethod":"api_key","apiKeySource":"apiKeyHelper"}`, nil, false, false},
		{claudeSignedOut, errors.New("exit status 1"), true, false},
		{"", errors.New("signal: killed"), true, true},
		{"garbled", nil, true, true},
	} {
		authStatus(t, c.out, c.err)
		out, warn := claudeSignIn(context.Background())
		if out != c.want || (warn != "") != c.warn {
			t.Errorf("%q %v: logged out %v, warning %q", c.out, c.err, out, warn)
		}
	}
}
