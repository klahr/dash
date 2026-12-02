package memlimit

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/klahr/dash/internal/localrun"
)

// cgroupFS is where the cgroup v2 hierarchy is mounted.
const cgroupFS = "/sys/fs/cgroup"

// manager is the runner's delegated cgroup, set up for task cgroups.
type manager struct {
	tasks string // the cgroup task runs go under
	limit uint64
}

type group struct {
	dir string
	fd  *os.File
}

func setup(spec Spec) (*manager, error) {
	if !kernelAtLeast(5, 7) {
		return nil, errors.New("needs Linux 5.7 or later")
	}
	total := memTotal()
	limit := spec.Of(total)
	if limit == 0 {
		return nil, errors.New("the computer's RAM is unknown: give -task-memory as a size, e.g. 48G")
	}
	b, err := os.ReadFile("/proc/self/cgroup")
	if err != nil {
		return nil, err
	}
	path, ok := unifiedPath(b)
	if !ok {
		return nil, errors.New("no cgroup v2 (unified hierarchy)")
	}
	dir := filepath.Join(cgroupFS, path)
	if filepath.Base(dir) == "runner" { // moved there before (a restart in place)
		dir = filepath.Dir(dir)
	}
	if !strings.HasSuffix(filepath.Base(dir), ".service") {
		return nil, fmt.Errorf("not started as a systemd service (cgroup %s): use `dash runner install`", path)
	}
	return prepare(dir, limit)
}

// prepare sets up dir, the runner's delegated cgroup: the runner's
// processes go to the leaf dir/runner, task runs under dir/tasks, capped at
// limit together.
func prepare(dir string, limit uint64) (*manager, error) {
	ctl, err := os.ReadFile(filepath.Join(dir, "cgroup.controllers"))
	if err != nil {
		return nil, err
	}
	if !strings.Contains(" "+strings.TrimSpace(string(ctl))+" ", " memory ") {
		return nil, fmt.Errorf("the memory controller isn't delegated to %s: run `dash runner install` again (it adds Delegate=yes)", dir)
	}
	leaf := filepath.Join(dir, "runner")
	if err := os.Mkdir(leaf, 0o755); err != nil && !errors.Is(err, fs.ErrExist) {
		return nil, fmt.Errorf("can't make cgroups in %s (run `dash runner install` again, it adds Delegate=yes): %w", dir, err)
	}
	// A cgroup with controllers on for its children holds no processes
	// itself: the runner's move to the leaf first.
	procs, err := os.ReadFile(filepath.Join(dir, "cgroup.procs"))
	if err != nil {
		return nil, err
	}
	for _, pid := range strings.Fields(string(procs)) {
		if err := write(filepath.Join(leaf, "cgroup.procs"), pid); err != nil && !errors.Is(err, syscall.ESRCH) {
			return nil, fmt.Errorf("move the runner to %s: %w", leaf, err)
		}
	}
	if err := write(filepath.Join(dir, "cgroup.subtree_control"), "+memory"); err != nil {
		return nil, fmt.Errorf("turn on the memory controller in %s: %w", dir, err)
	}
	tasks := filepath.Join(dir, "tasks")
	if err := os.Mkdir(tasks, 0o755); err != nil && !errors.Is(err, fs.ErrExist) {
		return nil, err
	}
	if err := write(filepath.Join(tasks, "cgroup.subtree_control"), "+memory"); err != nil {
		return nil, fmt.Errorf("turn on the memory controller in %s: %w", tasks, err)
	}
	if err := write(filepath.Join(tasks, "memory.max"), strconv.FormatUint(limit, 10)); err != nil {
		return nil, err
	}
	// Left by a runner that stopped while tasks ran: nothing of them may
	// still run, and their cgroups go.
	if ents, err := os.ReadDir(tasks); err == nil {
		for _, e := range ents {
			if e.IsDir() {
				(&group{dir: filepath.Join(tasks, e.Name())}).remove(0)
			}
		}
	}
	return &manager{tasks: tasks, limit: limit}, nil
}

func (m *manager) newGroup(name string) (*group, error) {
	dir, err := os.MkdirTemp(m.tasks, "run-"+safeName(name)+"-")
	if err != nil {
		return nil, err
	}
	g := &group{dir: dir}
	if err := write(filepath.Join(dir, "memory.max"), strconv.FormatUint(m.limit, 10)); err != nil {
		g.remove(0)
		return nil, err
	}
	// Without swap the limit is the limit; this file is missing when the
	// kernel doesn't account swap, and then there is nothing to turn off.
	if err := write(filepath.Join(dir, "memory.swap.max"), "0"); err != nil && !errors.Is(err, fs.ErrNotExist) {
		g.remove(0)
		return nil, err
	}
	// On OOM the whole run goes, not just its largest process (a test
	// binary), which the agent might start again and again.
	_ = write(filepath.Join(dir, "memory.oom.group"), "1")
	if g.fd, err = os.Open(dir); err != nil {
		g.remove(0)
		return nil, err
	}
	return g, nil
}

func (g *group) contain(cmd *exec.Cmd) {
	if g.fd == nil {
		return
	}
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.UseCgroupFD = true
	cmd.SysProcAttr.CgroupFD = int(g.fd.Fd())
}

func (g *group) oomKilled() bool {
	b, err := os.ReadFile(filepath.Join(g.dir, "memory.events"))
	return err == nil && oomCount(b) > 0
}

func (g *group) close() {
	if g.fd != nil {
		_ = g.fd.Close()
	}
	go g.remove(localrun.ReapGrace + time.Second)
}

// remove removes the cgroup once it is empty: after grace, what is left in
// it is killed.
func (g *group) remove(grace time.Duration) {
	deadline := time.Now().Add(grace)
	killed := false
	for range 200 {
		if err := os.Remove(g.dir); err == nil || errors.Is(err, fs.ErrNotExist) {
			return
		}
		if !killed && !time.Now().Before(deadline) {
			g.kill()
			killed = true
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// kill kills every process in the cgroup: with cgroup.kill (Linux 5.14),
// else one by one.
func (g *group) kill() {
	if write(filepath.Join(g.dir, "cgroup.kill"), "1") == nil {
		return
	}
	b, _ := os.ReadFile(filepath.Join(g.dir, "cgroup.procs"))
	for _, f := range strings.Fields(string(b)) {
		if pid, err := strconv.Atoi(f); err == nil && pid > 0 {
			_ = syscall.Kill(pid, syscall.SIGKILL)
		}
	}
}

func write(path, s string) error {
	return os.WriteFile(path, []byte(s), 0o644)
}

// unifiedPath is this process's cgroup v2 path in /proc/self/cgroup's text
// b: the "0::/path" line.
func unifiedPath(b []byte) (string, bool) {
	for _, l := range strings.Split(string(b), "\n") {
		if p, ok := strings.CutPrefix(strings.TrimSpace(l), "0::"); ok && strings.HasPrefix(p, "/") {
			return p, true
		}
	}
	return "", false
}

// safeName is name as part of a cgroup's name: letters, digits, - and _.
func safeName(name string) string {
	var b strings.Builder
	for _, r := range name {
		if r < 128 && (r == '-' || r == '_' || r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z') {
			b.WriteRune(r)
		}
		if b.Len() >= 40 {
			break
		}
	}
	return b.String()
}

// memTotal is the RAM in bytes (0: unknown).
func memTotal() uint64 {
	b, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return 0
	}
	return memInfoTotal(b)
}

// memInfoTotal is MemTotal in /proc/meminfo's text b, in bytes.
func memInfoTotal(b []byte) uint64 {
	for _, l := range strings.Split(string(b), "\n") {
		if v, ok := strings.CutPrefix(l, "MemTotal:"); ok {
			f := strings.Fields(v)
			if len(f) == 0 {
				return 0
			}
			kb, _ := strconv.ParseUint(f[0], 10, 64)
			return kb << 10
		}
	}
	return 0
}

// kernelAtLeast says whether the kernel is major.minor or later: starting
// a process in a cgroup (clone3 with CLONE_INTO_CGROUP) needs 5.7.
func kernelAtLeast(major, minor int) bool {
	var u syscall.Utsname
	if syscall.Uname(&u) != nil {
		return false
	}
	var rel strings.Builder
	for _, c := range u.Release {
		if c == 0 {
			break
		}
		rel.WriteByte(byte(c))
	}
	return releaseAtLeast(rel.String(), major, minor)
}

// releaseAtLeast says whether the kernel release rel ("6.8.0-45-generic")
// is major.minor or later.
func releaseAtLeast(rel string, major, minor int) bool {
	parts := strings.SplitN(rel, ".", 3)
	if len(parts) < 2 {
		return false
	}
	ma, err1 := strconv.Atoi(parts[0])
	digits := parts[1]
	if i := strings.IndexFunc(digits, func(r rune) bool { return r < '0' || r > '9' }); i >= 0 {
		digits = digits[:i]
	}
	mi, err2 := strconv.Atoi(digits)
	if err1 != nil || err2 != nil {
		return false
	}
	return ma > major || ma == major && mi >= minor
}
