package testbin

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// A stand-in runs with its own path as $0, its arguments and its stdin,
// and exits with its script's status; writing it again replaces it.
func TestWriteRunsTheScript(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "gh")
	Write(t, bin, "#!/bin/sh\nprintf '%s|' \"$0\" \"$@\"\ncat\nexit 3\n")

	cmd := exec.Command(bin, "a b", "c")
	cmd.Stdin = strings.NewReader("in")
	out, err := cmd.Output()
	if ee, ok := err.(*exec.ExitError); !ok || ee.ExitCode() != 3 {
		t.Fatalf("err = %v, want exit status 3", err)
	}
	if want := bin + "|a b|c|in"; string(out) != want {
		t.Errorf("output %q, want %q", out, want)
	}

	Write(t, bin, "#!/bin/sh\necho again\n")
	if out, err := exec.Command(bin).Output(); err != nil || string(out) != "again\n" {
		t.Errorf("rewritten: %q, %v", out, err)
	}

	// Found on PATH as a bare name, too.
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	if out, err := exec.Command("gh").Output(); err != nil || string(out) != "again\n" {
		t.Errorf("on PATH: %q, %v", out, err)
	}
}

// The stand-in is a link to the one launcher, not a new executable.
func TestWriteLinksToTheLauncher(t *testing.T) {
	dir := t.TempDir()
	a, b := filepath.Join(dir, "a"), filepath.Join(dir, "b")
	Write(t, a, "#!/bin/sh\n")
	Write(t, b, "#!/bin/sh\n")
	la, err := os.Readlink(a)
	if err != nil {
		t.Fatal(err)
	}
	if lb, _ := os.Readlink(b); la != lb {
		t.Errorf("links %q and %q, want one launcher", la, lb)
	}
}

// WriteFile over a stand-in replaces its link and leaves the shared
// launcher as it was.
func TestWriteFileReplacesAStandIn(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "gh")
	Write(t, p, "#!/bin/sh\necho stand-in\n")
	l, err := os.Readlink(p)
	if err != nil {
		t.Fatal(err)
	}
	WriteFile(t, p, "#!/bin/sh\necho plain\n")
	if fi, err := os.Lstat(p); err != nil || !fi.Mode().IsRegular() {
		t.Fatalf("WriteFile left %s a link: %v", p, err)
	}
	if b, _ := os.ReadFile(l); string(b) != launcherScript {
		t.Errorf("the launcher changed: %q", b)
	}
}

// WriteFile, and Write with a script that isn't #!/bin/sh, write a plain
// executable file.
func TestWriteFileIsPlain(t *testing.T) {
	dir := t.TempDir()
	for _, w := range []func(testing.TB, string, string){WriteFile, Write} {
		p := filepath.Join(dir, "f")
		_ = os.Remove(p)
		w(t, p, "x")
		fi, err := os.Lstat(p)
		if err != nil {
			t.Fatal(err)
		}
		if !fi.Mode().IsRegular() || fi.Mode().Perm() != 0o755 {
			t.Errorf("mode %v, want a plain file with 0755", fi.Mode())
		}
		if b, _ := os.ReadFile(p); string(b) != "x" {
			t.Errorf("content %q", b)
		}
	}
}
