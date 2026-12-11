// Package testbin writes stand-in executables (a fake gh, git or claude)
// for tests that run in parallel.
//
// A stand-in is not a new executable. macOS checks every executable,
// scripts too, with syspolicyd the first time it runs (about a third of a
// second each), and when many tests run at once that check can hold a
// launch back for minutes. So Write makes path a symlink to one shared
// launcher script, which macOS checks once, and puts the script beside it
// in path+".sh", which the launcher has sh read.
//
// A test that writes a script with os.WriteFile and runs it can fail with
// "text file busy" when another test forks a process meanwhile: the child
// inherits the open, writable file until it execs, and Linux refuses to
// run a file someone has open for writing (golang.org/issue/22315). The
// launcher and WriteFile's files are written by a short-lived shell
// instead, so this process never holds them open.
//
// The stand-ins are #!/bin/sh scripts with no extension, which Windows
// can't run: Write skips the test there, and tests that write such a
// script some other way call SkipOnWindows first.
//
// A test binary that dies before its cleanup runs leaves the stand-ins it
// started; the first Write or WriteFile of a later run ends those (see
// sweepLeftovers).
package testbin

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
)

// shebang starts every script Write runs through the launcher.
const shebang = "#!/bin/sh\n"

// launcherScript runs the stand-in its symlink stands for: the kernel
// gives it the symlink's path as $0, so it sources $0.sh, which keeps $0
// and the arguments as the stand-in's own.
const launcherScript = shebang + `. "$0.sh"` + "\n"

// Write makes path run script, as an executable (mode 0755) would. A
// #!/bin/sh script becomes a symlink to the shared launcher plus the
// script in path+".sh" (see the package doc); anything else is written as
// WriteFile writes it. It skips the test on Windows, which can't run a
// shell script as a program.
//
// Use WriteFile for a file that must be a plain file, such as one a test
// commits or copies.
func Write(t testing.TB, path, script string) {
	t.Helper()
	SkipOnWindows(t, "runs a #!/bin/sh stand-in")
	sweepLeftovers()
	if !strings.HasPrefix(script, shebang) {
		WriteFile(t, path, script)
		return
	}
	l := launcher(t)
	if err := os.WriteFile(path+".sh", []byte(script), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	if err := os.Symlink(l, path); err != nil {
		t.Fatal(err)
	}
}

// WriteFile makes path a plain executable file (mode 0755) holding
// content, which macOS checks the first time it runs (see the package
// doc). It skips the test on Windows.
func WriteFile(t testing.TB, path, content string) {
	t.Helper()
	SkipOnWindows(t, "runs a #!/bin/sh stand-in")
	sweepLeftovers()
	// Over a stand-in, replace its link: writing through it would change
	// the shared launcher.
	if fi, err := os.Lstat(path); err == nil && fi.Mode()&os.ModeSymlink != 0 {
		if err := os.Remove(path); err != nil {
			t.Fatalf("replace %s: %v", path, err)
		}
	}
	if err := shellWrite(path, content, false); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

// shellWrite has a shell write content to path with mode 0755. With
// atomic, it writes a temporary file beside path and renames it over path,
// so a process running path meanwhile sees the old file or the new one.
func shellWrite(path, content string, atomic bool) error {
	script := `cat > "$1" && chmod 755 "$1"`
	args := []string{"sh", path}
	if atomic {
		script = `t=$(mktemp "$1.XXXXXX") && cat > "$t" && chmod 755 "$t" && mv -f "$t" "$1" || { rm -f "$t"; exit 1; }`
	}
	cmd := exec.Command("sh", append([]string{"-c", script}, args...)...)
	cmd.Stdin = strings.NewReader(content)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("%v: %s", err, out)
	}
	return nil
}

var launcherOnce struct {
	sync.Once
	path string
	err  error
}

// launcher returns the shared launcher's path, writing it the first time.
// It lives in the user's cache folder, so macOS checks it once and not on
// every test run; it falls back to a temporary folder of this process.
func launcher(t testing.TB) string {
	t.Helper()
	launcherOnce.Do(func() {
		launcherOnce.path, launcherOnce.err = makeLauncher()
	})
	if launcherOnce.err != nil {
		t.Fatalf("write the stand-in launcher: %v", launcherOnce.err)
	}
	return launcherOnce.path
}

// cacheDir is the user's cache folder as the process started, before a
// test points HOME at a temporary folder.
var cacheDir, _ = os.UserCacheDir()

func makeLauncher() (string, error) {
	var dir string
	if cacheDir != "" {
		dir = filepath.Join(cacheDir, "dash-testbin")
		if err := os.MkdirAll(dir, 0o700); err != nil {
			dir = ""
		}
	}
	if dir == "" {
		d, err := os.MkdirTemp("", "dash-testbin")
		if err != nil {
			return "", err
		}
		dir = d
	}
	path := filepath.Join(dir, "standin-launcher")
	if b, err := os.ReadFile(path); err == nil && string(b) == launcherScript {
		if fi, err := os.Stat(path); err == nil && fi.Mode().Perm()&0o111 != 0 {
			return path, nil
		}
	}
	return path, shellWrite(path, launcherScript, true)
}

// SkipOnWindows skips the test on Windows, saying why. Call it in a test
// that runs a #!/bin/sh stand-in, or that checks Unix paths or permission
// bits, none of which Windows has.
func SkipOnWindows(t testing.TB, why string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("not on Windows: " + why)
	}
}

// Exe returns name with the ".exe" suffix Windows needs on a program, so a
// test that builds a binary can run it.
func Exe(name string) string {
	if runtime.GOOS == "windows" {
		return name + ".exe"
	}
	return name
}
