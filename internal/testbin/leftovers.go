package testbin

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

// leftoverAge is how long an orphaned stand-in must have run before
// sweepLeftovers ends it: far longer than any test, and than go test's
// time limit, so a stand-in that another test binary running now has left
// in the background on purpose is never touched.
const leftoverAge = 2 * time.Hour

var sweepOnce sync.Once

// sweepLeftovers ends, once per test binary and in the background, the
// stand-ins earlier test runs left behind.
//
// The code under test starts a stand-in in a process group (or terminal
// session) of its own and stops that group when it is done, and each test
// stops what it started in its cleanup. But a test binary that dies before
// its cleanup runs (go test's -timeout panics it, or the run is killed)
// stops nothing, and the group it started is out of reach of the signal
// that killed it. A stand-in that is stuck then (macOS can hold a launch
// back behind its executable check) stays, re-parented to init, for days.
func sweepLeftovers() {
	if runtime.GOOS == "windows" {
		return
	}
	sweepOnce.Do(func() { go killLeftovers() })
}

func killLeftovers() {
	out, err := exec.Command("ps", "-A", "-ww", "-o", "pid=,ppid=,etime=,command=").Output()
	if err != nil {
		return
	}
	for _, pid := range leftovers(string(out), tempDirs(), leftoverAge) {
		if p, err := os.FindProcess(pid); err == nil {
			_ = p.Kill()
		}
	}
}

// tempDirs is the temporary folder tests make their folders in, as it is
// set and with its links resolved (macOS's /var is /private/var).
func tempDirs() []string {
	dirs := []string{filepath.Clean(os.TempDir())}
	if real, err := filepath.EvalSymlinks(dirs[0]); err == nil && real != dirs[0] {
		dirs = append(dirs, real)
	}
	return dirs
}

// leftovers returns the pids in ps's output (pid, ppid, etime, command) of
// stand-ins earlier test runs left: a shell running a script in a test's
// temporary folder (tmp/TestName123/...), orphaned (its parent is init) and
// running for longer than age.
func leftovers(ps string, tmp []string, age time.Duration) []int {
	var pids []int
	for _, line := range strings.Split(ps, "\n") {
		f := strings.Fields(line)
		if len(f) < 5 || f[1] != "1" {
			continue
		}
		pid, err := strconv.Atoi(f[0])
		if err != nil || pid <= 1 {
			continue
		}
		if up, ok := elapsed(f[2]); !ok || up < age {
			continue
		}
		if filepath.Base(f[3]) != "sh" || !inTestDir(f[4], tmp) {
			continue
		}
		pids = append(pids, pid)
	}
	return pids
}

// inTestDir reports whether path is in a folder t.TempDir made: under one
// of tmp, in a folder named after a test.
func inTestDir(path string, tmp []string) bool {
	for _, dir := range tmp {
		rel, err := filepath.Rel(dir, path)
		if err != nil || rel == "." || strings.HasPrefix(rel, "..") {
			continue
		}
		top, _, nested := strings.Cut(filepath.ToSlash(rel), "/")
		if nested && strings.HasPrefix(top, "Test") {
			return true
		}
	}
	return false
}

// elapsed parses ps's etime, [[dd-]hh:]mm:ss.
func elapsed(etime string) (time.Duration, bool) {
	var days int
	if d, rest, ok := strings.Cut(etime, "-"); ok {
		n, err := strconv.Atoi(d)
		if err != nil {
			return 0, false
		}
		days, etime = n, rest
	}
	parts := strings.Split(etime, ":")
	if len(parts) < 2 || len(parts) > 3 {
		return 0, false
	}
	secs := 0
	for _, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil {
			return 0, false
		}
		secs = secs*60 + n
	}
	return time.Duration(days)*24*time.Hour + time.Duration(secs)*time.Second, true
}
