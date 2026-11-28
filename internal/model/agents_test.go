package model

import (
	"slices"
	"testing"
	"time"
)

func TestAgentLabels(t *testing.T) {
	now := time.Now()
	agents := []AgentStatus{
		{Name: "claude", Installed: true, LoggedIn: true, CheckedAt: now},
		{Name: "codex", Installed: true, LoggedIn: false, CheckedAt: now}, // logged out
		{Name: "gemini", Installed: false, CheckedAt: now},                // not installed
		{Name: "aider"}, // not checked yet: counts
		{Name: "Claude", Installed: true, LoggedIn: true, CheckedAt: now}, // once
		{Name: "", Installed: true, LoggedIn: true, CheckedAt: now},
	}
	if got := AgentLabels(agents, true); !slices.Equal(got, []string{"claude", "aider"}) {
		t.Errorf("AgentLabels = %v", got)
	}
	if got := AgentLabels(nil, true); len(got) != 0 {
		t.Errorf("reported none: %v", got)
	}
	// A runner that never said which agents it has runs Claude Code.
	if got := AgentLabels(nil, false); !slices.Equal(got, []string{"claude"}) {
		t.Errorf("not reported: %v", got)
	}
}

func TestProjectRunnerLabels(t *testing.T) {
	for _, c := range []struct {
		p    Project
		want []string
	}{
		{Project{}, nil}, // no labels: no runner, whatever its agent
		{Project{Agent: "codex"}, nil},
		{Project{RunsOn: []string{"any"}}, []string{"any", "claude"}},
		{Project{RunsOn: []string{"gpu"}, Agent: "codex"}, []string{"gpu", "codex"}},
		{Project{RunsOn: []string{"Claude", "gpu"}}, []string{"Claude", "gpu"}},
	} {
		if got := c.p.RunnerLabels(); !slices.Equal(got, c.want) {
			t.Errorf("%+v: %v, want %v", c.p, got, c.want)
		}
	}
	p := Project{RunsOn: []string{"gpu"}}
	_ = p.RunnerLabels()
	if !slices.Equal(p.RunsOn, []string{"gpu"}) {
		t.Errorf("RunnerLabels changed RunsOn: %v", p.RunsOn)
	}
	// Matching: a runner without the agent's label doesn't work on it.
	have := []string{"macOS", "ARM64", "gpu"}
	if LabelsMatch(have, Project{RunsOn: []string{"gpu"}}.RunnerLabels()) {
		t.Error("matched without the claude label")
	}
	if !LabelsMatch(append(have, "claude"), Project{RunsOn: []string{"gpu"}}.RunnerLabels()) {
		t.Error("didn't match with it")
	}
	if got := MissingLabels(have, Project{RunsOn: []string{"any"}, Agent: "codex"}.RunnerLabels()); !slices.Equal(got, []string{"codex"}) {
		t.Errorf("missing %v", got)
	}
}

func TestCleanAgent(t *testing.T) {
	for in, want := range map[string]string{"": "", " Claude ": "claude", "codex-2": "codex-2"} {
		if got, ok := CleanAgent(in); !ok || got != want {
			t.Errorf("CleanAgent(%q) = %q %v", in, got, ok)
		}
	}
	for _, in := range []string{"no spaces", "a/b", "x123456789012345678901234567890123"} {
		if _, ok := CleanAgent(in); ok {
			t.Errorf("CleanAgent(%q) took it", in)
		}
	}
}

func TestSignInState(t *testing.T) {
	now := time.Now()
	for _, x := range []struct {
		a    AgentStatus
		want string
	}{
		{AgentStatus{Installed: true, LoggedIn: true}, ""},                       // not checked yet
		{AgentStatus{CheckedAt: now}, ""},                                        // not installed
		{AgentStatus{CheckedAt: now, Installed: true, LoggedIn: true}, SignedIn}, // an older runner
		{AgentStatus{CheckedAt: now, Installed: true}, SignedOut},                // an older runner
		{AgentStatus{CheckedAt: now, Installed: true, LoggedIn: true, SignIn: SignInUnknown}, SignInUnknown},
		{AgentStatus{CheckedAt: now, Installed: true, SignIn: SignedOut}, SignedOut},
	} {
		if got := x.a.SignInState(); got != x.want {
			t.Errorf("%+v: %q, want %q", x.a, got, x.want)
		}
	}
}

func TestAgentOrder(t *testing.T) {
	p := Project{}
	if got := p.AgentOrder(); !slices.Equal(got, []string{"claude"}) {
		t.Errorf("no fallback: %v", got)
	}
	if got := p.ScanAgentOrder(); !slices.Equal(got, []string{"claude"}) {
		t.Errorf("scans without a fallback: %v", got)
	}
	p = Project{Agent: "codex", AgentFallback: []string{"claude", "codex", "gemini", "claude"}}
	if got := p.AgentOrder(); !slices.Equal(got, []string{"codex", "claude", "gemini"}) {
		t.Errorf("order: %v", got)
	}
	if got := p.ScanAgentOrder(); !slices.Equal(got, []string{"claude", "codex", "gemini"}) {
		t.Errorf("scan order: %v", got)
	}
	q := p.OnAgent("gemini")
	if q.AgentName() != "gemini" || q.AgentFallback != nil || len(p.AgentFallback) != 4 {
		t.Errorf("OnAgent: %+v (p %+v)", q, p)
	}
	if !slices.Equal(q.RunnerLabels(), nil) {
		t.Errorf("no RunsOn: labels %v", q.RunnerLabels())
	}
}

func TestCleanAgentFallback(t *testing.T) {
	got, ok := CleanAgentFallback("", []string{" Codex ", "claude", "", "codex", "gemini"})
	if !ok || !slices.Equal(got, []string{"codex", "gemini"}) {
		t.Errorf("clean: %v %v", got, ok)
	}
	if got, ok := CleanAgentFallback("codex", []string{"codex"}); !ok || got != nil {
		t.Errorf("its own agent: %v %v", got, ok)
	}
	if _, ok := CleanAgentFallback("", []string{"bad name"}); ok {
		t.Error("took a bad name")
	}
	many := []string{"a", "b", "c", "d", "e", "f", "g", "h", "i"}
	if _, ok := CleanAgentFallback("", many); ok {
		t.Error("took too many")
	}
}

func TestRunWithDropsAnotherAgentsSession(t *testing.T) {
	td := Todo{SessionID: "s1"}
	td.RunWith("claude") // its first: the session stays
	if td.Agent != "claude" || td.SessionID != "s1" {
		t.Fatalf("first agent: %+v", td)
	}
	td.RunWith("claude")
	if td.SessionID != "s1" {
		t.Fatalf("same agent dropped the session: %+v", td)
	}
	td.RunWith("codex")
	if td.Agent != "codex" || td.SessionID != "" {
		t.Fatalf("another agent kept the session: %+v", td)
	}
	td.RunWith("")
	if td.Agent != "codex" {
		t.Fatalf("no agent changed it: %+v", td)
	}
}

func TestAgentStatusHasAll(t *testing.T) {
	a := AgentStatus{Features: []string{FeatureResume, FeatureToolRules}}
	if !a.HasAll(nil) || !a.HasAll(ScanNeeds) || a.HasAll([]string{FeatureUsage}) {
		t.Error("HasAll")
	}
}
