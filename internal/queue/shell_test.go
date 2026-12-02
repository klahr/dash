package queue

import (
	"context"
	"runtime"
	"strings"
	"testing"
	"time"
)

// A line over maxShellLine is skipped, with a note, and the output after it
// still reaches emit and the tail.
func TestRunShellKeepsOutputAfterLongLine(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("needs bash")
	}
	t.Parallel()
	cmd := "echo before; head -c 9000000 /dev/zero | tr '\\0' x; echo; echo after"
	var emitted []string
	exit, tail, err := runShell(context.Background(), t.TempDir(), cmd, time.Minute, nil, func(l string) { emitted = append(emitted, l) })
	if err != nil || exit != 0 {
		t.Fatalf("runShell: %d %v", exit, err)
	}
	got := strings.Join(emitted, "|")
	if !strings.Contains(got, "before|after|") || !strings.Contains(got, "skipped 1 output line") {
		t.Fatalf("emitted %q", got)
	}
	if !strings.Contains(tail, "after") || !strings.Contains(tail, "skipped 1 output line") {
		t.Fatalf("tail %q", tail)
	}
}
