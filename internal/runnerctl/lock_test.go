package runnerctl

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/klahr/dash/internal/doctor"
)

func TestLockDataSecondFailsWithPID(t *testing.T) {
	dir := t.TempDir()
	first, err := LockData(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	_, err = LockData(dir)
	var le *LockedError
	if !errors.As(err, &le) {
		t.Fatalf("second lock: %v, want a LockedError", err)
	}
	if le.PID != os.Getpid() || le.Dir != dir {
		t.Errorf("LockedError = %+v, want pid %d dir %s", le, os.Getpid(), dir)
	}
	for _, want := range []string{"another dash runner (pid ", dir, "stop it first"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q lacks %q", err, want)
		}
	}
	if pid, held := LockHolder(dir); !held || pid != os.Getpid() {
		t.Errorf("LockHolder = %d, %v; want %d, true", pid, held, os.Getpid())
	}
}

func TestLockDataReleasedOnClose(t *testing.T) {
	dir := t.TempDir()
	if _, held := LockHolder(dir); held {
		t.Fatal("held before anyone locked it")
	}
	first, err := LockData(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	if _, held := LockHolder(dir); held {
		t.Error("still held after Close")
	}
	second, err := LockData(dir)
	if err != nil {
		t.Fatalf("lock after the first closed: %v", err)
	}
	second.Close()
	var nilLock *Lock
	if err := nilLock.Close(); err != nil {
		t.Error(err)
	}
}

func TestWaitLockDataWaitsForTheHolder(t *testing.T) {
	dir := t.TempDir()
	first, err := LockData(dir)
	if err != nil {
		t.Fatal(err)
	}
	tries := 0
	l, err := WaitLockData(context.Background(), dir, 10*time.Second, func(time.Duration) {
		if tries++; tries == 3 {
			first.Close() // the old runner exits while the new one waits
		}
	})
	if err != nil {
		t.Fatalf("WaitLockData: %v", err)
	}
	l.Close()

	first, _ = LockData(dir)
	defer first.Close()
	tries = 0
	_, err = WaitLockData(context.Background(), dir, 2*time.Second, func(time.Duration) { tries++ })
	var le *LockedError
	if !errors.As(err, &le) || tries != 4 {
		t.Errorf("held throughout: %v after %d tries, want a LockedError after 4", err, tries)
	}
}

// TestLockHelper holds the lock of $DASH_LOCK_DIR until its stdin closes,
// for TestLockReleasedWhenHolderExits.
func TestLockHelper(t *testing.T) {
	dir := os.Getenv("DASH_LOCK_DIR")
	if dir == "" {
		t.Skip("helper process")
	}
	l, err := LockData(dir)
	if err != nil {
		os.Stdout.WriteString("error " + err.Error() + "\n")
		os.Exit(2)
	}
	_ = l
	os.Stdout.WriteString("locked\n")
	b := make([]byte, 1)
	_, _ = os.Stdin.Read(b)
	os.Exit(0) // without Close: the system lets go when the process ends
}

func TestLockReleasedWhenHolderExits(t *testing.T) {
	if testing.Short() {
		t.Skip("starts a process")
	}
	dir := t.TempDir()
	cmd := exec.Command(os.Args[0], "-test.run=^TestLockHelper$")
	cmd.Env = append(os.Environ(), "DASH_LOCK_DIR="+dir)
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	line, _ := bufio.NewReader(out).ReadString('\n')
	if line != "locked\n" {
		in.Close()
		_ = cmd.Wait()
		t.Fatalf("helper said %q", line)
	}
	_, err = LockData(dir)
	var le *LockedError
	if !errors.As(err, &le) || le.PID != cmd.Process.Pid {
		t.Errorf("while the helper runs: %v, want a LockedError with pid %d", err, cmd.Process.Pid)
	}
	in.Close()
	_ = cmd.Wait()
	l, err := LockData(dir)
	if err != nil {
		t.Fatalf("after the helper exited: %v", err)
	}
	l.Close()
}

func TestParseRunnerProcesses(t *testing.T) {
	ps := `    1 /sbin/launchd
  581 /Users/me/.local/bin/dash runner
  600 /usr/local/bin/dash runner -data /tmp/other
  700 dash runner status
  701 /usr/local/bin/dash runner doctor --fix
  702 /usr/local/bin/dash -addr :7788
  703 tmux new -s dash-runner dash runner
  704 /usr/local/bin/dash runner
  705 C:\dash\dash.exe runner
`
	got := parseRunnerProcesses([]byte(ps), 704)
	want := []RunnerProcess{
		{581, "/Users/me/.local/bin/dash runner"},
		{600, "/usr/local/bin/dash runner -data /tmp/other"},
	}
	if len(got) < 2 || got[0] != want[0] || got[1] != want[1] {
		t.Errorf("got %+v, want it to start with %+v", got, want)
	}
	for _, p := range got {
		if p.PID == 700 || p.PID == 701 || p.PID == 702 || p.PID == 703 || p.PID == 704 {
			t.Errorf("listed %+v", p)
		}
	}
}

// status names the runner holding the data directory's lock, and the other
// runners on the computer.
func TestStatusShowsLockAndOtherRunners(t *testing.T) {
	tc := newTestCLI(t)
	data := filepath.Join(tc.Home, ".local", "share", "dash-runner")
	ctx := context.Background()
	tc.Main(ctx, "status", nil)
	if s := tc.out.String(); strings.Contains(s, "Lock:") || strings.Contains(s, "Other runners") {
		t.Errorf("nothing runs, yet status says:\n%s", s)
	}

	l, err := LockData(data)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	tc.procs = []RunnerProcess{{PID: os.Getpid(), Command: "dash runner"}, {PID: 581, Command: "/usr/local/bin/dash runner"}}
	tc.out.Reset()
	tc.Main(ctx, "status", nil)
	s := tc.out.String()
	if !strings.Contains(s, fmt.Sprintf("Lock:         held by pid %d", os.Getpid())) {
		t.Errorf("status doesn't name the lock's holder:\n%s", s)
	}
	if !strings.Contains(s, "pid 581: /usr/local/bin/dash runner") || strings.Contains(s, fmt.Sprintf("pid %d: dash runner", os.Getpid())) {
		t.Errorf("status should list pid 581 only as another runner:\n%s", s)
	}
}

// The doctor's runners check: fine with one runner, a warning naming the
// others.
func TestDoctorRunnersCheck(t *testing.T) {
	data := t.TempDir()
	var procs []RunnerProcess
	d := &Doctor{Data: data, Processes: func(context.Context) []RunnerProcess { return procs }}
	c, ok := d.runnersCheck(context.Background())
	if !ok || c.Name != doctor.CheckRunners || c.Status != doctor.OK || !strings.Contains(c.Message, "no runner is running") {
		t.Errorf("nothing running: %+v", c)
	}
	l, err := LockData(data)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	procs = []RunnerProcess{{PID: os.Getpid(), Command: "dash runner"}}
	if c, _ := d.runnersCheck(context.Background()); c.Status != doctor.OK || !strings.Contains(c.Message, fmt.Sprintf("pid %d", os.Getpid())) {
		t.Errorf("one runner: %+v", c)
	}
	procs = append(procs, RunnerProcess{PID: 581, Command: "dash runner"})
	if c, _ := d.runnersCheck(context.Background()); c.Status != doctor.Warning || !strings.Contains(c.Message, "pid 581 (dash runner)") {
		t.Errorf("two runners: %+v", c)
	}
	// The runner checking itself.
	d.Self = 4242
	procs = []RunnerProcess{{PID: 4242, Command: "dash runner"}}
	if c, _ := d.runnersCheck(context.Background()); c.Status != doctor.OK || !strings.Contains(c.Message, "pid 4242") {
		t.Errorf("self: %+v", c)
	}
	if _, ok := (&Doctor{}).runnersCheck(context.Background()); ok {
		t.Error("checked without a data directory")
	}
}
