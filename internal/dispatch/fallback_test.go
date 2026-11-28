package dispatch

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/klahr/dash/internal/model"
	"github.com/klahr/dash/internal/tunnel"
)

// withStatuses is r reporting agents as given.
func withStatuses(r tunnel.Runner, agents ...model.AgentStatus) tunnel.Runner {
	r.Reported = &tunnel.Reported{Parallel: 1, Agents: agents}
	return r
}

// ready is agent name, installed and signed in, with features.
func ready(name string, features ...string) model.AgentStatus {
	return model.AgentStatus{Name: name, Installed: true, LoggedIn: true, CheckedAt: time.Now(), Features: features}
}

// signedOut is agent name, installed but signed out, with features.
func signedOut(name string, features ...string) model.AgentStatus {
	a := ready(name, features...)
	a.LoggedIn, a.SignIn = false, model.SignedOut
	return a
}

// A project with a fallback order sends a task to the first agent in it
// that some runner has ready, and records on the task which one it ran
// with. Without the fallback the task waits for the project's agent.
func TestDispatchFallsBackToTheNextReadyAgent(t *testing.T) {
	t.Parallel()

	fx := newFixture(t)
	fx.fleet.set(withStatuses(runnerOf("claude-box", fx.orgA, true), signedOut("claude", model.FeatureToolRules)))
	fx.fleet.set(withStatuses(runnerOf("codex-box", fx.orgA, true), ready("codex", model.FeatureResume)))
	p := fx.project(t, fx.orgA, "claude-box", "codex-box")

	// No fallback: as before, the task waits for a runner with Claude Code.
	_, _, err := fx.d.Dispatch(context.Background(), p, fx.todo(t, p, nil))
	var w *WaitError
	if !errors.As(err, &w) {
		t.Fatalf("without a fallback: err = %v, want a wait", err)
	}

	// Claude Code, then Codex: Codex runs it.
	p.AgentFallback = []string{"codex"}
	td := fx.todo(t, p, nil)
	rid, _, err := fx.d.Dispatch(context.Background(), p, td)
	if err != nil || rid != "codex-box" {
		t.Fatalf("with a fallback: went to %q (%v), want codex-box", rid, err)
	}
	if got := fx.get(t, td.ID).Agent; got != "codex" {
		t.Errorf("the task's agent = %q, want codex", got)
	}
	fx.fleet.mu.Lock()
	sent := fx.fleet.tasks[len(fx.fleet.tasks)-1]
	link := fx.fleet.links[len(fx.fleet.links)-1]
	fx.fleet.mu.Unlock()
	if sent.Agent != "codex" {
		t.Errorf("the task sent doesn't name its agent: %+v", sent)
	}
	if link.Agent != "" {
		t.Errorf("the link carries the fallback agent %q, want the project's own", link.Agent)
	}

	// Claude Code is ready again: the next task goes to it.
	fx.fleet.set(withStatuses(runnerOf("claude-box", fx.orgA, true), ready("claude", model.FeatureToolRules)))
	td = fx.todo(t, p, nil)
	if rid, _, err := fx.d.Dispatch(context.Background(), p, td); err != nil || rid != "claude-box" {
		t.Fatalf("claude ready: went to %q (%v), want claude-box", rid, err)
	}
	if got := fx.get(t, td.ID).Agent; got != "claude" {
		t.Errorf("the task's agent = %q, want claude", got)
	}
}

// A busy runner with the project's agent ready doesn't make the task fall
// back: the agent is ready, so the task waits for that runner.
func TestDispatchDoesntFallBackWhileTheAgentIsBusy(t *testing.T) {
	t.Parallel()

	fx := newFixture(t)
	busy := withStatuses(runnerOf("claude-box", fx.orgA, true), ready("claude"))
	busy.Parallel = 1
	fx.fleet.set(busy)
	fx.fleet.set(withStatuses(runnerOf("codex-box", fx.orgA, true), ready("codex")))
	p := fx.project(t, fx.orgA, "claude-box", "codex-box")
	p.AgentFallback = []string{"codex"}

	if rid, _, err := fx.d.Dispatch(context.Background(), p, fx.todo(t, p, nil)); err != nil || rid != "claude-box" {
		t.Fatalf("first task went to %q (%v), want claude-box", rid, err)
	}
	_, _, err := fx.d.Dispatch(context.Background(), p, fx.todo(t, p, nil))
	var w *WaitError
	if !errors.As(err, &w) || !strings.Contains(w.Reason, "claude-box") {
		t.Fatalf("second task: err = %v, want it to wait for claude-box", err)
	}
}

// When no agent in the order is ready, the task waits for the project's
// own agent, saying why as it would without a fallback.
func TestDispatchWaitsWhenNoAgentInTheOrderIsReady(t *testing.T) {
	t.Parallel()

	fx := newFixture(t)
	fx.fleet.set(withStatuses(runnerOf("claude-box", fx.orgA, false), ready("claude")))
	fx.fleet.set(withStatuses(runnerOf("codex-box", fx.orgA, true), signedOut("codex")))
	p := fx.project(t, fx.orgA, "claude-box", "codex-box")
	p.AgentFallback = []string{"codex"}

	td := fx.todo(t, p, nil)
	_, _, err := fx.d.Dispatch(context.Background(), p, td)
	var w *WaitError
	if !errors.As(err, &w) || !strings.Contains(w.Reason, "claude-box is offline") {
		t.Fatalf("err = %v, want a wait for claude-box", err)
	}
	if got := fx.get(t, td.ID).Agent; got != "" {
		t.Errorf("a waiting task has agent %q", got)
	}
}

// A scan needs tool rules: it doesn't fall back to an agent without them,
// and waits instead; it does to one that reports them.
func TestScanFallsBackOnlyToAnAgentWithToolRules(t *testing.T) {
	t.Parallel()

	fx := newFixture(t)
	fx.fleet.set(withStatuses(runnerOf("claude-box", fx.orgA, true), signedOut("claude", model.FeatureToolRules)))
	fx.fleet.set(withStatuses(runnerOf("codex-box", fx.orgA, true), ready("codex", model.FeatureResume, model.FeatureMCP)))
	p := fx.project(t, fx.orgA, "claude-box", "codex-box")
	p.AgentFallback = []string{"codex"}

	r, agent, why, linked := fx.d.scanRunnerAgent(p, []int64{1}, "")
	if r != nil || !linked || why != NoScanAgent {
		t.Fatalf("scan went to %v with %q (%q, linked %v), want a wait for an agent with tool rules", r, agent, why, linked)
	}

	// An agent that has tool rules takes it.
	fx.fleet.set(withStatuses(runnerOf("acp-box", fx.orgA, true), ready("ruled", model.FeatureToolRules)))
	fx.fleet.label(p.RunsOn[0], "acp-box")
	p.AgentFallback = []string{"codex", "ruled"}
	r, agent, why, _ = fx.d.scanRunnerAgent(p, []int64{1}, "")
	if r == nil || r.ID != "acp-box" || agent != "ruled" {
		t.Fatalf("scan went to %v with %q (%q), want acp-box with ruled", r, agent, why)
	}

	// Claude Code ready: the scan runs on it, naming no agent.
	fx.fleet.set(withStatuses(runnerOf("claude-box", fx.orgA, true), ready("claude", model.FeatureToolRules)))
	r, agent, _, _ = fx.d.scanRunnerAgent(p, []int64{1}, "")
	if r == nil || r.ID != "claude-box" || agent != "" {
		t.Fatalf("scan went to %v with %q, want claude-box", r, agent)
	}
}

// Without a fallback order a scan picks its runner as it always did:
// a project on Codex alone still scans on Claude Code's runners.
func TestScanWithoutFallbackIsUnchanged(t *testing.T) {
	t.Parallel()

	fx := newFixture(t)
	fx.fleet.set(withStatuses(runnerOf("codex-box", fx.orgA, true), ready("codex")))
	p := fx.project(t, fx.orgA, "codex-box")
	p.Agent = "codex"
	if r, why, linked := fx.d.scanRunner(p, []int64{1}, ""); r != nil || linked || why == NoScanAgent {
		t.Fatalf("scan: runner %v, why %q, linked %v; want no runner linked, as before", r, why, linked)
	}
}
