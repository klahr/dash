package runnerctl

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/klahr/dash/internal/textutil"
)

// SandboxScripts are the scripts in deploy/sandbox that run Claude for a
// runner in a sandbox (-claude-sandbox, docs/sandbox.md). The release
// archives hold them in deploy/sandbox; the install script puts them next
// to dash, and `dash runner update` refreshes the ones it finds there.
var SandboxScripts = []string{"claude-bwrap", "claude-seatbelt", "claude-as-user"}

// SandboxEnv is the variable that sets a runner's -claude-sandbox.
const SandboxEnv = "DASH_CLAUDE_SANDBOX"

// SandboxScript is the bundled script that sandboxes Claude on goos with
// nothing else to set up: claude-seatbelt on macOS, claude-bwrap on Linux
// with bubblewrap installed ("" when none fits). needs is a package to
// install first ("bubblewrap" on Linux without it), with script still
// named.
func SandboxScript(goos string, lookPath func(string) (string, error)) (script, needs string) {
	switch goos {
	case "darwin":
		return "claude-seatbelt", ""
	case "linux":
		if _, err := lookPath("bwrap"); err != nil {
			return "claude-bwrap", "bubblewrap"
		}
		return "claude-bwrap", ""
	}
	return "", ""
}

// FindSandboxScript is where script is beside the dash binary bin: in its
// folder (where the install script puts it) or in deploy/sandbox there (an
// unpacked release archive). "" when it is in neither. It must be
// executable, except where files have no executable bit (Windows).
func FindSandboxScript(bin, script string) string {
	dir := filepath.Dir(bin)
	for _, p := range []string{filepath.Join(dir, script), filepath.Join(dir, "deploy", "sandbox", script)} {
		if st, err := os.Stat(p); err == nil && st.Mode().IsRegular() && executable(st.Mode()) {
			return p
		}
	}
	return ""
}

// executable reports a file mode that may be run. Windows keeps no
// executable bits: there any file may.
func executable(m os.FileMode) bool { return runtime.GOOS == "windows" || m&0o111 != 0 }

// SandboxOf is the -claude-sandbox of a runner with data directory data
// ("": none): DASH_CLAUDE_SANDBOX in its environment (getenv), else the
// first one set in its runner.env, which is the one the runner loads.
func SandboxOf(getenv func(string) string, data string) string {
	if s := strings.TrimSpace(getenv(SandboxEnv)); s != "" {
		return s
	}
	pairs, _ := readRunnerEnv(EnvPath(data))
	for _, kv := range pairs {
		if kv[0] == SandboxEnv {
			return kv[1]
		}
	}
	return ""
}

// SandboxCommand is the command that turns script on for the runner with
// data directory data: it sets DASH_CLAUDE_SANDBOX in its runner.env
// (setEnvLine), then restarts the background service (`dash runner
// install`). With service false (a runner started by hand) it only sets
// the line: restart the runner after.
func SandboxCommand(script, data string, service bool) string {
	cmd := setEnvLine(EnvPath(data), SandboxEnv, script)
	if !service {
		return cmd
	}
	cmd += " && dash runner install"
	if home, err := os.UserHomeDir(); err != nil || filepath.Clean(data) != RunnerData(home) {
		cmd += " --data " + textutil.ShellQuote(data)
	}
	return cmd
}

// setEnvLine is the shell command that sets key to value in the env file
// at path: it drops the lines that set key already (the runner would keep
// using the first of them) and adds key=value at the end. The file keeps
// mode 0600 (it may hold API keys); a missing one is made.
func setEnvLine(path, key, value string) string {
	tmp := textutil.ShellQuote(path + ".tmp")
	return "(umask 077 && { grep -Ev " + textutil.ShellQuote(`^[[:space:]]*(export[[:space:]]+)?`+key+`[[:space:]]*=`) +
		" " + textutil.ShellQuote(path) + " 2>/dev/null; echo " + textutil.ShellQuote(key+"="+value) + "; } > " + tmp +
		") && mv " + tmp + " " + textutil.ShellQuote(path)
}
