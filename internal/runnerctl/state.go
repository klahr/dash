package runnerctl

import (
	"encoding/json"
	"os"
	"path/filepath"
	"time"

	"github.com/klahr/dash/internal/fsutil"
)

// State is what a running `dash runner` writes about its connection to the
// hub, for `dash runner status`.
type State struct {
	PID       int       `json:"pid"`
	Version   string    `json:"version"`
	Connected bool      `json:"connected"`
	Since     time.Time `json:"since"` // when Connected last changed
}

// EnvPath is the runner's environment file in a data directory: KEY=VALUE
// lines (e.g. ANTHROPIC_API_KEY for a shared runner) that `dash runner`
// loads at start, so they reach it under its background service too, whose
// definition `dash runner install` rewrites. Variables already set win.
func EnvPath(dataDir string) string { return filepath.Join(dataDir, "runner.env") }

// readRunnerEnv reads the runner's env file at path as the runner does
// (auth.LoadDotEnv): its KEY=VALUE pairs in order, lines that aren't one
// skipped. The first pair of a key is the one the runner uses.
func readRunnerEnv(path string) ([][2]string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return fsutil.ParseEnv(f, true)
}

// StatePath is the state file in a data directory.
func StatePath(dataDir string) string { return filepath.Join(dataDir, "runner-state.json") }

// WriteState saves st at path (best effort: status is a convenience).
func WriteState(path string, st State) error {
	b, _ := json.Marshal(st)
	return fsutil.WriteFileAtomic(path, b, 0o600)
}

// ReadState reads the state file; ok is false when there is none or the
// runner that wrote it is no longer running.
func ReadState(path string) (st State, ok bool) {
	b, err := os.ReadFile(path)
	if err != nil || json.Unmarshal(b, &st) != nil || st.PID <= 0 {
		return st, false
	}
	return st, alive(st.PID)
}
