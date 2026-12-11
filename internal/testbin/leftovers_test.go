package testbin

import (
	"fmt"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

// Only an orphaned shell, running a script in a test's temporary folder for
// longer than the age, is a leftover.
func TestLeftovers(t *testing.T) {
	tmp := filepath.Join(string(filepath.Separator)+"tmp", "x")
	real := filepath.Join(string(filepath.Separator)+"private", "tmp", "x")
	in := func(rel string) string { return filepath.Join(tmp, filepath.FromSlash(rel)) }
	lines := []string{
		fmt.Sprintf("101 1 5-03:02:01 /bin/sh %s exec --json -", in("TestCodexRun563/001/codex")),         // yes
		fmt.Sprintf("102 1 02:00:00 sh %s", in("TestTry12/003/wt/.dash-bin/tool")),                        // yes: as old as the age
		fmt.Sprintf("103 1 1:59:59 /bin/sh %s", in("TestCodexRun563/001/codex")),                          // too young
		fmt.Sprintf("104 77 3-00:00:00 /bin/sh %s", in("TestCodexRun563/001/codex")),                      // its test binary still runs
		fmt.Sprintf("105 1 3-00:00:00 /bin/bash %s", in("TestCodexRun563/001/codex")),                     // not sh
		fmt.Sprintf("106 1 3-00:00:00 /bin/sh %s", in("go-build1/codex")),                                 // not a test's folder
		fmt.Sprintf("107 1 3-00:00:00 /bin/sh %s", in("Test1")),                                           // the folder itself
		fmt.Sprintf("108 1 3-00:00:00 /bin/sh %s", filepath.Join(string(filepath.Separator)+"home", "a")), // not in tmp
		fmt.Sprintf("109 1 3-00:00:00 /bin/sh %s", filepath.Join(real, "TestX9", "001", "claude")),        // yes, through the link
		"110 1 3-00:00:00 /bin/sh",
		"bad 1 3-00:00:00 /bin/sh " + in("TestX9/001/claude"),
		"111 1 x:00 /bin/sh " + in("TestX9/001/claude"),
		"",
	}
	ps := ""
	for _, l := range lines {
		ps += "  " + l + "\n"
	}
	got := leftovers(ps, []string{tmp, real}, 2*time.Hour)
	if want := []int{101, 102, 109}; !slices.Equal(got, want) {
		t.Errorf("leftovers = %v, want %v", got, want)
	}
}

func TestElapsed(t *testing.T) {
	for in, want := range map[string]time.Duration{
		"00:05":       5 * time.Second,
		"12:34":       12*time.Minute + 34*time.Second,
		"01:02:03":    time.Hour + 2*time.Minute + 3*time.Second,
		"5-00:00:01":  5*24*time.Hour + time.Second,
		"10-23:59:59": 10*24*time.Hour + 23*time.Hour + 59*time.Minute + 59*time.Second,
	} {
		if got, ok := elapsed(in); !ok || got != want {
			t.Errorf("elapsed(%q) = %v, %v; want %v", in, got, ok, want)
		}
	}
	for _, in := range []string{"", "5", "a:00", "x-00:00", "1:2:3:4"} {
		if _, ok := elapsed(in); ok {
			t.Errorf("elapsed(%q) parsed", in)
		}
	}
}
