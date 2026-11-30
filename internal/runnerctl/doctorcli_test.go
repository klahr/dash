package runnerctl

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
)

// doctorCLI is a test CLI on Linux whose gh isn't logged in and whose dash
// has claude-bwrap beside it: the doctor finds two things to fix. The
// terminal answers answers; ran collects the fixes run.
func doctorCLI(t *testing.T, answers string) (tc *testCLI, hubURL string, term *bytes.Buffer, ran *[]string) {
	t.Helper()
	t.Setenv(SandboxEnv, "")
	tc = newTestCLI(t)
	tc.Preflight.GOOS = "linux"
	out := tc.Preflight.Output
	tc.Preflight.Output = func(ctx context.Context, name string, args ...string) ([]byte, error) {
		if strings.HasSuffix(name, "gh") {
			return nil, errors.New("exit status 1")
		}
		return out(ctx, name, args...)
	}
	bin := binWith(t, "claude-bwrap")
	tc.Executable = func() (string, error) { return bin, nil }
	term = &bytes.Buffer{}
	tc.Terminal = func() (io.Reader, io.Writer, func(), error) {
		return strings.NewReader(answers), term, func() {}, nil
	}
	ran = new([]string)
	tc.RunFix = func(_ context.Context, fix, b string, _ io.Reader, _, _ io.Writer) error {
		if b != bin {
			t.Errorf("fix run with dash %s, want %s", b, bin)
		}
		*ran = append(*ran, fix)
		return nil
	}
	hub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"version":"v1.2.3"}`)
	}))
	t.Cleanup(hub.Close)
	return tc, hub.URL, term, ran
}

// Setup ends with what the runner would lose, each with its fix; with
// --fix it asks about each on the terminal and runs those said yes to.
func TestSetupOffersTheDoctorsFixes(t *testing.T) {
	tc, hub, term, ran := doctorCLI(t, "n\ny\n")
	if code := tc.Main(context.Background(), "setup", []string{"--server", hub, "--code", "ABCD-EFGH", "--fix"}); code != 0 {
		t.Fatalf("setup exited %d", code)
	}
	out := tc.out.String()
	for _, want := range []string{"Optional", "[warn] gh", "→ gh auth login", "[warn] sandbox", "Check again with: dash runner doctor"} {
		if !strings.Contains(out, want) {
			t.Errorf("setup output lacks %q", want)
		}
	}
	if _, optional, _ := strings.Cut(out, "Optional"); strings.Contains(optional, "chrome") || strings.Contains(optional, "[ok  ]") {
		t.Errorf("setup lists checks that passed:\n%s", out)
	}
	if q := term.String(); strings.Count(q, "Run it now? [y/N]") != 2 || !strings.Contains(q, "gh auth login") {
		t.Errorf("asked:\n%s", q)
	}
	if len(*ran) != 1 || !strings.Contains((*ran)[0], "DASH_CLAUDE_SANDBOX=") {
		t.Errorf("ran %q, want only the sandbox's fix", *ran)
	}
}

// Without --fix, or without a terminal, setup only says how to fix.
func TestSetupWithoutFixOnlySays(t *testing.T) {
	tc, hub, term, ran := doctorCLI(t, "y\ny\n")
	if code := tc.Main(context.Background(), "setup", []string{"--server", hub, "--code", "ABCD-EFGH"}); code != 0 {
		t.Fatalf("setup exited %d", code)
	}
	if !strings.Contains(tc.out.String(), "dash runner doctor --fix") || term.Len() != 0 || len(*ran) != 0 {
		t.Errorf("without --fix: asked %q, ran %q\n%s", term.String(), *ran, tc.out.String())
	}
	tc.Terminal = func() (io.Reader, io.Writer, func(), error) { return nil, nil, nil, errors.New("no tty") }
	tc.out.Reset()
	if code := tc.Main(context.Background(), "setup", []string{"--server", hub, "--fix"}); code != 0 {
		t.Fatalf("setup exited %d", code)
	}
	if !strings.Contains(tc.out.String(), "No terminal to ask on") || len(*ran) != 0 {
		t.Errorf("without a terminal: ran %q\n%s", *ran, tc.out.String())
	}
}

// `dash runner doctor` shows every check; --fix offers the fixes.
func TestDoctorCommand(t *testing.T) {
	tc, hub, _, ran := doctorCLI(t, "y\nn\n")
	ctx := context.Background()
	if code := tc.Main(ctx, "doctor", nil); code == 0 || !strings.Contains(tc.out.String(), "not registered") {
		t.Errorf("doctor before setup: %d\n%s", code, tc.out.String())
	}
	if code := tc.Main(ctx, "setup", []string{"--server", hub, "--code", "ABCD-EFGH"}); code != 0 {
		t.Fatalf("setup exited %d", code)
	}
	tc.out.Reset()
	if code := tc.Main(ctx, "doctor", nil); code != 0 {
		t.Fatalf("doctor exited %d", code)
	}
	out := tc.out.String()
	for _, want := range []string{"Linux", "[ok  ] git", "[ok  ] hub", "[warn] gh", "[warn] sandbox", "dash runner doctor --fix"} {
		if !strings.Contains(out, want) {
			t.Errorf("doctor output lacks %q:\n%s", want, out)
		}
	}
	if code := tc.Main(ctx, "doctor", []string{"--fix"}); code != 0 {
		t.Fatalf("doctor --fix exited %d", code)
	}
	if !slices.Equal(*ran, []string{"gh auth login"}) {
		t.Errorf("ran %q, want gh's fix", *ran)
	}
}
