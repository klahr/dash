//go:build unix

package mcptools

import (
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// A named pipe is refused at once: opening one to read it would block until
// something writes to it, hanging the tool call and the chat's stream.
func TestReadShownNamedPipe(t *testing.T) {
	p := filepath.Join(t.TempDir(), "pipe.txt")
	if err := syscall.Mkfifo(p, 0o600); err != nil {
		t.Skipf("can't make a named pipe: %v", err)
	}
	for _, tool := range []string{ShowFileTool, ShowImageTool} {
		path := p
		if tool == ShowImageTool {
			path = filepath.Join(filepath.Dir(p), "pipe.png")
			if err := syscall.Mkfifo(path, 0o600); err != nil {
				t.Fatal(err)
			}
		}
		done := make(chan error, 1)
		go func() {
			_, err := ReadShown(tool, path)
			done <- err
		}()
		select {
		case err := <-done:
			if err == nil || !strings.Contains(err.Error(), "isn't a file") {
				t.Errorf("%s: error %v, want %q", tool, err, "isn't a file")
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("%s blocks on a named pipe", tool)
		}
	}
}
