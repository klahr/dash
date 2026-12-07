package agent

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/klahr/dash/internal/gitops"
	"github.com/klahr/dash/internal/localrun"
	"github.com/klahr/dash/internal/model"
	"github.com/klahr/dash/internal/textutil"
)

// sandboxed is the command that runs bin with args: bin itself, or, with
// a sandbox command, sandbox[0] with the rest of sandbox, then bin and args.
func sandboxed(sandbox []string, bin string, args []string) (string, []string) {
	if len(sandbox) == 0 {
		return bin, args
	}
	return sandbox[0], append(append(slices.Clone(sandbox[1:]), bin), args...)
}

// gitGuard notes the state of a worktree's git metadata before a sandboxed
// run, to check after it that the run left it alone. Dash runs git in the
// worktree next, outside the sandbox: a run that pointed .git (or its
// commondir) elsewhere would choose the config, and so the commands, that
// git runs then.
type gitGuard struct {
	dir, state string
	on         bool
}

// guardGit starts a gitGuard on dir; it checks nothing unless sandboxed.
func guardGit(sandboxed bool, dir string) gitGuard {
	if !sandboxed {
		return gitGuard{}
	}
	return gitGuard{dir: dir, state: gitops.GitDirState(dir), on: true}
}

// changed says whether the git metadata changed since guardGit.
func (g gitGuard) changed() bool {
	return g.on && gitops.GitDirState(g.dir) != g.state
}

// gitChangedErr is the error of a run whose agent (who) changed the
// worktree's git metadata.
func gitChangedErr(who string) error {
	return fmt.Errorf("%s changed the worktree's git metadata (.git, commondir or config.worktree): Dash won't run git there", who)
}

// finishRun ends a run of agent who: with why, the run failed, it reports
// that and returns an error; without, it succeeded with last, its final text.
func finishRun(res ExecResult, who, why, last string, emit func(model.RunEvent)) (ExecResult, error) {
	if why != "" {
		res.Stop = "error"
		emit(model.RunEvent{Kind: "result", Text: "error: " + why, IsError: true})
		return res, fmt.Errorf("%s reported an error: %s", who, why)
	}
	res.Stop = "success"
	emit(model.RunEvent{Kind: "result", Text: last})
	return res, nil
}

// stderrTailLines is how many of an agent's last stderr lines an error keeps.
const stderrTailLines = 5

// stderrTail keeps an agent's last stderr lines, to add to an error. It is
// safe for use from several goroutines.
type stderrTail struct {
	mu    sync.Mutex
	lines []string
}

func (t *stderrTail) add(l string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.lines = append(t.lines, l)
	if len(t.lines) > stderrTailLines {
		t.lines = t.lines[1:]
	}
}

// get is a copy of the lines kept.
func (t *stderrTail) get() []string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return slices.Clone(t.lines)
}

// tail is the agent's last stderr lines, to add to an error.
func tail(lines []string) string {
	if len(lines) == 0 {
		return ""
	}
	return " (stderr: " + strings.Join(lines, "; ") + ")"
}

// sharedLogin is how an agent CLI signs in for work for another member
// than the runner's owner (ExecRequest.Shared): with the runner's API key
// only, never the owner's login.
type sharedLogin struct {
	// KeyEnv is the API key such a run must use. HomeEnv, if set, is the
	// variable that moves the CLI's config folder: such a run gets one of
	// its own.
	KeyEnv, HomeEnv string
	// LoginEnv are the variables that hold the runner owner's login: such
	// a run goes without them.
	LoginEnv []string
}

// key is the API key in KeyEnv, "" for none.
func (s sharedLogin) key() string {
	if s.KeyEnv == "" {
		return ""
	}
	return strings.TrimSpace(os.Getenv(s.KeyEnv))
}

// mustUseKey starts the error of a run for another member that can't sign
// in with the runner's API key in keyEnv.
func mustUseKey(keyEnv string) string {
	return "stopped: this run is for another member than the runner's owner, so it must use the runner's API key (" + keyEnv + ")"
}

// env is base, a whole environment, for work for another member: without
// LoginEnv, and with dir as the CLI's config folder (HomeEnv), which it
// makes. It fails, making nothing, when KeyEnv isn't set.
func (s sharedLogin) env(base []string, dir string) ([]string, error) {
	if s.key() == "" {
		return nil, errors.New(mustUseKey(s.KeyEnv) + ", which isn't set")
	}
	out := slices.DeleteFunc(slices.Clone(base), func(kv string) bool {
		k, _, _ := strings.Cut(kv, "=")
		return slices.Contains(s.LoginEnv, k) || s.HomeEnv != "" && k == s.HomeEnv
	})
	if s.HomeEnv == "" {
		return out, nil
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	return append(out, s.HomeEnv+"="+dir), nil
}

// agentStart is how to start an agent's process for a task run.
type agentStart struct {
	Bin  string
	Args []string
	// Env is the whole environment (see localrun.Environ); with a
	// sandbox, DASH_WORKTREE is added to it.
	Env     []string
	Sandbox []string
	// OnStderr, if set, also gets each non-blank stderr line.
	OnStderr func(string)
}

// agentProc is an agent's process in a task run: the caller reads Stdout
// to its end, then calls wait.
type agentProc struct {
	Stdout     io.Reader
	cmd        *exec.Cmd
	stderrDone chan struct{}
	tail       stderrTail
	git        gitGuard
}

// startAgent starts an agent for req, in the worktree (req.Dir), with the
// prompt on its stdin, in its own process group so that ending ctx stops
// it and everything it spawned. It runs it in s.Sandbox, if set. Each
// non-blank stderr line goes to emit, and the last few are kept for wait.
func startAgent(ctx context.Context, s agentStart, req ExecRequest, emit func(model.RunEvent)) (*agentProc, error) {
	if err := checkLocal(); err != nil {
		return nil, err
	}
	name, args := sandboxed(s.Sandbox, s.Bin, s.Args)
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = req.Dir
	cmd.Env = agentEnv(s.Env, s.Sandbox, req.Dir)
	cmd.Stdin = strings.NewReader(req.Prompt)
	p := &agentProc{cmd: cmd, stderrDone: make(chan struct{}), git: guardGit(len(s.Sandbox) > 0, req.Dir)}
	stdout, stderr, err := startGroup(cmd, req.Contain)
	if err != nil {
		return nil, err
	}
	p.Stdout = stdout
	sink := stderrSink(&p.tail, emit, s.OnStderr)
	go func() {
		defer close(p.stderrDone)
		sink(stderr)
	}()
	return p, nil
}

// agentEnv is env, the whole environment of an agent run in dir, with
// DASH_WORKTREE=dir added when it runs in a sandbox.
func agentEnv(env []string, sandbox []string, dir string) []string {
	if len(sandbox) == 0 {
		return env
	}
	return append(slices.Clip(env), "DASH_WORKTREE="+dir)
}

// startGroup starts an agent's cmd in its own process group (SIGTERM, then
// a kill 10s later) and returns pipes for its stdout and stderr. contain,
// if set, puts it in a cgroup too (ExecRequest.Contain). Set cmd.Stdin, or
// take its pipe, first.
func startGroup(cmd *exec.Cmd, contain func(*exec.Cmd)) (stdout, stderr io.ReadCloser, err error) {
	localrun.Group(cmd, syscall.SIGTERM, 10*time.Second)
	if contain != nil {
		contain(cmd)
	}
	if stdout, err = cmd.StdoutPipe(); err != nil {
		return nil, nil, err
	}
	if stderr, err = cmd.StderrPipe(); err != nil {
		return nil, nil, err
	}
	if err := localrun.Start(cmd); err != nil {
		return nil, nil, fmt.Errorf("start %s: %w", cmd.Args[0], err)
	}
	return stdout, stderr, nil
}

// stderrSink is what reads an agent's stderr in a task run: each non-blank
// line goes to tail, to onLine, if set, and to emit as a "stderr: " status;
// at the end, emit gets how many overlong lines were skipped, if any.
func stderrSink(tail *stderrTail, emit func(model.RunEvent), onLine func(string)) func(io.Reader) {
	return func(r io.Reader) {
		n := pumpLines(r, func(l string) {
			if strings.TrimSpace(l) == "" {
				return
			}
			tail.add(l)
			if onLine != nil {
				onLine(l)
			}
			emit(model.RunEvent{Kind: "status", Text: "stderr: " + l})
		})
		if n > 0 {
			emit(model.RunEvent{Kind: "status", Text: skippedLines(n, "stderr")})
		}
	}
}

// runBrief runs bin with args briefly, for a one-shot prompt: in a
// temporary directory, with stdin as its input, for at most timeout (0: as
// long as ctx), in its own process group so that it doesn't wait on a
// grandchild holding its output. It returns the output, trimmed; a failure
// says the last line the CLI wrote to stderr.
func runBrief(ctx context.Context, bin string, args []string, stdin string, timeout time.Duration) (string, error) {
	if err := checkLocal(); err != nil {
		return "", err
	}
	if timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Dir = os.TempDir()
	cmd.Env = localrun.Environ()
	cmd.Stdin = strings.NewReader(stdin)
	var stderr strings.Builder
	cmd.Stderr = &stderr
	localrun.Group(cmd, syscall.SIGKILL, 5*time.Second)
	var stdout strings.Builder
	cmd.Stdout = &stdout
	err := localrun.Run(cmd)
	out := stdout.String()
	localrun.Reap(cmd)
	if err != nil && ctx.Err() == nil {
		if last := textutil.LastLine(stderr.String()); last != "" {
			err = fmt.Errorf("%w: %s", err, last)
		}
		return out, fmt.Errorf("%s: %w", filepath.Base(bin), err)
	}
	return strings.TrimSpace(out), err
}

// wait waits for the agent to exit, after its stderr is read, and reaps
// its process group. It returns the agent's last stderr lines, whether a
// sandboxed run changed the worktree's git metadata, and how the process
// exited.
func (p *agentProc) wait() (stderrTail []string, gitChanged bool, waitErr error) {
	<-p.stderrDone
	waitErr = p.cmd.Wait()
	localrun.Reap(p.cmd)
	return p.tail.get(), p.git.changed(), waitErr
}
