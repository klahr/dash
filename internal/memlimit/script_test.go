package memlimit

import (
	"bytes"
	"context"
	"errors"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// Script runs a bash script in dir with env and reports its exit code; a
// non-zero exit is no error, a script that can't start is.
func TestScript(t *testing.T) {
	dir := t.TempDir()
	cmd, finish, err := Script(context.Background(), ScriptOpts{
		What: "test", Dir: dir, Script: `echo "$X $(basename "$PWD")"; exit 3`, Env: []string{"X=hi"},
		Signal: syscall.SIGKILL, Grace: time.Second, MemGroup: "test",
	})
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	cmd.Stdout = &out
	if code, err := finish(cmd.Run()); code != 3 || err != nil {
		t.Errorf("finish = %d, %v", code, err)
	}
	if got := strings.TrimSpace(out.String()); got != "hi "+filepath.Base(dir) {
		t.Errorf("output %q", got)
	}

	cmd, finish, err = Script(context.Background(), ScriptOpts{
		What: "test", Dir: filepath.Join(dir, "missing"), Script: "true", Signal: syscall.SIGKILL, Grace: time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	if code, err := finish(cmd.Run()); code != -1 || err == nil {
		t.Errorf("in a missing folder: %d, %v", code, err)
	}
}

// When the kernel killed the script for using too much memory, finish says
// so, whatever Wait returned.
func TestScriptOOM(t *testing.T) {
	defer FakeOOM(3 << 30)()
	cmd, finish, err := Script(context.Background(), ScriptOpts{
		What: "test", Dir: t.TempDir(), Script: "true", Signal: syscall.SIGKILL, Grace: time.Second, MemGroup: "test",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
	if code, err := finish(nil); code != -1 || !errors.Is(err, ErrOOM) || err.Error() != Reason(3<<30) {
		t.Errorf("finish = %d, %v", code, err)
	}
}

func TestErrOOM(t *testing.T) {
	err := error(oomError(3 << 30))
	if !errors.Is(err, ErrOOM) || err.Error() != Reason(3<<30) {
		t.Errorf("oomError = %v", err)
	}
}
