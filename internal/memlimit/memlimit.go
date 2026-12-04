// Package memlimit caps how much memory a task's processes may use, so a
// task that runs away (a test binary growing to the whole RAM) is killed on
// its own instead of the kernel's OOM killer taking down the runner and every
// other task on it.
//
// On Linux, a runner started as a systemd service with Delegate=yes (as
// `dash runner install` writes it) owns its cgroup: Setup moves the runner
// into a leaf of it ("runner") and makes "tasks" beside it, capped at the
// limit; each task run (New) gets a cgroup of its own under "tasks", capped
// at the limit too, without swap, and killed as a whole on OOM. Elsewhere
// (macOS, Windows, no systemd, an old unit without Delegate=yes) processes
// run as before, without a limit.
package memlimit

import (
	"errors"
	"fmt"
	"log/slog"
	"os/exec"
	"strconv"
	"strings"
	"sync/atomic"
)

// Env is the variable that sets a runner's -task-memory.
const Env = "DASH_TASK_MEMORY"

// Default is the limit when none is set: of the computer's RAM.
const Default = "75%"

// Spec is a memory limit as set: a share of the RAM or a size. The zero
// value is no limit.
type Spec struct {
	Percent float64 // of the total RAM, in (0, 100]
	Bytes   uint64
}

// Off says the spec sets no limit.
func (s Spec) Off() bool { return s.Percent == 0 && s.Bytes == 0 }

// Of is the limit in bytes on a computer with total bytes of RAM (0: off,
// or a share of an unknown total).
func (s Spec) Of(total uint64) uint64 {
	if s.Bytes > 0 {
		return s.Bytes
	}
	return uint64(float64(total) * s.Percent / 100)
}

func (s Spec) String() string {
	switch {
	case s.Bytes > 0:
		return FormatBytes(s.Bytes)
	case s.Percent > 0:
		return strconv.FormatFloat(s.Percent, 'f', -1, 64) + "% of RAM"
	}
	return "off"
}

// Parse reads a limit: a share of the RAM ("75%"), a size with a unit
// ("48G", "48GB", "48GiB", "512M"; K, M, G and T are powers of 1024), or
// "off" (also "none", "0") for no limit. "" is Default.
func Parse(s string) (Spec, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		s = Default
	}
	switch strings.ToLower(s) {
	case "off", "none", "0", "no", "false":
		return Spec{}, nil
	}
	if p, ok := strings.CutSuffix(s, "%"); ok {
		f, err := strconv.ParseFloat(strings.TrimSpace(p), 64)
		if err != nil || f <= 0 || f > 100 {
			return Spec{}, fmt.Errorf("task memory %q: a share of the RAM is from 1%% to 100%%", s)
		}
		return Spec{Percent: f}, nil
	}
	num := strings.TrimRight(s, "bBiI \t")
	if num == "" {
		return Spec{}, fmt.Errorf("task memory %q: give a share (75%%), a size (48G) or off", s)
	}
	shift := 0
	switch unit := num[len(num)-1]; unit {
	case 'k', 'K':
		shift = 10
	case 'm', 'M':
		shift = 20
	case 'g', 'G':
		shift = 30
	case 't', 'T':
		shift = 40
	default:
		return Spec{}, fmt.Errorf("task memory %q: give a size with its unit (M, G or T), a share (75%%) or off", s)
	}
	f, err := strconv.ParseFloat(strings.TrimSpace(num[:len(num)-1]), 64)
	if err != nil || f <= 0 {
		return Spec{}, fmt.Errorf("task memory %q: give a share (75%%), a size (48G) or off", s)
	}
	b := uint64(f * float64(uint64(1)<<shift))
	if b < minBytes {
		return Spec{}, fmt.Errorf("task memory %q: at least %s", s, FormatBytes(minBytes))
	}
	return Spec{Bytes: b}, nil
}

// minBytes is the least limit Parse takes: less can't run an agent.
const minBytes = 256 << 20

// FormatBytes is b as people read a memory size: "46.5 GB" (GB being
// 1024³ bytes, as RAM is sold and `free -g` counts), or MB under one GB.
func FormatBytes(b uint64) string {
	if b < 1<<30 {
		return fmt.Sprintf("%d MB", b>>20)
	}
	s := strconv.FormatFloat(float64(b)/(1<<30), 'f', 1, 64)
	return strings.TrimSuffix(s, ".0") + " GB"
}

// Reason is why a run whose processes the kernel killed for using more
// than limit bytes failed, as the task shows it.
func Reason(limit uint64) string {
	return "killed: out of memory, limit " + FormatBytes(limit) +
		" (the runner's -task-memory; see docs/several-computers.md#task-memory)"
}

// ErrOff is Setup's error when the spec sets no limit.
var ErrOff = errors.New("task memory limit is off (-task-memory off)")

// cur is the manager Setup made; nil: off.
var cur atomic.Pointer[manager]

// Setup turns the limit on for the tasks this process runs from now on:
// spec of the computer's RAM. It is called once, at a runner's start; it
// logs whether the limit is on, and why not. It returns the limit in bytes,
// or an error saying why it is off (ErrOff when spec is off).
func Setup(spec Spec) (uint64, error) {
	if spec.Off() {
		slog.Info("tasks run without a memory limit", "reason", ErrOff.Error())
		return 0, ErrOff
	}
	m, err := setup(spec)
	if err != nil {
		slog.Warn("tasks run without a memory limit: a task using too much memory can stop the runner", "reason", err.Error())
		return 0, err
	}
	cur.Store(m)
	slog.Info("each task runs in its own cgroup with a memory limit", "limit", FormatBytes(m.limit), "cgroup", m.tasks)
	return m.limit, nil
}

// Group is the cgroup of one task run, or nil when the limit is off: its
// methods do nothing on nil.
type Group struct {
	limit uint64
	g     *group // nil in a group FakeOOM made
	oom   bool   // FakeOOM made it: it says the kernel killed its processes
}

// fake is the limit of the groups New makes while FakeOOM is on.
var fake atomic.Pointer[uint64]

// FakeOOM makes New return, until restore is called, groups that put no
// process in a cgroup and say the kernel killed their processes for using
// more than limit bytes. It is for tests of what callers do on an OOM kill;
// such a test must not run in parallel with others that start processes.
func FakeOOM(limit uint64) (restore func()) {
	fake.Store(&limit)
	return func() { fake.Store(nil) }
}

// New is a cgroup for a run of name (a task's id, say), or nil when the
// limit is off or the cgroup couldn't be made (logged). Put the run's
// commands in it with Contain, see whether the kernel killed them with
// OOMKilled, and Close it after.
func New(name string) *Group {
	if l := fake.Load(); l != nil {
		return &Group{limit: *l, oom: true}
	}
	m := cur.Load()
	if m == nil {
		return nil
	}
	g, err := m.newGroup(name)
	if err != nil {
		slog.Warn("running without a memory limit", "run", name, "err", err)
		return nil
	}
	return &Group{limit: m.limit, g: g}
}

// Contain makes cmd start in the group. Call it before cmd.Start, after
// whatever else sets cmd.SysProcAttr (localrun.Group).
func (g *Group) Contain(cmd *exec.Cmd) {
	if g != nil && g.g != nil {
		g.g.contain(cmd)
	}
}

// Limit is the group's limit in bytes (0 for nil).
func (g *Group) Limit() uint64 {
	if g == nil {
		return 0
	}
	return g.limit
}

// OOMKilled says whether the kernel killed processes of the group for
// using more memory than allowed.
func (g *Group) OOMKilled() bool {
	return g != nil && (g.oom || g.g != nil && g.g.oomKilled())
}

// Err is Reason when the group was OOM-killed, else nil. The error is
// ErrOOM (errors.Is).
func (g *Group) Err() error {
	if !g.OOMKilled() {
		return nil
	}
	return oomError(g.limit)
}

// ErrOOM is what Err's error is: the kernel killed the run for using more
// memory than the limit.
var ErrOOM = errors.New("killed: out of memory")

// oomError is Reason for its limit, and ErrOOM.
type oomError uint64

func (e oomError) Error() string        { return Reason(uint64(e)) }
func (e oomError) Is(target error) bool { return target == ErrOOM }

// Close removes the group, once what its commands left running has ended:
// it waits a little for that (localrun.Reap), then kills what is left. It
// returns at once.
func (g *Group) Close() {
	if g != nil && g.g != nil {
		g.g.close()
	}
}

// oomCount is the OOM kills in a cgroup's memory.events text b: oom_kill
// plus oom_group_kill.
func oomCount(b []byte) int {
	n := 0
	for _, l := range strings.Split(string(b), "\n") {
		k, v, ok := strings.Cut(strings.TrimSpace(l), " ")
		if !ok || (k != "oom_kill" && k != "oom_group_kill") {
			continue
		}
		c, _ := strconv.Atoi(strings.TrimSpace(v))
		n += c
	}
	return n
}
