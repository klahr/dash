package memlimit

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestUnifiedPath(t *testing.T) {
	b := "12:pids:/user.slice\n0::/user.slice/user-1000.slice/user@1000.service/app.slice/dash-runner.service\n"
	p, ok := unifiedPath([]byte(b))
	if !ok || p != "/user.slice/user-1000.slice/user@1000.service/app.slice/dash-runner.service" {
		t.Errorf("unifiedPath = %q, %v", p, ok)
	}
	if _, ok := unifiedPath([]byte("4:memory:/x\n")); ok {
		t.Error("a v1-only hierarchy has a unified path")
	}
}

func TestMemInfoTotal(t *testing.T) {
	b := "MemTotal:       65011712 kB\nMemFree:         1000 kB\n"
	if got := memInfoTotal([]byte(b)); got != 65011712<<10 {
		t.Errorf("memInfoTotal = %d", got)
	}
}

func TestReleaseAtLeast(t *testing.T) {
	for rel, want := range map[string]bool{
		"6.8.0-45-generic": true, "5.7.0": true, "5.15-rc1": true, "5.6.19": false, "4.19.0": false, "garbage": false,
	} {
		if got := releaseAtLeast(rel, 5, 7); got != want {
			t.Errorf("releaseAtLeast(%q) = %v", rel, got)
		}
	}
}

func TestSafeName(t *testing.T) {
	if got := safeName("ab/../c d_1-é"); got != "abcd_1-" {
		t.Errorf("safeName = %q", got)
	}
}

// prepare and newGroup on a directory standing in for the runner's
// delegated cgroup: the runner moves to its leaf, tasks get the limit, and
// a run's memory.events say whether it was OOM-killed.
func TestPrepareAndGroup(t *testing.T) {
	dir := t.TempDir()
	put := func(name, s string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	read := func(path string) string {
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	put("cgroup.controllers", "cpu io pids\n")
	if _, err := prepare(dir, 1<<30); err == nil || !strings.Contains(err.Error(), "Delegate=yes") {
		t.Fatalf("prepare without the memory controller: %v", err)
	}
	put("cgroup.controllers", "cpu io memory pids\n")
	put("cgroup.procs", "4242\n")
	m, err := prepare(dir, 3<<30)
	if err != nil {
		t.Fatal(err)
	}
	if got := read(filepath.Join(dir, "runner", "cgroup.procs")); got != "4242" {
		t.Errorf("the runner's leaf holds %q", got)
	}
	if got := read(filepath.Join(dir, "cgroup.subtree_control")); got != "+memory" {
		t.Errorf("subtree_control = %q", got)
	}
	if got := read(filepath.Join(m.tasks, "memory.max")); got != "3221225472" {
		t.Errorf("tasks' memory.max = %q", got)
	}
	g, err := m.newGroup("todo/abc 1")
	if err != nil {
		t.Fatal(err)
	}
	defer g.fd.Close()
	if !strings.HasPrefix(filepath.Base(g.dir), "run-todoabc1-") {
		t.Errorf("group dir %s", g.dir)
	}
	for file, want := range map[string]string{"memory.max": "3221225472", "memory.swap.max": "0", "memory.oom.group": "1"} {
		if got := read(filepath.Join(g.dir, file)); got != want {
			t.Errorf("%s = %q, want %q", file, got, want)
		}
	}
	cmd := exec.Command("true")
	g.contain(cmd)
	if cmd.SysProcAttr == nil || !cmd.SysProcAttr.UseCgroupFD || cmd.SysProcAttr.CgroupFD != int(g.fd.Fd()) {
		t.Errorf("contain: %+v", cmd.SysProcAttr)
	}
	G := &Group{limit: 3 << 30, g: g}
	if err := os.WriteFile(filepath.Join(g.dir, "memory.events"), []byte("oom 0\noom_kill 0\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if G.Err() != nil {
		t.Error("a run that wasn't OOM-killed has an error")
	}
	if err := os.WriteFile(filepath.Join(g.dir, "memory.events"), []byte("oom 1\noom_kill 1\noom_group_kill 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := G.Err(); err == nil || !strings.HasPrefix(err.Error(), "killed: out of memory, limit 3 GB") {
		t.Errorf("OOM-killed run's error = %v", err)
	}
}
