//go:build !windows

package main

import (
	"io"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// killChildrenOnExit does nothing off Windows: stopLeftovers does its work.
func killChildrenOnExit() error { return nil }

// leftoversScript waits until its input ends, then stops every process whose
// program is in the folder $1: SIGTERM first, so a runner ends the tasks it
// started, and SIGKILL for those still there after 10 seconds.
const leftoversScript = `
pids() { ps -A -o pid=,command= | awk -v dir="$1/" '{ pid = $1; sub(/^ *[0-9]+ +/, "") } index($0, dir) == 1 { print pid }'; }
cat >/dev/null
sig=TERM
for i in 1 2 3 4 5 6 7 8 9 10 11; do
	p=$(pids "$1")
	[ -n "$p" ] || exit 0
	if [ "$i" = 11 ]; then sig=KILL; fi
	if [ "$i" = 1 ] || [ "$i" = 11 ]; then kill -$sig $p; fi
	sleep 1
done`

// stopLeftovers stops the programs in dir (the dash and claude the tests
// build and start) once this process has ended. Tests stop their own, but
// go test's timeout is a panic, which runs no cleanup: the hubs and runners
// then ran on for hours. A shell waits for the end of a pipe that only this
// process holds, so it notices however the process ends. It is in a process
// group of its own, so a signal to the test run's group leaves it to do its
// work. Closing the returned pipe has the same effect at once.
func stopLeftovers(dir string) (io.Closer, error) {
	cmd := exec.Command("/bin/sh", "-c", leftoversScript, "sh", dir)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	pipe, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	go func() { _ = cmd.Wait() }()
	return pipe, nil
}

func TestStopLeftovers(t *testing.T) {
	for _, bin := range []string{"ps", "awk"} {
		if _, err := exec.LookPath(bin); err != nil {
			t.Skipf("needs %s", bin)
		}
	}
	sleep, err := exec.LookPath("sleep")
	if err != nil {
		t.Skip("needs sleep")
	}
	// ps shows a program by the path it was started with.
	start := func(dir string) chan struct{} {
		link := filepath.Join(dir, "sleep")
		if err := syscall.Symlink(sleep, link); err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command(link, "300")
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		done := make(chan struct{})
		go func() { _ = cmd.Wait(); close(done) }()
		t.Cleanup(func() { _ = cmd.Process.Kill(); <-done })
		return done
	}
	dir := t.TempDir()
	ended := start(dir)
	other := start(t.TempDir())
	pipe, err := stopLeftovers(dir)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-ended:
		t.Fatal("stopped while the pipe was open")
	case <-time.After(500 * time.Millisecond):
	}
	if err := pipe.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-ended:
	case <-time.After(slow(30 * time.Second)):
		t.Fatal("the program in dir still runs")
	}
	select {
	case <-other:
		t.Error("stopped a program in another folder")
	default:
	}
}
