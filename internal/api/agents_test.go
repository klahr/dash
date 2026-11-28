package api

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/klahr/dash/internal/agent"
	"github.com/klahr/dash/internal/gitops"
	"github.com/klahr/dash/internal/model"
)

// A project picks the agent its tasks run on from the registered ones;
// the dashboard lists them with what each can do.
func TestProjectAgentSetting(t *testing.T) {
	parallel(t)

	s, _, p := boardServer(t)
	s.Git = gitops.New(nil)
	h := loggedIn(t, s.Routes())
	if w := do(t, h, "PATCH", "/api/projects/"+p.ID, `{"agent":" Claude "}`); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"agent":"claude"`) {
		t.Fatalf("set: %d %s", w.Code, w.Body)
	}
	if w := do(t, h, "PATCH", "/api/projects/"+p.ID, `{"agent":"nobody"}`); w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "claude") {
		t.Errorf("unknown agent: %d %s", w.Code, w.Body)
	}
	if w := do(t, h, "PATCH", "/api/projects/"+p.ID, `{"agent":""}`); w.Code != http.StatusOK || strings.Contains(w.Body.String(), `"agent"`) {
		t.Errorf("back to the default: %d %s", w.Code, w.Body)
	}

	w := do(t, h, "GET", "/api/agents", "")
	type info = struct {
		Name          string
		Title         string
		Features      []string
		Default       bool
		AlternativeTo string `json:"alternative_to"`
	}
	var list []info
	if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil || len(list) == 0 {
		t.Fatalf("agents: %v %s", err, w.Body)
	}
	if c := list[0]; c.Name != "claude" || c.Title != "Claude Code" || !c.Default || len(c.Features) != 5 {
		t.Errorf("claude: %+v", c)
	}
	find := func(name string) int { return slices.IndexFunc(list, func(a info) bool { return a.Name == name }) }
	// Codex: sessions and MCP, no permission prompts, tool rules or usage.
	if i := find("codex"); i < 0 || list[i].Title != "Codex" || list[i].Default || list[i].AlternativeTo != "" ||
		!slices.Equal(list[i].Features, []string{"resume", "mcp"}) {
		t.Errorf("codex: %+v", list)
	}
	// Claude Code over ACP: another way to run Claude Code, never its
	// stand-in, with no tool rules or usage.
	if i := find("claude-acp"); i < 0 || list[i].Title != "Claude Code (ACP)" || list[i].Default || list[i].AlternativeTo != "claude" ||
		slices.Contains(list[i].Features, "tool-rules") || slices.Contains(list[i].Features, "usage") {
		t.Errorf("claude-acp: %+v", list)
	}
	if w := do(t, h, "PATCH", "/api/projects/"+p.ID, `{"agent":"codex"}`); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"agent":"codex"`) {
		t.Errorf("pick codex: %d %s", w.Code, w.Body)
	}
}

// A project's fallback agents are known agents, in order, each once, and
// never its own agent: picking that agent drops it from the fallback.
func TestProjectAgentFallbackSetting(t *testing.T) {
	parallel(t)

	s, _, p := boardServer(t)
	s.Git = gitops.New(nil)
	h := loggedIn(t, s.Routes())
	if w := do(t, h, "PATCH", "/api/projects/"+p.ID, `{"agent_fallback":["Codex","claude","gemini","codex"]}`); w.Code != http.StatusOK ||
		!strings.Contains(w.Body.String(), `"agent_fallback":["codex","gemini"]`) {
		t.Fatalf("set: %d %s", w.Code, w.Body)
	}
	if w := do(t, h, "PATCH", "/api/projects/"+p.ID, `{"agent_fallback":["nobody"]}`); w.Code != http.StatusBadRequest {
		t.Errorf("unknown agent: %d %s", w.Code, w.Body)
	}
	// Codex becomes the agent: it leaves the fallback.
	if w := do(t, h, "PATCH", "/api/projects/"+p.ID, `{"agent":"codex"}`); w.Code != http.StatusOK ||
		!strings.Contains(w.Body.String(), `"agent_fallback":["gemini"]`) {
		t.Errorf("agent in the fallback: %d %s", w.Code, w.Body)
	}
	// Claude Code over ACP is never Claude Code's fallback: on a Claude
	// Code project it is dropped, and so when Claude Code becomes the agent.
	if w := do(t, h, "PATCH", "/api/projects/"+p.ID, `{"agent":"","agent_fallback":["claude-acp","codex"]}`); w.Code != http.StatusOK ||
		!strings.Contains(w.Body.String(), `"agent_fallback":["codex"]`) {
		t.Errorf("claude-acp for claude: %d %s", w.Code, w.Body)
	}
	if w := do(t, h, "PATCH", "/api/projects/"+p.ID, `{"agent":"codex","agent_fallback":["claude-acp"]}`); w.Code != http.StatusOK ||
		!strings.Contains(w.Body.String(), `"agent_fallback":["claude-acp"]`) {
		t.Errorf("claude-acp for codex: %d %s", w.Code, w.Body)
	}
	if w := do(t, h, "PATCH", "/api/projects/"+p.ID, `{"agent":""}`); w.Code != http.StatusOK || strings.Contains(w.Body.String(), `"agent_fallback"`) {
		t.Errorf("claude-acp left as claude's fallback: %d %s", w.Code, w.Body)
	}
	if w := do(t, h, "PATCH", "/api/projects/"+p.ID, `{"agent_fallback":[]}`); w.Code != http.StatusOK || strings.Contains(w.Body.String(), `"agent_fallback"`) {
		t.Errorf("none: %d %s", w.Code, w.Body)
	}
}

// A project's chat runs on its agent's chatter (ChatFor); the general chat
// and a project on the default agent on Chat. A runner's GET /api/agents
// says what it found of each CLI.
func TestProjectChatRunsOnItsAgent(t *testing.T) {
	s, _, p := boardServer(t)
	def, codex := &echoChat{}, &echoChat{}
	s.Chat = def
	s.ChatFor = func(p model.Project) agent.Chatter {
		if p.AgentName() == agent.CodexProvider {
			return codex
		}
		return nil
	}
	turn := func(msg map[string]any) {
		t.Helper()
		conn := chatSocket(t, s)
		if err := conn.WriteJSON(msg); err != nil {
			t.Fatal(err)
		}
		if k := kindsOf(readTurn(t, conn, 0)); k[len(k)-1] != "done" {
			t.Fatalf("turn: %v", k)
		}
	}
	project := map[string]any{"type": "send", "project": p.ID, "messages": []agent.ChatMessage{cmdMsg("q")}}
	turn(project)
	if def.calls.Load() != 1 || codex.calls.Load() != 0 {
		t.Fatalf("default agent: default %d, codex %d", def.calls.Load(), codex.calls.Load())
	}
	if _, err := raw(s).UpdateProject(p.ID, func(x *model.Project) error { x.Agent = agent.CodexProvider; return nil }); err != nil {
		t.Fatal(err)
	}
	// The next turn carries the conversation so far.
	project["messages"] = []agent.ChatMessage{cmdMsg("q"), {Role: "assistant", Content: "hi"}, cmdMsg("again")}
	turn(project)
	if def.calls.Load() != 1 || codex.calls.Load() != 1 {
		t.Errorf("codex project: default %d, codex %d", def.calls.Load(), codex.calls.Load())
	}
	turn(map[string]any{"type": "send", "messages": []agent.ChatMessage{cmdMsg("q")}})
	if def.calls.Load() != 2 || codex.calls.Load() != 1 {
		t.Errorf("general chat: default %d, codex %d", def.calls.Load(), codex.calls.Load())
	}

	s.Agents = func() []model.AgentStatus {
		return []model.AgentStatus{{Name: "codex", Installed: true, LoggedIn: false, CheckedAt: time.Now()}}
	}
	w := do(t, loggedIn(t, s.Routes()), "GET", "/api/agents", "")
	var list []agent.ProviderInfo
	if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(list, func(a agent.ProviderInfo) bool { return a.Name == "codex" })
	if i < 0 || list[i].Status == nil || !list[i].Status.Installed || list[i].Status.LoggedIn || list[0].Status != nil {
		t.Errorf("agents %s", w.Body)
	}
}
