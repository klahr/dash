package gitops

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/klahr/dash/internal/testbin"
)

// The cache finds gh once, follows a changed PATH at once, and looks again
// after ghPathTTL, so a gh installed or removed later is noticed.
func TestGhPathCache(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell scripts")
	}
	a, b := t.TempDir(), t.TempDir()
	testbin.Write(t, filepath.Join(a, "gh"), "#!/bin/sh\n")
	testbin.Write(t, filepath.Join(b, "gh"), "#!/bin/sh\n")
	clock := time.Unix(1000, 0)
	c := &ghPathCache{now: func() time.Time { return clock }}

	t.Setenv("PATH", a)
	if got, ok := c.find("gh"); !ok || got != filepath.Join(a, "gh") {
		t.Fatalf("find = %q, %v; want gh in %s", got, ok, a)
	}

	// Same PATH: the cached path, even with gh gone.
	if err := os.Remove(filepath.Join(a, "gh")); err != nil {
		t.Fatal(err)
	}
	if got, ok := c.find("gh"); !ok || got != filepath.Join(a, "gh") {
		t.Fatalf("cached find = %q, %v; want gh in %s", got, ok, a)
	}

	// Another PATH (a test's fake gh): looked up afresh.
	t.Setenv("PATH", b+string(os.PathListSeparator)+a)
	if got, ok := c.find("gh"); !ok || got != filepath.Join(b, "gh") {
		t.Fatalf("find with new PATH = %q, %v; want gh in %s", got, ok, b)
	}

	// Back to the first PATH, after the TTL: gh is missing now.
	t.Setenv("PATH", a)
	clock = clock.Add(ghPathTTL)
	if got, ok := c.find("gh"); ok {
		t.Fatalf("find after TTL = %q, true; want not found", got)
	}
}
