package agent

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/klahr/dash/internal/gitops"
	"github.com/klahr/dash/internal/localrun"
	"github.com/klahr/dash/internal/model"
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
// it and everything it spawned. It runs it in s.Sandbox, if set, and
// makes the member's config folder (req.Shared), if set. Each non-blank
// stderr line goes to emit, and the last few are kept for wait.
func startAgent(ctx context.Context, s agentStart, req ExecRequest, emit func(model.RunEvent)) (*agentProc, error) {
	if err := checkLocal(); err != nil {
		return nil, err
	}
	if req.Shared != "" {
		if err := os.MkdirAll(req.Shared, 0o700); err != nil {
			return nil, err
		}
	}
	name, args := sandboxed(s.Sandbox, s.Bin, s.Args)
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = req.Dir
	cmd.Env = s.Env
	if len(s.Sandbox) > 0 {
		cmd.Env = append(slices.Clip(cmd.Env), "DASH_WORKTREE="+req.Dir)
	}
	p := &agentProc{cmd: cmd, stderrDone: make(chan struct{}), git: guardGit(len(s.Sandbox) > 0, req.Dir)}
	cmd.Stdin = strings.NewReader(req.Prompt)
	localrun.Group(cmd, syscall.SIGTERM, 10*time.Second)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("start %s: %w", name, err)
	}
	p.Stdout = stdout
	go func() {
		defer close(p.stderrDone)
		n := pumpLines(stderr, func(l string) {
			if strings.TrimSpace(l) == "" {
				return
			}
			p.tail.add(l)
			if s.OnStderr != nil {
				s.OnStderr(l)
			}
			emit(model.RunEvent{Kind: "status", Text: "stderr: " + l})
		})
		if n > 0 {
			emit(model.RunEvent{Kind: "status", Text: skippedLines(n, "stderr")})
		}
	}()
	return p, nil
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
