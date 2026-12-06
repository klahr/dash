package gitops

import (
	"errors"
	"testing"
	"time"
)

// TestRunRetrying: git that failed reading its config is run again, up to
// len(configRetryDelays) more times; any other failure is not.
func TestRunRetrying(t *testing.T) {
	saved := configRetryDelays
	configRetryDelays = []time.Duration{time.Millisecond, time.Millisecond}
	t.Cleanup(func() { configRetryDelays = saved })

	const cfgErr = "fatal: unknown error occurred while reading the configuration files"
	failed := errors.New("exit status 128")
	ctx := testCtx(t)

	calls := 0
	err := RunRetrying(ctx, func() (string, error) {
		calls++
		if calls < 2 {
			return cfgErr, failed
		}
		return "", nil
	})
	if err != nil || calls != 2 {
		t.Fatalf("config read then ok: err %v after %d calls, want nil after 2", err, calls)
	}

	calls = 0
	err = RunRetrying(ctx, func() (string, error) { calls++; return cfgErr, failed })
	if !errors.Is(err, failed) || calls != 3 {
		t.Fatalf("config read always fails: err %v after %d calls, want the error after 3", err, calls)
	}

	calls = 0
	err = RunRetrying(ctx, func() (string, error) { calls++; return "fatal: bad revision", failed })
	if !errors.Is(err, failed) || calls != 1 {
		t.Fatalf("other failure: err %v after %d calls, want the error after 1", err, calls)
	}
}
