package runnerctl

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"
)

// One runner per data directory: two `dash runner`s on one directory share
// its registration, so both connect to the hub as the same runner and knock
// each other off it, and both write its state files. A runner takes an
// exclusive lock on LockPath for as long as it runs; the system lets go of
// it when the process ends, however it ends, so a crash leaves no stale
// lock. The file holds the runner's pid, to name it in the error.

// LockFile is the lock's file in a data directory.
const LockFile = "runner.lock"

// LockPath is the lock file in a data directory.
func LockPath(dataDir string) string { return filepath.Join(dataDir, LockFile) }

// RestartLockWait is how long a runner started by its service, or restarting
// itself, waits for the lock: the runner it replaces may still be stopping
// its tasks (up to about 20 seconds). One started by hand fails at once.
const RestartLockWait = 30 * time.Second

// LockedError is LockData's error when another process holds the lock.
type LockedError struct {
	Dir string // the data directory
	PID int    // the holder's pid (0: it didn't say)
}

func (e *LockedError) Error() string {
	who := "another dash runner"
	if e.PID > 0 {
		who = fmt.Sprintf("another dash runner (pid %d)", e.PID)
	}
	return fmt.Sprintf("%s is already running with data directory %s; stop it first, or use a different data directory (-data)", who, e.Dir)
}

// Lock is a held data-directory lock.
type Lock struct {
	f *os.File
}

// LockData takes the lock on dataDir (made if missing) without waiting, and
// writes this process's pid in it. When another process holds it, the
// error is a *LockedError naming that process.
func LockData(dataDir string) (*Lock, error) {
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return nil, err
	}
	path := LockPath(dataDir)
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}
	held, err := tryLock(f)
	if err != nil {
		f.Close()
		return nil, fmt.Errorf("lock %s: %w", path, err)
	}
	if !held {
		f.Close()
		return nil, &LockedError{Dir: dataDir, PID: readLockPID(path)}
	}
	// The pid goes before the locked range (lockOffset): Windows refuses
	// reads of a locked range, and status reads it.
	if err := f.Truncate(0); err == nil {
		_, _ = f.WriteAt([]byte(strconv.Itoa(os.Getpid())+"\n"), 0)
	}
	return &Lock{f: f}, nil
}

// WaitLockData is LockData, trying again for up to wait while another
// process holds the lock (sleep waits between tries; nil: time.Sleep).
func WaitLockData(ctx context.Context, dataDir string, wait time.Duration, sleep func(time.Duration)) (*Lock, error) {
	if sleep == nil {
		sleep = time.Sleep
	}
	const every = 500 * time.Millisecond
	for waited := time.Duration(0); ; waited += every {
		l, err := LockData(dataDir)
		var le *LockedError
		if !errors.As(err, &le) || waited >= wait || ctx.Err() != nil {
			return l, err
		}
		sleep(every)
	}
}

// Close lets go of the lock (a nil Lock is fine). The pid stays in the
// file: the next holder writes its own.
func (l *Lock) Close() error {
	if l == nil || l.f == nil {
		return nil
	}
	err := l.f.Close() // closing the file releases the lock
	l.f = nil
	return err
}

// LockHolder says whether a process holds dataDir's lock, and its pid if it
// wrote one. It takes the lock for a moment to find out, so a runner
// starting just then may find it held: call it from status, not the runner.
func LockHolder(dataDir string) (pid int, held bool) {
	path := LockPath(dataDir)
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return 0, false // no lock file: no runner has run here since locks
	}
	defer f.Close()
	ok, err := tryLock(f)
	if err != nil || ok {
		return 0, false // closing f lets go of it again
	}
	return readLockPID(path), true
}

func readLockPID(path string) int {
	b, err := os.ReadFile(path)
	if err != nil {
		return 0
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(bytes.TrimRight(b, "\x00"))))
	if err != nil || pid <= 0 {
		return 0
	}
	return pid
}

// RunnerProcess is a `dash runner` process found on this computer.
type RunnerProcess struct {
	PID     int
	Command string // its command line
}

// RunnerProcesses lists the `dash runner` processes running on this
// computer (not its commands such as status, and not this process), best
// effort: nil where processes can't be listed (Windows, no ps).
func RunnerProcesses(ctx context.Context) []RunnerProcess {
	if runtime.GOOS == "windows" {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "ps", "-axo", "pid=,args=").Output()
	if err != nil {
		return nil
	}
	return parseRunnerProcesses(out, os.Getpid())
}

// parseRunnerProcesses picks the `dash runner` processes but self out of
// ps's "pid args" lines.
func parseRunnerProcesses(out []byte, self int) []RunnerProcess {
	var list []RunnerProcess
	sc := bufio.NewScanner(bytes.NewReader(out))
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) < 3 {
			continue
		}
		pid, err := strconv.Atoi(f[0])
		if err != nil || pid == self {
			continue
		}
		bin := strings.TrimSuffix(filepath.Base(f[1]), ".exe")
		if (bin != "dash" && bin != "dash.prev") || f[2] != "runner" {
			continue
		}
		if len(f) > 3 && slices.Contains(Commands, f[3]) {
			continue // dash runner status and the like
		}
		list = append(list, RunnerProcess{PID: pid, Command: strings.Join(f[1:], " ")})
	}
	return list
}

// RestartedEnv is set on a runner that restarts itself in place (after an
// update, without a service): it waits for its data directory's lock as one
// started by its service does (RestartLockWait). main clears it.
const RestartedEnv = "DASH_RUNNER_RESTARTED"

// Restarted reports whether this runner restarted itself (RestartedEnv);
// main reads it at start.
var Restarted bool
