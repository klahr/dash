package main

import (
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// A runner on macOS with -claude-sandbox deploy/sandbox/claude-seatbelt
// runs a task under sandbox-exec: the (fake) claude writes in the worktree
// (not outside it) and reaches the runner's board tools over the network,
// and Dash commits its change for review outside the sandbox.
func TestSeatbeltSandboxRunsATask(t *testing.T) {
	endToEnd(t)
	if _, err := os.Stat("/usr/bin/sandbox-exec"); err != nil {
		t.Skip("needs /usr/bin/sandbox-exec")
	}
	script, err := filepath.Abs(filepath.Join("..", "..", "deploy", "sandbox", "claude-seatbelt"))
	if err != nil {
		t.Fatal(err)
	}
	// A login of its own in the environment (the script then leaves the
	// keychain alone), and a Claude config folder in the test's.
	sandbox := "env CLAUDE_CODE_OAUTH_TOKEN=test DASH_SANDBOX_CLAUDE=" + t.TempDir() + " " + script
	// The script is a new file in each checkout, which macOS checks on its
	// first launch, as it does the binaries buildDash warms up. Pay for that
	// here too, not in the wait for the task.
	_, fake := buildDash(t)
	warm := append(strings.Fields(sandbox), fake, "--version")
	if err := warmUp("/usr/bin/env", append([]string{"DASH_WORKTREE=" + t.TempDir()}, warm...)...); err != nil {
		t.Fatalf("the sandbox script before any task: %v", err)
	}
	h := startRunnerHub(t, "-claude-sandbox", sandbox)
	api, runner, p := h.api, h.runner, h.project

	var td struct{ ID string }
	api.must("POST", "/api/projects/"+p.ID+"/todos", map[string]any{"title": "done file", "prompt": "add a done file", "enqueue": true}, http.StatusCreated, &td)
	// Registered after the runner's own cleanup, so it runs before the
	// runner stops: a task that hangs still shows what it waits for.
	t.Cleanup(func() {
		if t.Failed() {
			_, log := api.try("GET", "/api/todos/"+td.ID+"/log", nil)
			t.Logf("the task's log:\n%s\nthe runner's processes (a program stuck at exec has used no CPU time):\n%s", log, processTree(runner.cmd.Process.Pid))
		}
	})
	var task struct{ Status, Error string }
	waitFor(t, runner, "the task to reach review", func() bool {
		api.must("GET", "/api/todos/"+td.ID, nil, http.StatusOK, &task)
		return task.Status == "review" || task.Status == "failed"
	})
	if _, log := api.try("GET", "/api/todos/"+td.ID+"/log", nil); task.Status != "review" {
		t.Fatalf("task: %+v\n%s\nrunner: %s", task, log, runner)
	}
	if _, diff := api.try("GET", "/api/todos/"+td.ID+"/diff", nil); !strings.Contains(diff, "done-by-runner.txt") {
		t.Errorf("task's diff: %s", diff)
	}
	if !api.hasIssue(p.ID, "Issue reported by the task on the runner") {
		t.Error("the sandboxed task's report_issue didn't reach the board")
	}
	// The fake claude logs its calls to a file outside the worktree: the
	// sandbox kept it from writing there.
	if log, _ := os.ReadFile(h.calls); strings.Contains(string(log), "task ") {
		t.Errorf("the sandboxed claude wrote outside the worktree: %s", log)
	}
	if !strings.Contains(runner.String(), "Claude runs tasks and scans in a sandbox") {
		t.Errorf("the runner doesn't say it sandboxes Claude:\n%s", runner)
	}
}

// processTree lists process root and those it started, indented by depth,
// with their state, age and CPU time. Commands are cut short: an agent's
// holds its whole MCP config.
func processTree(root int) string {
	out, err := exec.Command("ps", "-A", "-o", "pid=,ppid=,stat=,etime=,time=,command=").Output()
	if err != nil {
		return "ps: " + err.Error()
	}
	lines := map[int]string{}
	children := map[int][]int{}
	for _, l := range strings.Split(string(out), "\n") {
		f := strings.Fields(l)
		if len(f) < 6 {
			continue
		}
		pid, _ := strconv.Atoi(f[0])
		ppid, _ := strconv.Atoi(f[1])
		command := []rune(strings.Join(f[5:], " "))
		lines[pid] = fmt.Sprintf("%d %s age %s cpu %s %s", pid, f[2], f[3], f[4], string(command[:min(len(command), 240)]))
		children[ppid] = append(children[ppid], pid)
	}
	var b strings.Builder
	var add func(pid, depth int)
	add = func(pid, depth int) {
		fmt.Fprintf(&b, "%s%s\n", strings.Repeat("  ", depth), lines[pid])
		for _, c := range children[pid] {
			add(c, depth+1)
		}
	}
	add(root, 0)
	return b.String()
}
