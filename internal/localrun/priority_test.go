package localrun

import (
	"os/exec"
	"slices"
	"testing"
)

// Under nice, the command and its arguments follow nice's own, and the
// command is named by its path, as exec found it.
func TestWrapNice(t *testing.T) {
	cmd := exec.Command("go", "test", "./...")
	cmd.Path = "/usr/local/go/bin/go"
	wrapNice(cmd, "/usr/bin/nice")
	if cmd.Path != "/usr/bin/nice" {
		t.Errorf("Path = %q, want /usr/bin/nice", cmd.Path)
	}
	want := []string{"/usr/bin/nice", "-n", "10", "/usr/local/go/bin/go", "test", "./..."}
	if !slices.Equal(cmd.Args, want) {
		t.Errorf("Args = %q, want %q", cmd.Args, want)
	}
}

// LowPriority marks a command for Start, which takes the mark; with low
// priority off (-low-priority=false) it marks nothing.
func TestLowPriorityMarks(t *testing.T) {
	defer SetLowPriority(true)
	marked := func(cmd *exec.Cmd) bool { _, ok := low.Load(cmd); return ok }

	cmd := exec.Command("true")
	LowPriority(cmd)
	if !marked(cmd) {
		t.Fatal("LowPriority didn't mark the command while on (the default)")
	}
	low.Delete(cmd)

	SetLowPriority(false)
	if LowPriorityOn() {
		t.Fatal("LowPriorityOn after SetLowPriority(false)")
	}
	cmd = exec.Command("true")
	LowPriority(cmd)
	if marked(cmd) {
		low.Delete(cmd)
		t.Fatal("LowPriority marked the command while off")
	}
	LowPriority(nil) // no panic
}
