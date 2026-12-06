// Package gitops wraps the host's git and gh binaries. Every command is
// broadcast as a git.op event so the dashboard can show live git activity.
package gitops

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/klahr/dash/internal/localrun"
	"github.com/klahr/dash/internal/model"
	"github.com/klahr/dash/internal/textutil"
)

type Publisher interface{ Publish(model.Event) }

type Git struct {
	pub Publisher
	// SignCommits keeps the user's commit.gpgsign setting for commits Dash
	// makes. Off by default: a headless server cannot answer a pinentry
	// prompt, so signing would hang until it times out.
	SignCommits bool
	GhBin       string // GitHub CLI; default "gh"
	// WorktreeRoots hold Dash's worktrees, as <root>/<project>/<name>, and
	// RepoOf finds a project's repository: git and gh in such a worktree
	// run with its git folder pinned (see PinnedEnv), not the one its .git
	// file names, which Claude could have rewritten.
	WorktreeRoots []string
	RepoOf        func(projectID string) (repo string, ok bool)

	// limits are GitHub's rate limits on this computer's gh (see
	// ratelimit.go); writeMu and lastWrite space out its writes.
	limits    RateLimits
	writeMu   sync.Mutex
	lastWrite time.Time
}

func New(pub Publisher) *Git { return &Git{pub: pub} }

// CmdError carries combined output of a failed command.
type CmdError struct {
	Args   []string
	Output string
	Err    error
}

func (e *CmdError) Error() string {
	return fmt.Sprintf("%s: %v: %s", strings.Join(e.Args, " "), e.Err, strings.TrimSpace(e.Output))
}
func (e *CmdError) Unwrap() error { return e.Err }

// gistMarkers start the lines in git's output that say what went wrong.
var gistMarkers = []string{"fatal: ", "error: ", "! ["}

// Gist is the most telling line of a git or gh failure, for the UI: a
// GitHub rate limit (with when the pause ends), else the first line with "fatal: ", "error: " or "! [" (from the marker on), else
// the last line of the command's output. An error that isn't a CmdError
// gives its first marked line, else its first line.
func Gist(err error) string {
	if err == nil {
		return ""
	}
	if rl, ok := AsRateLimit(err); ok {
		return rl.Error()
	}
	var ce *CmdError
	if errors.As(err, &ce) {
		if l, ok := markedLine(ce.Output); ok {
			return l
		}
		if l := textutil.LastLine(ce.Output); l != "" {
			return l
		}
	}
	msg := err.Error()
	if l, ok := markedLine(msg); ok {
		return l
	}
	return textutil.FirstLine(msg)
}

// markedLine is the first line of s holding one of gistMarkers, from the marker on.
func markedLine(s string) (string, bool) {
	for l := range strings.SplitSeq(s, "\n") {
		for _, m := range gistMarkers {
			if i := strings.Index(l, m); i >= 0 {
				return strings.TrimSpace(l[i:]), true
			}
		}
	}
	return "", false
}

// run executes a command; publish=false keeps routine polling out of the
// activity feed. Its output is limited to MaxOutput and trimmed.
func (g *Git) run(ctx context.Context, publish bool, projectID, dir, bin string, args ...string) (string, error) {
	return g.exec(ctx, runOpts{publish: publish}, projectID, dir, bin, args...)
}

// runOpts says how exec runs a command. The zero value is run's: not
// published, no extra env, no stdin, output limited to MaxOutput, trimmed.
type runOpts struct {
	publish bool     // show the command in the activity feed
	env     []string // added to the command's environment
	stdin   []byte   // fed to the command (nil for none)
	limit   int      // most bytes of output kept; 0 means MaxOutput
	cut     bool     // past limit, return the output so far with a closing note instead of failing with ErrOutputTooLarge
	raw     bool     // keep stderr apart: stdout is returned untrimmed, stderr only goes into the error
}

// MaxOutput is the most output (stdout and stderr together) Dash keeps from
// one git or gh command; a command that prints more fails with
// ErrOutputTooLarge rather than filling memory.
const MaxOutput = 64 << 20

// MaxPatch is the most of a patch (Diff, Show, CommitFileDiff) Dash keeps:
// a longer one is cut there and ends with a line saying so. A task that
// touches lockfiles or generated code can make a patch of hundreds of MB,
// which no browser shows and every view would hold in memory.
const MaxPatch = 4 << 20

// ErrOutputTooLarge is a command that printed more than MaxOutput.
var ErrOutputTooLarge = errors.New("command output too large")

// ErrOutputLimit is the error a LimitedBuffer's Write returns past its
// limit. It stops whoever copies a command's output into the buffer; the
// pipe then closes and the command ends.
var ErrOutputLimit = errors.New("output limit reached")

// LimitedBuffer keeps the first Max bytes written to it. A write past Max
// keeps what fits, marks it Full and fails with ErrOutputLimit.
type LimitedBuffer struct {
	Max  int
	buf  bytes.Buffer
	full bool // more than Max was written
}

func (b *LimitedBuffer) Write(p []byte) (int, error) {
	if room := b.Max - b.buf.Len(); len(p) > room {
		b.buf.Write(p[:max(room, 0)])
		b.full = true
		return max(room, 0), ErrOutputLimit
	}
	return b.buf.Write(p)
}

// String is what the buffer kept.
func (b *LimitedBuffer) String() string { return b.buf.String() }

// Full reports whether more than Max bytes were written, so some were dropped.
func (b *LimitedBuffer) Full() bool { return b.full }

// runPatch runs git for a patch: its output is cut at MaxPatch, with a line
// saying so at the end, instead of failing.
func (g *Git) runPatch(ctx context.Context, publish bool, projectID, dir string, args ...string) (string, error) {
	return g.exec(ctx, runOpts{publish: publish, limit: MaxPatch, cut: true}, projectID, dir, "git", args...)
}

// gitList runs git for a -z list (of paths, for nameList): only stdout is
// returned, as git wrote it, so a path's leading or trailing spaces stay and
// a warning on stderr doesn't end up in the list. Its output is limited to
// MaxOutput.
func (g *Git) gitList(ctx context.Context, env []string, projectID, dir string, args ...string) (string, error) {
	return g.exec(ctx, runOpts{env: env, raw: true}, projectID, dir, "git", args...)
}

// exec runs a command as o says, keeping at most o.limit bytes of its output
// (stdout and stderr together, unless o.raw). Past that, the command is
// stopped and, with o.cut, the output so far is returned with a closing note;
// without it, the run fails with ErrOutputTooLarge.
func (g *Git) exec(ctx context.Context, o runOpts, projectID, dir, bin string, args ...string) (string, error) {
	args = stripNUL(args)
	limit := o.limit
	if limit <= 0 {
		limit = MaxOutput
	}
	var out, errb *LimitedBuffer
	err := RunRetrying(ctx, func() (string, error) {
		out = &LimitedBuffer{Max: limit}
		errb = out
		if o.raw {
			errb = &LimitedBuffer{Max: MaxOutput}
		}
		err := g.runTo(ctx, o.publish, o.env, o.stdin, out, errb, func(err error) error {
			if out.full || errb.full {
				// The command was stopped because its output was cut, not because
				// of what it did.
				err = nil
				if !o.cut {
					err = fmt.Errorf("%s %s: %w (over %d MiB)", bin, strings.Join(args, " "), ErrOutputTooLarge, limit>>20)
				}
			}
			return err
		}, projectID, dir, bin, args...)
		if out.full || errb.full || bin != "git" {
			return "", err // not a config read to retry
		}
		return errb.buf.String(), err
	})
	switch {
	case (out.full || errb.full) && !o.cut:
		return "", err // not the output: it's cut, and an error message would carry all of it
	case out.full:
		return strings.TrimRight(out.buf.String(), "\n") + fmt.Sprintf("\n\n[… cut here: the rest is over %d MiB and isn't shown]", limit>>20), nil
	case err != nil:
		s := errb.buf.String()
		return out.buf.String(), &CmdError{Args: append([]string{bin}, args...), Output: s, Err: err}
	case o.raw:
		return out.buf.String(), nil
	}
	return strings.TrimSpace(out.buf.String()), nil
}

// configRetryDelays are the waits before running git again after it failed
// to read its configuration (see configReadFailed).
var configRetryDelays = []time.Duration{50 * time.Millisecond, 150 * time.Millisecond, 400 * time.Millisecond, time.Second}

// RunRetrying calls run, which runs git once and returns what git wrote to
// stderr with its error. While git failed reading its configuration (see
// configReadFailed), it waits and calls run again, up to
// len(configRetryDelays) more times or until ctx ends. It returns run's last
// error. Every git Dash runs goes through here, since a git that has only
// read its config can safely run again.
func RunRetrying(ctx context.Context, run func() (stderr string, err error)) error {
	for attempt := 0; ; attempt++ {
		stderr, err := run()
		if err == nil || attempt >= len(configRetryDelays) || !configReadFailed(stderr) {
			return err
		}
		select {
		case <-ctx.Done():
			return err
		case <-time.After(configRetryDelays[attempt]):
		}
	}
}

// configReadFailed reports whether git died reading its config files. On
// Windows that is a race, not a broken repository: while another git process
// in the same repository renames config.lock over .git/config (git branch -D,
// git worktree add -b, git config), opening the file fails with "Permission
// denied". Git reads its config as it starts, before it changes anything, so
// running it again is safe.
func configReadFailed(out string) bool {
	return strings.Contains(out, "unknown error occurred while reading the configuration files")
}

// runTo runs a command with its stdout and stderr written to the given
// writers, which may be the same. settle, if set, turns the command's error
// into the run's before it is reported.
func (g *Git) runTo(ctx context.Context, publish bool, env []string, stdin []byte, stdout, stderr io.Writer, settle func(error) error, projectID, dir, bin string, args ...string) error {
	start := time.Now()
	args = stripNUL(args)
	cmd, err := g.command(ctx, dir, env, bin, args...)
	if err != nil {
		return err
	}
	if stdin != nil {
		cmd.Stdin = bytes.NewReader(stdin)
	}
	cmd.Stdout, cmd.Stderr = stdout, stderr
	err = cmd.Run()
	if settle != nil {
		err = settle(err)
	}
	if g.pub != nil && publish {
		g.pub.Publish(model.Event{Type: model.EvGitOp, ProjectID: projectID, Time: time.Now(), Data: map[string]any{
			"cmd": bin + " " + strings.Join(args, " "), "dir": dir, "ok": err == nil,
			"ms": time.Since(start).Milliseconds(),
		}})
	}
	return err
}

// BareCommand prepares git to run in dir with the hardening every git Dash
// runs gets (see hardened), but nothing tied to a Git: no worktree pinning
// and no gh credential helper. env is the whole environment git starts from;
// nil means localrun.Environ().
func BareCommand(ctx context.Context, dir string, env []string, args ...string) (*exec.Cmd, error) {
	if env == nil {
		env = localrun.Environ()
	}
	return hardened(ctx, localrun.Git, dir, env, "git", args...)
}

// hardened prepares bin (git, or gh, which runs git) to run in dir, from
// environment env: only in a dir that passes CheckGitDir, with NUL-free args,
// no prompts, safeConfig, and a bounded wait once ctx ends. Every git and gh
// Dash runs goes through here.
func hardened(ctx context.Context, tool, dir string, env []string, bin string, args ...string) (*exec.Cmd, error) {
	if err := CheckGitDir(dir); err != nil {
		return nil, err
	}
	cmd, err := localrun.Command(ctx, tool, bin, stripNUL(args)...)
	if err != nil {
		return nil, err
	}
	cmd.Dir = dir
	cmd.Env = gitConfigEnv(slices.Concat(env, []string{"GIT_TERMINAL_PROMPT=0"}), safeConfig...)
	// When ctx ends, git is killed but a child it started (ssh) may keep the
	// output pipe open; don't wait for it forever.
	cmd.WaitDelay = 5 * time.Second
	return cmd, nil
}

// command prepares bin (git or gh) to run in dir with env added: hardened,
// then pinned to its worktree's repository, with gh as git's credential
// helper for GitHub.
func (g *Git) command(ctx context.Context, dir string, env []string, bin string, args ...string) (*exec.Cmd, error) {
	tool := localrun.Git
	if bin == g.ghBin() {
		tool = localrun.Gh
	}
	// gh runs git too (pr create, checkout): both are hardened.
	cmd, err := hardened(ctx, tool, dir, slices.Concat(localrun.Environ("GH_PROMPT_DISABLED=1"), env), bin, args...)
	if err != nil {
		return nil, err
	}
	if dir != "" {
		pin, err := g.PinnedEnv(dir)
		if err != nil {
			return nil, err
		}
		cmd.Env = append(cmd.Env, pin...) // last, so they win
	}
	if tool == localrun.Git {
		if abs, ok := ghPaths.find(g.ghBin()); ok {
			cmd.Env = ghCredentialEnv(cmd.Env, abs)
		}
	}
	return cmd, nil
}

// ghCredentialEnv adds gh (at the absolute path gh) as a credential helper
// for https://github.com to env, for this git command only: neither
// `gh auth setup-git` nor ~/.gitconfig is needed or touched. git reads it
// after its config files, so the user's own helpers are still asked first.
// Clone, fetch and push (and gh's own git) all run through command, so all
// get it.
func ghCredentialEnv(env []string, gh string) []string {
	return gitConfigEnv(env, "credential.https://github.com.helper", "!"+shellQuote(gh)+" auth git-credential")
}

// ghPathTTL is how long a found (or missing) gh is trusted before PATH is
// searched again, so installing or removing gh while Dash runs is noticed.
const ghPathTTL = 30 * time.Second

// ghPaths caches where gh is, for command: every git command adds gh as a
// credential helper, and searching PATH for it each time is slow on Windows
// (a stat for every PATH entry and PATHEXT extension), which the tests
// running git thousands of times felt most.
var ghPaths ghPathCache

// ghPathCache maps a gh binary name to its absolute path. An entry is keyed
// by the name, PATH, PATHEXT and the working directory, all of which change
// what LookPath finds, so a test that puts a fake gh first in PATH gets it.
type ghPathCache struct {
	mu      sync.Mutex
	entries map[ghPathKey]ghPathEntry
	now     func() time.Time // time.Now when nil; tests set it
}

type ghPathKey struct{ bin, path, pathext, wd string }

type ghPathEntry struct {
	abs   string
	ok    bool
	found time.Time
}

// find is gh's absolute path (bin looked up in PATH, as exec.LookPath does),
// or false when it isn't there.
func (c *ghPathCache) find(bin string) (string, bool) {
	wd, _ := os.Getwd()
	key := ghPathKey{bin, os.Getenv("PATH"), os.Getenv("PATHEXT"), wd}
	now := time.Now
	if c.now != nil {
		now = c.now
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if e, hit := c.entries[key]; hit && now().Sub(e.found) < ghPathTTL {
		return e.abs, e.ok
	}
	var e ghPathEntry
	if gh, err := exec.LookPath(bin); err == nil {
		if abs, err := filepath.Abs(gh); err == nil {
			e.abs, e.ok = abs, true
		}
	}
	e.found = now()
	if c.entries == nil || len(c.entries) >= 64 {
		c.entries = map[ghPathKey]ghPathEntry{} // tests make many PATHs; don't keep them all
	}
	c.entries[key] = e
	return e.abs, e.ok
}

// gitConfigEnv adds config to env as GIT_CONFIG_KEY_n/VALUE_n pairs (kv is
// key, value, key, value…) after env's own GIT_CONFIG_COUNT entries, which
// it keeps. git treats these like -c options.
func gitConfigEnv(env []string, kv ...string) []string {
	n := 0
	out := make([]string, 0, len(env)+1+len(kv))
	for _, e := range env {
		if v, ok := strings.CutPrefix(e, "GIT_CONFIG_COUNT="); ok {
			n = 0 // the last one is what git sees
			if c, err := strconv.Atoi(strings.TrimSpace(v)); err == nil && c > 0 {
				n = c
			}
			continue // replaced below
		}
		out = append(out, e)
	}
	out = append(out, "GIT_CONFIG_COUNT="+strconv.Itoa(n+len(kv)/2))
	for i := 0; i+1 < len(kv); i += 2 {
		out = append(out,
			fmt.Sprintf("GIT_CONFIG_KEY_%d=%s", n+i/2, kv[i]),
			fmt.Sprintf("GIT_CONFIG_VALUE_%d=%s", n+i/2, kv[i+1]))
	}
	return out
}

// shellQuote quotes s for sh, which runs a "!…" credential helper.
func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// stripNUL drops NUL bytes from args: no program can receive one (exec fails
// with "invalid argument"), and a stray one pasted into a task's prompt would
// otherwise make every commit, tag or PR carrying that prompt fail.
func stripNUL(args []string) []string {
	var out []string
	for i, a := range args {
		if strings.IndexByte(a, 0) < 0 {
			continue
		}
		if out == nil {
			out = append([]string(nil), args...)
		}
		out[i] = strings.ReplaceAll(a, "\x00", "")
	}
	if out == nil {
		return args
	}
	return out
}

func (g *Git) gh(ctx context.Context, projectID, dir string, args ...string) (string, error) {
	return g.ghRun(ctx, true, projectID, dir, args...)
}

// ghQuiet runs gh without an activity event (status polling).
func (g *Git) ghQuiet(ctx context.Context, projectID, dir string, args ...string) (string, error) {
	return g.ghRun(ctx, false, projectID, dir, args...)
}

// ghRun runs gh. Writes to GitHub run one after another, WriteGap apart;
// a call GitHub rate limited fails with a *RateLimitError, and pauses this
// computer's GitHub polls (see RateLimits).
func (g *Git) ghRun(ctx context.Context, publish bool, projectID, dir string, args ...string) (string, error) {
	if isWrite(args) {
		defer g.spaceWrites(ctx)()
	}
	started := g.limits.now()
	out, err := g.run(ctx, publish, projectID, dir, g.ghBin(), args...)
	return out, g.noteRateLimit(ctx, started, err)
}

// HasGh reports whether the GitHub CLI is installed here: without it Dash
// can't open (or merge) pull requests.
func (g *Git) HasGh() bool {
	_, err := exec.LookPath(g.ghBin())
	return err == nil
}

func (g *Git) ghBin() string {
	if g.GhBin == "" {
		return "gh"
	}
	return g.GhBin
}

// worktreeLocks serializes `git worktree` commands per repository: git reads
// every .git/worktrees entry while adding one and fails ("failed to read
// .../commondir") on an entry another add or remove has half written.
var worktreeLocks sync.Map // repo dir -> *sync.Mutex

func (g *Git) git(ctx context.Context, projectID, dir string, args ...string) (string, error) {
	return g.gitRun(ctx, true, projectID, dir, args...)
}

// gitQuiet runs git without an activity event (status polling, lookups).
func (g *Git) gitQuiet(ctx context.Context, projectID, dir string, args ...string) (string, error) {
	return g.gitRun(ctx, false, projectID, dir, args...)
}

// gitRun runs git, one `git worktree` command per repository at a time.
func (g *Git) gitRun(ctx context.Context, publish bool, projectID, dir string, args ...string) (string, error) {
	if len(args) > 0 && args[0] == "worktree" {
		key := dir
		if abs, err := filepath.Abs(dir); err == nil {
			key = abs
		}
		mu, _ := worktreeLocks.LoadOrStore(key, &sync.Mutex{})
		mu.(*sync.Mutex).Lock()
		defer mu.(*sync.Mutex).Unlock()
	}
	return g.run(ctx, publish, projectID, dir, "git", args...)
}

// InitRepo makes sure path is a repository with at least one commit
// (worktrees need a commit to branch from). Existing history is untouched.
// A repository with no commits (a new one, or the clone of an empty
// remote) gets an empty first commit on branch, whatever this computer's
// init.defaultBranch.
func (g *Git) InitRepo(ctx context.Context, projectID, path, branch string) error {
	_, err := g.SeedRepo(ctx, projectID, path, branch)
	return err
}

// SeedRepo is InitRepo, and reports whether it made the first commit.
func (g *Git) SeedRepo(ctx context.Context, projectID, path, branch string) (seeded bool, err error) {
	if copied, err := g.copyRepoTemplate(ctx, path, branch); copied || err != nil {
		return copied, err // tests only (UseRepoTemplateInTests)
	}
	return g.seedRepo(ctx, projectID, path, branch)
}

func (g *Git) seedRepo(ctx context.Context, projectID, path, branch string) (seeded bool, err error) {
	if err := os.MkdirAll(path, 0o755); err != nil {
		return false, err
	}
	if !g.isRepoRoot(ctx, projectID, path) {
		if _, err := g.git(ctx, projectID, path, "init", "-b", branch); err != nil {
			return false, err
		}
	}
	if _, err := g.git(ctx, projectID, path, "rev-parse", "--verify", "HEAD"); err == nil {
		return false, nil
	}
	// An empty clone's HEAD is whatever init.defaultBranch says here
	// (master when it is unset), not the project's branch.
	if branch != "" {
		if _, err := g.git(ctx, projectID, path, "check-ref-format", "--branch", branch); err != nil {
			return false, fmt.Errorf("%q isn't a branch name: %w", branch, err)
		}
		if _, err := g.git(ctx, projectID, path, "symbolic-ref", "HEAD", "refs/heads/"+branch); err != nil {
			return false, err
		}
	}
	if _, err := g.git(ctx, projectID, path, g.committing(ctx, path, "commit", "--allow-empty", "-m", "Initial commit (Dash)")...); err != nil {
		return false, err
	}
	return true, nil
}

// isRepoRoot reports whether path is a repository of its own: the top of a
// work tree, or a bare repository. A folder merely inside another
// repository (a home folder kept as a dotfiles repo, say) is not: git would
// find the enclosing one from it.
func (g *Git) isRepoRoot(ctx context.Context, projectID, path string) bool {
	abs, err := filepath.Abs(path)
	if err != nil {
		return false
	}
	if top, err := g.git(ctx, projectID, abs, "rev-parse", "--show-toplevel"); err == nil && top != "" {
		return samePath(top, abs)
	}
	if bare, err := g.git(ctx, projectID, abs, "rev-parse", "--is-bare-repository"); err != nil || bare != "true" {
		return false
	}
	dir, err := g.git(ctx, projectID, abs, "rev-parse", "--absolute-git-dir")
	return err == nil && samePath(dir, abs)
}

// PushUpstream pushes branch to origin and makes origin's its upstream:
// what InitRepo seeded in an empty clone.
func (g *Git) PushUpstream(ctx context.Context, projectID, repo, branch string) error {
	_, err := g.git(ctx, projectID, repo, "push", "-u", "origin", "refs/heads/"+branch+":refs/heads/"+branch)
	return err
}

// committing prefixes args for commands that create commits: it disables
// signing (unless SignCommits) and supplies a fallback identity when none is
// configured, so Dash works unattended and on a fresh machine.
func (g *Git) committing(ctx context.Context, dir string, args ...string) []string {
	var pre []string
	if !g.SignCommits {
		pre = append(pre, "-c", "commit.gpgsign=false")
	}
	if out, err := g.git(ctx, "", dir, "config", "user.email"); err != nil || out == "" {
		pre = append(pre, "-c", "user.name=Dash", "-c", "user.email=dash@localhost")
	}
	return append(pre, args...)
}

func (g *Git) Head(ctx context.Context, projectID, dir, ref string) (string, error) {
	return g.git(ctx, projectID, dir, "rev-parse", ref)
}

// AddWorktree creates (or reuses, if it already exists) a worktree on a new branch.
func (g *Git) AddWorktree(ctx context.Context, projectID, repo string, wt model.Worktree) error {
	if _, err := os.Stat(wt.Path); err == nil {
		return nil
	}
	_, err := g.git(ctx, projectID, repo, "worktree", "add", "-b", wt.Branch, wt.Path, wt.BaseCommit)
	return err
}

// RepairWorktrees runs git worktree repair in repo, a checkout just moved
// to a new folder: each linked worktree's .git file then points to repo's
// new place again. paths are worktrees that moved too (none if only repo did).
func (g *Git) RepairWorktrees(ctx context.Context, projectID, repo string, paths ...string) error {
	_, err := g.git(ctx, projectID, repo, append([]string{"worktree", "repair"}, paths...)...)
	return err
}

// WorktreePaths are the folders of repo's linked worktrees (not repo's own),
// as git has them.
func (g *Git) WorktreePaths(ctx context.Context, projectID, repo string) ([]string, error) {
	out, err := g.git(ctx, projectID, repo, "worktree", "list", "--porcelain")
	if err != nil {
		return nil, err
	}
	var paths []string
	for i, line := range strings.Split(out, "\n") {
		if p, ok := strings.CutPrefix(line, "worktree "); ok && i > 0 {
			paths = append(paths, p)
		}
	}
	return paths, nil
}

// RemoveWorktree deletes the worktree directory and its branch.
func (g *Git) RemoveWorktree(ctx context.Context, projectID, repo string, wt model.Worktree) error {
	if _, err := g.git(ctx, projectID, repo, "worktree", "remove", "--force", wt.Path); err != nil {
		// Directory may already be gone; prune stale metadata and carry on.
		_, _ = g.git(ctx, projectID, repo, "worktree", "prune")
	}
	_, err := g.git(ctx, projectID, repo, "branch", "-D", wt.Branch)
	return err
}

// CommitAll stages everything in dir and commits it. Returns false if there
// was nothing to commit.
func (g *Git) CommitAll(ctx context.Context, projectID, dir, msg string) (bool, error) {
	if _, err := g.git(ctx, projectID, dir, "add", "-A"); err != nil {
		return false, err
	}
	status, err := g.git(ctx, projectID, dir, "status", "--porcelain")
	if err != nil {
		return false, err
	}
	// A merge in progress must be concluded even when the resolution matches HEAD.
	_, mergeErr := g.git(ctx, projectID, dir, "rev-parse", "-q", "--verify", "MERGE_HEAD")
	if status == "" && mergeErr != nil {
		return false, nil
	}
	_, err = g.git(ctx, projectID, dir, g.committing(ctx, dir, "commit", "-m", msg)...)
	return err == nil, err
}

// Diff returns the patch a branch introduces relative to its merge base with
// base, cut at MaxPatch (the --stat summary at its top still lists every file).
func (g *Git) Diff(ctx context.Context, projectID, repo, base, branch string) (string, error) {
	return g.runPatch(ctx, true, projectID, repo, "diff", "--stat", "--patch", base+"..."+branch)
}

// ReviewPoint is where the branch checked out in dir is as it goes to
// review: its head commit, and that commit's merge base with base (what
// Diff compares it with).
func (g *Git) ReviewPoint(ctx context.Context, projectID, dir, base string) (head, mergeBase string, err error) {
	if head, err = g.Head(ctx, projectID, dir, "HEAD"); err != nil {
		return "", "", err
	}
	mb, err := g.MergeBase(ctx, projectID, dir, base, head)
	if err != nil {
		return "", "", err
	}
	return strings.TrimSpace(head), strings.TrimSpace(mb), nil
}

// DiffSince returns the patch from commit since, a head of branch the user
// reviewed (whose merge base with base was sinceBase), to branch now: what
// changed since that review. When that patch would mix in other changes
// (base was merged into branch, or branch was rebased or rewritten since)
// it returns no patch and moved, a short sentence saying why.
func (g *Git) DiffSince(ctx context.Context, projectID, repo, base, branch, since, sinceBase string) (patch, moved string, err error) {
	if _, err := g.gitQuiet(ctx, projectID, repo, "cat-file", "-e", since+"^{commit}"); err != nil {
		return "", "The commit you reviewed is gone from the branch.", nil
	}
	if _, err := g.gitQuiet(ctx, projectID, repo, "merge-base", "--is-ancestor", since, branch); err != nil {
		return "", "The branch was rebased or rewritten since your last review.", nil
	}
	mb, err := g.MergeBase(ctx, projectID, repo, base, branch)
	if err != nil {
		return "", "", err
	}
	if sinceBase != "" && strings.TrimSpace(mb) != sinceBase {
		return "", fmt.Sprintf("%s was merged into the branch since your last review.", base), nil
	}
	patch, err = g.runPatch(ctx, true, projectID, repo, "diff", "--stat", "--patch", since+".."+branch)
	return patch, "", err
}

// Show returns the patch a single commit introduced, cut at MaxPatch.
func (g *Git) Show(ctx context.Context, projectID, repo, sha string) (string, error) {
	return g.runPatch(ctx, true, projectID, repo, "show", "--stat", "--patch", "--format=", sha)
}

// ErrConflict is returned when merging hits conflicts.
type ErrConflict struct{ Files []string }

func (e *ErrConflict) Error() string {
	return "merge conflict in " + strings.Join(e.Files, ", ")
}

// AbortStaleMerge aborts a merge left in progress in dir, e.g. by a Dash
// stopped in the middle of MergeIn, and reports whether there was one.
func (g *Git) AbortStaleMerge(ctx context.Context, projectID, dir string) bool {
	if _, err := g.git(ctx, projectID, dir, "rev-parse", "-q", "--verify", "MERGE_HEAD"); err != nil {
		return false
	}
	_, err := g.git(ctx, projectID, dir, "merge", "--abort")
	return err == nil
}

// MergeIn merges branch into the branch checked out in dir and commits.
// On conflict the merge is aborted (dir is left as it was) and an
// *ErrConflict lists the conflicting files. changed reports whether HEAD moved.
func (g *Git) MergeIn(ctx context.Context, projectID, dir, branch string) (changed bool, err error) {
	before, _ := g.Head(ctx, projectID, dir, "HEAD")
	if _, err := g.git(ctx, projectID, dir, g.committing(ctx, dir, "merge", "--no-edit", branch)...); err != nil {
		files := g.conflictedFiles(ctx, projectID, dir)
		_, _ = g.git(ctx, projectID, dir, "merge", "--abort")
		if len(files) > 0 {
			return false, &ErrConflict{Files: files}
		}
		return false, err
	}
	after, _ := g.Head(ctx, projectID, dir, "HEAD")
	return before != after, nil
}

// StartMerge begins merging branch into dir without committing. Conflicts
// are left in the working tree (with markers) for someone to resolve; the
// next CommitAll completes the merge. Returns the conflicting files.
func (g *Git) StartMerge(ctx context.Context, projectID, dir, branch string) ([]string, error) {
	_, err := g.git(ctx, projectID, dir, g.committing(ctx, dir, "merge", "--no-commit", "--no-ff", branch)...)
	files := g.conflictedFiles(ctx, projectID, dir)
	if err != nil && len(files) == 0 {
		// "Already up to date" exits 0; anything else without conflicts is a real error.
		_, _ = g.git(ctx, projectID, dir, "merge", "--abort")
		return nil, err
	}
	return files, nil
}

func (g *Git) conflictedFiles(ctx context.Context, projectID, dir string) []string {
	out, err := g.git(ctx, projectID, dir, "diff", "--name-only", "--diff-filter=U")
	if err != nil || out == "" {
		return nil
	}
	return strings.Split(out, "\n")
}

// LeftoverMarkers stages everything and reports files that still contain
// conflict markers (empty when the merge is fully resolved).
func (g *Git) LeftoverMarkers(ctx context.Context, projectID, dir string) (string, error) {
	if _, err := g.git(ctx, projectID, dir, "add", "-A"); err != nil {
		return "", err
	}
	out, err := g.git(ctx, projectID, dir, "diff", "--cached", "--check")
	if err == nil {
		return "", nil
	}
	var lines []string
	for _, l := range strings.Split(out, "\n") {
		if strings.Contains(l, "conflict marker") {
			lines = append(lines, l)
		}
	}
	return strings.Join(lines, "\n"), nil
}

// SquashInto lands branch on the branch checked out in repo as one commit
// and returns its hash ("" if branch had nothing new). On failure repo is
// reset; a conflict returns an *ErrConflict.
func (g *Git) SquashInto(ctx context.Context, projectID, repo, branch, msg string) (string, error) {
	if _, err := g.git(ctx, projectID, repo, g.committing(ctx, repo, "merge", "--squash", branch)...); err != nil {
		files := g.conflictedFiles(ctx, projectID, repo)
		_, _ = g.git(ctx, projectID, repo, "reset", "--merge")
		if len(files) > 0 {
			return "", &ErrConflict{Files: files}
		}
		return "", err
	}
	if _, err := g.git(ctx, projectID, repo, "diff", "--cached", "--quiet"); err == nil {
		return "", nil // nothing staged
	}
	if _, err := g.git(ctx, projectID, repo, g.committing(ctx, repo, "commit", "-m", msg)...); err != nil {
		_, _ = g.git(ctx, projectID, repo, "reset", "--merge")
		return "", err
	}
	return g.Head(ctx, projectID, repo, "HEAD")
}

func (g *Git) Push(ctx context.Context, projectID, repo, branch string) error {
	_, err := g.git(ctx, projectID, repo, "push", "origin", branch)
	return err
}

// PushHead pushes what is checked out in dir (e.g. a detached landing
// checkout) to origin's branch, only as a fast-forward: when origin moved on
// meanwhile, the push is rejected and nothing changes there.
func (g *Git) PushHead(ctx context.Context, projectID, dir, branch string) error {
	_, err := g.git(ctx, projectID, dir, "push", "origin", "HEAD:refs/heads/"+branch)
	return err
}

// PushBranch publishes a work branch, overwriting the remote copy only if
// it is the one Dash pushed last (--force-with-lease).
func (g *Git) PushBranch(ctx context.Context, projectID, dir, branch string) error {
	_, err := g.git(ctx, projectID, dir, "push", "--force-with-lease", "origin", branch+":"+branch)
	return err
}

// DeleteRemoteBranch removes branch from origin; a branch that is already
// gone (e.g. GitHub deleted it after merging) is not an error.
func (g *Git) DeleteRemoteBranch(ctx context.Context, projectID, repo, branch string) {
	_, _ = g.git(ctx, projectID, repo, "push", "origin", "--delete", branch)
}

// ErrDiverged means the local default branch has commits origin doesn't
// have and they can't be replayed on top of origin's without conflicts.
type ErrDiverged struct{ Branch, Output string }

func (e *ErrDiverged) Error() string {
	return fmt.Sprintf("%s has diverged from origin/%s and can't be rebased automatically: %s", e.Branch, e.Branch, e.Output)
}

// SyncWithRemote brings branch (checked out in repo) up to date with
// origin: a fast-forward when possible, otherwise local commits that were
// never pushed are rebased onto origin's. On conflict nothing changes and
// an *ErrDiverged is returned.
func (g *Git) SyncWithRemote(ctx context.Context, projectID, repo, branch string) error {
	if _, err := g.git(ctx, projectID, repo, "fetch", "origin", branch); err != nil {
		return err
	}
	if _, err := g.git(ctx, projectID, repo, "merge", "--ff-only", "origin/"+branch); err == nil {
		return nil
	}
	if out, err := g.git(ctx, projectID, repo, g.committing(ctx, repo, "rebase", "origin/"+branch)...); err != nil {
		_, _ = g.git(ctx, projectID, repo, "rebase", "--abort")
		return &ErrDiverged{Branch: branch, Output: textutil.LastLine(out)}
	}
	return nil
}

// FetchBranch updates origin/<branch> and origin's tags (so releases tagged
// elsewhere show up) and nothing else: no local branch or checkout moves, and
// a local tag that differs from origin's stays as it is. publish=false keeps
// background fetches out of the activity feed. Callers bound it with a
// context timeout.
func (g *Git) FetchBranch(ctx context.Context, projectID, repo, branch string, publish bool) error {
	// Not --quiet: that would hide which refs a failed fetch rejected.
	out, err := g.gitRun(ctx, publish, projectID, repo, "fetch", "--no-tags", "origin",
		"+refs/heads/"+branch+":refs/remotes/origin/"+branch, tagRefspec)
	if err != nil && onlyClobbered(out) {
		return nil
	}
	return err
}

// AheadBehind compares branch with origin/<branch> as of the last fetch:
// ahead counts local commits origin lacks, behind origin's commits local lacks.
func (g *Git) AheadBehind(ctx context.Context, projectID, repo, branch string) (ahead, behind int, err error) {
	out, err := g.gitQuiet(ctx, projectID, repo, "rev-list", "--left-right", "--count",
		"refs/heads/"+branch+"...refs/remotes/origin/"+branch, "--")
	if err != nil {
		return 0, 0, err
	}
	return ParseAheadBehind(out)
}

// ParseAheadBehind reads `git rev-list --left-right --count A...B` output.
func ParseAheadBehind(out string) (ahead, behind int, err error) {
	f := strings.Fields(out)
	if len(f) != 2 {
		return 0, 0, fmt.Errorf("unexpected rev-list output %q", out)
	}
	if ahead, err = strconv.Atoi(f[0]); err != nil {
		return 0, 0, err
	}
	if behind, err = strconv.Atoi(f[1]); err != nil {
		return 0, 0, err
	}
	return ahead, behind, nil
}

// FastForwardToOrigin moves branch to origin/<branch> (as of the last fetch)
// when it is strictly behind it. A branch with commits origin doesn't have
// is left alone: reconciling that is the merge step's job. moved is how many
// commits branch gained. When repo has branch checked out its files follow
// (see Advance), and uncommitted changes in the way stop it.
func (g *Git) FastForwardToOrigin(ctx context.Context, projectID, repo, branch string) (moved, ahead int, err error) {
	ahead, behind, err := g.AheadBehind(ctx, projectID, repo, branch)
	if err != nil || ahead > 0 || behind == 0 {
		return 0, ahead, err
	}
	old, err := g.gitQuiet(ctx, projectID, repo, "rev-parse", "--verify", "refs/heads/"+branch)
	if err != nil {
		return 0, 0, err
	}
	target, err := g.gitQuiet(ctx, projectID, repo, "rev-parse", "--verify", "refs/remotes/origin/"+branch)
	if err != nil {
		return 0, 0, err
	}
	if err := g.Advance(ctx, projectID, repo, branch, old, target); err != nil {
		return 0, 0, err
	}
	return behind, 0, nil
}

// FindTodoCommit finds the squash commit that landed a todo on branch, by
// its "Dash-Todo: <id>" trailer.
func (g *Git) FindTodoCommit(ctx context.Context, projectID, repo, branch, todoID string) (string, error) {
	out, err := g.git(ctx, projectID, repo, "log", "-n1", "--format=%H", "--fixed-strings", "--grep=Dash-Todo: "+todoID, branch)
	if err != nil {
		return "", err
	}
	if out == "" {
		return "", fmt.Errorf("no commit for todo %s on %s", todoID, branch)
	}
	return out, nil
}

// RevertCommit reverts sha on the branch checked out in dir and returns the
// new commit. On conflict the revert is aborted and *ErrConflict returned.
func (g *Git) RevertCommit(ctx context.Context, projectID, dir, sha, msg string) (string, error) {
	args := []string{"revert", "--no-edit"}
	if parents, _ := g.git(ctx, projectID, dir, "rev-list", "--parents", "-n1", sha); len(strings.Fields(parents)) > 2 {
		args = append(args, "-m", "1") // a merge commit (e.g. a PR merged without squashing)
	}
	if _, err := g.git(ctx, projectID, dir, g.committing(ctx, dir, append(args, sha)...)...); err != nil {
		files := g.conflictedFiles(ctx, projectID, dir)
		_, _ = g.git(ctx, projectID, dir, "revert", "--abort")
		if len(files) > 0 {
			return "", &ErrConflict{Files: files}
		}
		return "", err
	}
	if msg != "" {
		if _, err := g.git(ctx, projectID, dir, g.committing(ctx, dir, "commit", "--amend", "-m", msg)...); err != nil {
			return "", err
		}
	}
	return g.Head(ctx, projectID, dir, "HEAD")
}

// AddWorktreeAt checks out a new branch from start in a fresh worktree at path.
// LandingCheckout points dir, a detached worktree that only Dash uses, at
// ref: it creates it, or discards whatever an earlier job left there.
func (g *Git) LandingCheckout(ctx context.Context, projectID, repo, dir, ref string) error {
	if _, err := os.Stat(dir); err == nil {
		_, _ = g.gitQuiet(ctx, projectID, dir, "rebase", "--abort")
		_, _ = g.gitQuiet(ctx, projectID, dir, "reset", "--hard", "-q")
		if _, err := g.git(ctx, projectID, dir, "checkout", "-q", "--force", "--detach", ref); err == nil {
			_, err = g.git(ctx, projectID, dir, "clean", "-ffdq")
			return err
		}
		_, _ = g.git(ctx, projectID, repo, "worktree", "remove", "--force", dir)
		_ = os.RemoveAll(dir)
	}
	_, _ = g.git(ctx, projectID, repo, "worktree", "prune")
	_, err := g.git(ctx, projectID, repo, "worktree", "add", "-q", "--detach", dir, ref)
	return err
}

// ErrDirtyCheckout is returned when moving a branch would overwrite
// uncommitted changes in the folder that has it checked out.
type ErrDirtyCheckout struct {
	Dir    string
	Files  []string
	Output string
}

func (e *ErrDirtyCheckout) Error() string {
	if len(e.Files) == 0 {
		return "can't update " + e.Dir + ": " + textutil.LastLine(e.Output)
	}
	return "uncommitted changes to " + strings.Join(e.Files, ", ") + " in " + e.Dir
}

var quotedPath = regexp.MustCompile(`'([^']+)'`)

// Advance moves branch from old to new (failing if it no longer points at
// old). When repo has branch checked out, its files move along the way
// `git checkout` would: unrelated uncommitted changes stay, and changes the
// move would overwrite stop it with an *ErrDirtyCheckout.
func (g *Git) Advance(ctx context.Context, projectID, repo, branch, old, new string) error {
	ref := "refs/heads/" + branch
	if head, _ := g.gitQuiet(ctx, projectID, repo, "symbolic-ref", "-q", "HEAD"); head != ref {
		_, err := g.git(ctx, projectID, repo, "update-ref", ref, new, old)
		return err
	}
	dirty := func(out string) error {
		e := &ErrDirtyCheckout{Dir: repo, Output: out}
		for _, m := range quotedPath.FindAllStringSubmatch(out, -1) {
			e.Files = append(e.Files, m[1])
		}
		return e
	}
	if out, err := g.git(ctx, projectID, repo, "read-tree", "-m", "-u", "-n", old, new); err != nil {
		return dirty(out)
	}
	if _, err := g.git(ctx, projectID, repo, "update-ref", ref, new, old); err != nil {
		return err
	}
	if out, err := g.git(ctx, projectID, repo, "read-tree", "-m", "-u", old, new); err != nil {
		_, _ = g.git(ctx, projectID, repo, "update-ref", ref, old, new)
		return dirty(out)
	}
	return nil
}

// Dirty lists which of files have uncommitted changes (or exist untracked) in dir.
func (g *Git) Dirty(ctx context.Context, projectID, dir string, files []string) ([]string, error) {
	// --no-optional-locks: this polls folders people work in (see
	// MergeQueue.wait); refreshing the index would take index.lock and could
	// make their own git stash or commit fail.
	args := []string{"--no-optional-locks", "status", "--porcelain", "-z", "--untracked-files=all", "--"}
	for _, f := range files {
		args = append(args, ":(top,literal)"+f) // read-tree names files from the repo root
	}
	out, err := g.gitQuiet(ctx, projectID, dir, args...)
	if err != nil {
		return nil, err
	}
	var dirty []string
	for _, e := range strings.Split(out, "\x00") {
		if len(e) > 3 {
			dirty = append(dirty, e[3:])
		}
	}
	return dirty, nil
}

func (g *Git) AddWorktreeAt(ctx context.Context, projectID, repo, path, branch, start string) error {
	_, err := g.git(ctx, projectID, repo, "worktree", "add", "-B", branch, path, start)
	return err
}

// PruneWorktrees forgets worktrees whose directories are gone.
func (g *Git) PruneWorktrees(ctx context.Context, projectID, repo string) {
	_, _ = g.git(ctx, projectID, repo, "worktree", "prune")
}

// Branches lists local branches under prefix, e.g. "dash/".
func (g *Git) Branches(ctx context.Context, projectID, repo, prefix string) ([]string, error) {
	out, err := g.git(ctx, projectID, repo, "for-each-ref", "--format=%(refname:short)", "refs/heads/"+prefix)
	if err != nil || out == "" {
		return nil, err
	}
	return strings.Split(out, "\n"), nil
}

// DeleteBranch force-deletes a local branch.
func (g *Git) DeleteBranch(ctx context.Context, projectID, repo, branch string) error {
	_, err := g.git(ctx, projectID, repo, "branch", "-D", branch)
	return err
}

// CreateGitHubRepo uses gh to create a remote, set it as origin and push.
func (g *Git) CreateGitHubRepo(ctx context.Context, projectID, repo, name string, private bool) (string, error) {
	vis := "--public"
	if private {
		vis = "--private"
	}
	if _, err := g.gh(ctx, projectID, repo, "repo", "create", name, vis, "--source=.", "--remote=origin", "--push"); err != nil {
		return "", err
	}
	return g.git(ctx, projectID, repo, "remote", "get-url", "origin")
}

// GitHubRepo is a repository as gh sees it.
type GitHubRepo struct {
	Name string `json:"name"` // OWNER/REPO
	URL  string `json:"url"`
}

// LookupGitHubRepo finds name ("REPO" for the signed-in user, or
// "OWNER/REPO") on GitHub; ok is false when it doesn't exist.
func (g *Git) LookupGitHubRepo(ctx context.Context, name string) (repo GitHubRepo, ok bool, err error) {
	out, err := g.ghQuiet(ctx, "", "", "repo", "view", name, "--json", "nameWithOwner,url")
	if err != nil {
		if strings.Contains(out, "Could not resolve to a Repository") || strings.Contains(out, "HTTP 404") {
			return repo, false, nil
		}
		return repo, false, err
	}
	var raw struct {
		NameWithOwner string `json:"nameWithOwner"`
		URL           string `json:"url"`
	}
	if err := json.Unmarshal([]byte(jsonPart(out)), &raw); err != nil {
		return repo, false, fmt.Errorf("gh repo view: %w", err)
	}
	return GitHubRepo{Name: raw.NameWithOwner, URL: raw.URL}, true, nil
}

// CloneGitHubRepo clones name into path, which must not exist or be empty.
func (g *Git) CloneGitHubRepo(ctx context.Context, projectID, name, path string) error {
	if ents, err := os.ReadDir(path); err == nil && len(ents) > 0 {
		return fmt.Errorf("%s already exists and isn't empty", path)
	}
	parent := filepath.Dir(path)
	if err := os.MkdirAll(parent, 0o755); err != nil {
		return err
	}
	_, err := g.gh(ctx, projectID, parent, "repo", "clone", name, path)
	return err
}

var remoteRe = regexp.MustCompile(`^(?:[a-z+]+://(?:[^@/]+@)?([^/:]+)(?::\d+)?/|[^@/]+@([^:/]+):)([^/]+)/([^/]+?)(?:\.git)?/?$`)

// RepoName turns an origin URL into gh's "HOST/OWNER/REPO", or "" when it
// doesn't look like one (e.g. a local path).
func RepoName(remote string) string {
	m := remoteRe.FindStringSubmatch(strings.TrimSpace(remote))
	if m == nil {
		return ""
	}
	host := m[1] + m[2]
	if host == "ssh.github.com" {
		host = "github.com"
	}
	return host + "/" + m[3] + "/" + m[4]
}

// RemoteOwner is the OWNER (a GitHub user or organization) of an origin URL
// of the form RepoName reads, or "" when it doesn't look like one.
func RemoteOwner(remote string) string {
	m := remoteRe.FindStringSubmatch(strings.TrimSpace(remote))
	if m == nil {
		return ""
	}
	return m[3]
}

// DeleteGitHubRepo deletes origin's repository on GitHub with gh. gh needs
// the delete_repo scope (gh auth refresh -s delete_repo).
func (g *Git) DeleteGitHubRepo(ctx context.Context, projectID, repo, remote string) error {
	name := RepoName(remote)
	if name == "" {
		return fmt.Errorf("%q is not a GitHub repository URL", remote)
	}
	_, err := g.gh(ctx, projectID, repo, "repo", "delete", name, "--yes")
	return err
}

// DiffStat sums the change between base and HEAD in dir (files, lines added, removed).
func (g *Git) DiffStat(ctx context.Context, projectID, dir, base string) (files, add, del int, err error) {
	out, err := g.git(ctx, projectID, dir, "diff", "--numstat", base+"...HEAD")
	if err != nil || out == "" {
		return 0, 0, 0, err
	}
	for _, l := range strings.Split(out, "\n") {
		f := strings.SplitN(l, "\t", 3)
		if len(f) < 3 {
			continue
		}
		files++
		a, _ := strconv.Atoi(f[0]) // "-" for binary files counts as 0
		d, _ := strconv.Atoi(f[1])
		add, del = add+a, del+d
	}
	return files, add, del, nil
}

// CurrentBranch returns the branch checked out in dir.
func (g *Git) CurrentBranch(ctx context.Context, projectID, dir string) (string, error) {
	return g.git(ctx, projectID, dir, "rev-parse", "--abbrev-ref", "HEAD")
}

// CheckoutState is the branch checked out in dir ("" when HEAD is
// detached, see CheckedOut) and whether dir has uncommitted changes to
// tracked files. Untracked files don't count: a fast-forward that would
// overwrite one stops on its own (see Advance).
func (g *Git) CheckoutState(ctx context.Context, projectID, dir string) (branch string, dirty bool, err error) {
	branch = g.CheckedOut(ctx, projectID, dir)
	out, err := g.gitQuiet(ctx, projectID, dir, "status", "--porcelain", "--untracked-files=no")
	if err != nil {
		return branch, false, err
	}
	return branch, strings.TrimSpace(out) != "", nil
}

// Contains reports whether commit sha exists in repo and is ref or one of
// its ancestors (false when either is unknown).
func (g *Git) Contains(ctx context.Context, projectID, repo, sha, ref string) bool {
	if !IsSHA(sha) {
		return false
	}
	_, err := g.gitQuiet(ctx, projectID, repo, "merge-base", "--is-ancestor", sha+"^{commit}", ref)
	return err == nil
}

// IsSHA reports whether s looks like a full or abbreviated commit id.
func IsSHA(s string) bool {
	if len(s) < 7 || len(s) > 64 {
		return false
	}
	for _, c := range s {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

// HasBranch reports whether the local branch exists.
func (g *Git) HasBranch(ctx context.Context, projectID, dir, branch string) bool {
	_, err := g.gitQuiet(ctx, projectID, dir, "rev-parse", "--verify", "--quiet", "refs/heads/"+branch)
	return branch != "" && err == nil
}

// MainBranch guesses an existing repo's main line: the local branch a
// remote's HEAD points at, else main or master, else the one checked out.
// It returns "" when none of them exists.
func (g *Git) MainBranch(ctx context.Context, projectID, dir string) string {
	out, _ := g.gitQuiet(ctx, projectID, dir, "for-each-ref", "--format=%(symref:lstrip=3)", "refs/remotes/*/HEAD")
	candidates := append(strings.Fields(out), "main", "master")
	if b, err := g.gitQuiet(ctx, projectID, dir, "rev-parse", "--abbrev-ref", "HEAD"); err == nil {
		candidates = append(candidates, b)
	}
	for _, b := range candidates {
		if g.HasBranch(ctx, projectID, dir, b) {
			return b
		}
	}
	return ""
}

// RemoteURL returns origin's URL, or "" if there is no origin.
func (g *Git) RemoteURL(ctx context.Context, projectID, dir string) string {
	out, err := g.git(ctx, projectID, dir, "remote", "get-url", "origin")
	if err != nil {
		return ""
	}
	return out
}

// GraphCommit is one commit of a branch's history, with its parents so the
// client can draw the graph's lanes.
type GraphCommit struct {
	Hash    string   `json:"hash"`
	Short   string   `json:"short"`
	Parents []string `json:"parents"`
	Refs    []string `json:"refs"`
	Subject string   `json:"subject"`
	Author  string   `json:"author"`
	When    string   `json:"when"`
}

// Graph returns up to limit commits of branch, and of origin/<branch> when
// that ref exists (commits fetched from origin but not yet in the local
// branch show too), newest first, in topological order: a commit comes
// before its parents and a branch's commits stay together, which is what
// drawing lanes needs.
func (g *Git) Graph(ctx context.Context, projectID, repo, branch string, limit int) ([]GraphCommit, error) {
	args := []string{"log", "--topo-order", "--max-count=" + strconv.Itoa(limit),
		"--format=%H\x1f%h\x1f%P\x1f%D\x1f%s\x1f%an\x1f%ar\x1e", branch}
	if g.RemoteHasBranch(ctx, projectID, repo, branch) {
		args = append(args, "refs/remotes/origin/"+branch)
	}
	out, err := g.gitQuiet(ctx, projectID, repo, append(args, "--")...)
	if err != nil {
		return nil, err
	}
	commits := []GraphCommit{}
	for _, rec := range strings.Split(out, "\x1e") {
		f := strings.Split(strings.TrimLeft(rec, "\n"), "\x1f")
		if len(f) < 7 {
			continue
		}
		c := GraphCommit{Hash: f[0], Short: f[1], Parents: strings.Fields(f[2]), Refs: []string{}, Subject: f[4], Author: f[5], When: f[6]}
		if c.Parents == nil {
			c.Parents = []string{}
		}
		if f[3] != "" {
			c.Refs = strings.Split(f[3], ", ")
		}
		commits = append(commits, c)
	}
	return commits, nil
}

// Files lists the paths of the files tracked at ref.
func (g *Git) Files(ctx context.Context, projectID, repo, ref string) ([]string, error) {
	out, err := g.gitQuiet(ctx, projectID, repo, "ls-tree", "-r", "--name-only", "-z", ref)
	if err != nil || out == "" {
		return nil, err
	}
	return strings.Split(strings.TrimRight(out, "\x00"), "\x00"), nil
}

// LocalFiles lists the files in repo's checkout that git doesn't track:
// untracked ones and ignored ones such as .env. Ignored directories
// (node_modules, build output) are skipped rather than listed file by file.
func (g *Git) LocalFiles(ctx context.Context, projectID, repo string) ([]string, error) {
	var files []string
	for _, args := range [][]string{
		{"ls-files", "-z", "--others", "--exclude-standard"},
		{"ls-files", "-z", "--others", "--ignored", "--exclude-standard", "--directory"},
	} {
		out, err := g.gitQuiet(ctx, projectID, repo, args...)
		if err != nil {
			return nil, err
		}
		for _, f := range strings.Split(out, "\x00") {
			if f != "" && !strings.HasSuffix(f, "/") {
				files = append(files, f)
			}
		}
	}
	return files, nil
}

// Blob returns the object id of path at ref ("" and an error if it isn't there).
func (g *Git) Blob(ctx context.Context, projectID, repo, ref, path string) (string, error) {
	return g.gitQuiet(ctx, projectID, repo, "rev-parse", "--verify", "--quiet", ref+":"+path)
}

// ReadBlob returns a blob's content as stored, without trimming, up to max
// bytes; size is the full size.
func (g *Git) ReadBlob(ctx context.Context, projectID, repo, blob string, max int64) (content []byte, size int64, err error) {
	s, err := g.gitQuiet(ctx, projectID, repo, "cat-file", "-s", blob)
	if err != nil {
		return nil, 0, err
	}
	if size, err = strconv.ParseInt(s, 10, 64); err != nil || size > max {
		return nil, size, err
	}
	args := []string{"cat-file", "blob", blob}
	cmd, err := g.command(ctx, repo, nil, "git", args...)
	if err != nil {
		return nil, 0, err
	}
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		return nil, 0, &CmdError{Args: append([]string{"git"}, stripNUL(args)...), Output: errb.String(), Err: err}
	}
	return out.Bytes(), size, nil
}

// Unpushed counts the commits on branch that origin doesn't have, as of the
// last fetch or push. If branch was never pushed, that is its commits no
// remote-tracking branch has (every commit when there are none).
func (g *Git) Unpushed(ctx context.Context, projectID, repo, branch string) (int, error) {
	out, err := g.gitQuiet(ctx, projectID, repo, append([]string{"rev-list", "--count"}, g.unpushedRange(ctx, projectID, repo, branch)...)...)
	if err != nil {
		return 0, err
	}
	return strconv.Atoi(out)
}

// UnpushedTodos lists the todos (by their "Dash-Todo: <id>" trailer) whose
// commits on branch origin doesn't have yet.
func (g *Git) UnpushedTodos(ctx context.Context, projectID, repo, branch string) ([]string, error) {
	// Only the commits that name a todo: a never-pushed branch's range can
	// be its whole history.
	args := append([]string{"log", "--format=%B", "--grep=^Dash-Todo: "}, g.unpushedRange(ctx, projectID, repo, branch)...)
	out, err := g.gitQuiet(ctx, projectID, repo, append(args, "--")...)
	if err != nil {
		return nil, err
	}
	var ids []string
	for _, l := range strings.Split(out, "\n") {
		if id, ok := strings.CutPrefix(strings.TrimSpace(l), "Dash-Todo: "); ok {
			ids = append(ids, id)
		}
	}
	return ids, nil
}

// unpushedRange is the rev-list arguments for branch's commits origin
// doesn't have: those past origin/<branch>, or, with no such branch, those
// no remote-tracking branch has, so the walk stops where branch forked
// from what was pushed rather than at the root.
func (g *Git) unpushedRange(ctx context.Context, projectID, repo, branch string) []string {
	if _, err := g.gitQuiet(ctx, projectID, repo, "rev-parse", "--verify", "--quiet", "refs/remotes/origin/"+branch); err == nil {
		return []string{"origin/" + branch + ".." + branch}
	}
	return []string{branch, "--not", "--remotes"}
}

// Commit resolves ref to a commit id.
func (g *Git) Commit(ctx context.Context, projectID, repo, ref string) (string, error) {
	return g.gitQuiet(ctx, projectID, repo, "rev-parse", "--verify", "--quiet", ref+"^{commit}")
}

// CommitBefore is the commit ref pointed at as of before: the newest
// commit on its first-parent line committed at or before it ("" if none,
// e.g. a repository younger than that).
func (g *Git) CommitBefore(ctx context.Context, projectID, repo, ref string, before time.Time) (string, error) {
	return g.gitQuiet(ctx, projectID, repo, "rev-list", "-1", "--first-parent",
		"--before="+strconv.FormatInt(before.Unix(), 10), ref, "--")
}

// MergeBase is the best common ancestor of two commits.
func (g *Git) MergeBase(ctx context.Context, projectID, repo, a, b string) (string, error) {
	return g.gitQuiet(ctx, projectID, repo, "merge-base", a, b)
}

// WorkFiles lists the files a task's work changes compared with base, since
// their merge base (git diff --name-only <merge-base>), deleted and renamed
// ones included, sorted. With the task's worktree dir, that is its working
// tree, so changes not committed yet count too (untracked files as well);
// with dir "" (or gone), the commits of branch in repo.
func (g *Git) WorkFiles(ctx context.Context, projectID, repo, dir, base, branch string) ([]string, error) {
	var outs []string
	if _, err := os.Stat(dir); dir != "" && err == nil {
		mb, err := g.MergeBase(ctx, projectID, dir, base, "HEAD")
		if err != nil {
			return nil, err
		}
		out, err := g.gitList(ctx, nil, projectID, dir, "diff", "--name-only", "--no-renames", "-z", strings.TrimSpace(mb), "--")
		if err != nil {
			return nil, err
		}
		untracked, err := g.gitList(ctx, nil, projectID, dir, "ls-files", "--others", "--exclude-standard", "-z")
		if err != nil {
			return nil, err
		}
		outs = []string{out, untracked}
	} else {
		out, err := g.gitList(ctx, nil, projectID, repo, "diff", "--name-only", "--no-renames", "-z", base+"..."+branch, "--")
		if err != nil {
			return nil, err
		}
		outs = []string{out}
	}
	var files []string
	for _, out := range outs {
		files = append(files, nameList(out)...)
	}
	slices.Sort(files)
	return slices.Compact(files), nil
}

// PatchFiles lists the files a patch (as Diff prints it) changes, sorted:
// for a patch that is all there is, e.g. from an older runner.
func PatchFiles(patch string) []string {
	var files []string
	for _, line := range strings.Split(patch, "\n") {
		rest, ok := strings.CutPrefix(line, "diff --git a/")
		if !ok {
			continue
		}
		// "a/x b/x"; for a rename "a/x b/y": both are changed.
		i := strings.LastIndex(rest, " b/")
		if i < 0 {
			continue
		}
		files = append(files, rest[:i], rest[i+len(" b/"):])
	}
	slices.Sort(files)
	return slices.Compact(files)
}

// ChangedFiles lists the files that differ between two commits, deleted
// ones left out.
func (g *Git) ChangedFiles(ctx context.Context, projectID, repo, from, to string) ([]string, error) {
	out, err := g.gitList(ctx, nil, projectID, repo, "diff", "--name-only", "--diff-filter=d", "-z", from, to)
	if err != nil {
		return nil, err
	}
	return nameList(out), nil
}

// AddDetachedWorktree checks commit out at path without a branch: a
// throwaway copy for work that only reads, such as a scan.
func (g *Git) AddDetachedWorktree(ctx context.Context, projectID, repo, path, commit string) error {
	_, err := g.git(ctx, projectID, repo, "worktree", "add", "--detach", path, commit)
	return err
}

// RemoveDetachedWorktree deletes a worktree made by AddDetachedWorktree.
func (g *Git) RemoveDetachedWorktree(ctx context.Context, projectID, repo, path string) {
	if _, err := g.git(ctx, projectID, repo, "worktree", "remove", "--force", path); err != nil {
		_ = os.RemoveAll(path)
		_, _ = g.git(ctx, projectID, repo, "worktree", "prune")
	}
}

var scpRemoteRe = regexp.MustCompile(`^[A-Za-z0-9._-]+@[A-Za-z0-9.-]+:[A-Za-z0-9._~/-]+$`)

// AllowLocalRemotes lets CheckRemote accept local paths and file:// URLs
// (tests only: a runner must not let its hub clone its own files).
var AllowLocalRemotes = false

// CheckRemote accepts a network git remote someone else gave us: https://,
// ssh:// or scp-like user@host:path. It refuses local paths, file:// and
// git's other transports (ext::, fd::), which would let whoever chose the
// URL read files on this computer or run commands.
func CheckRemote(remote string) error {
	r := strings.TrimSpace(remote)
	if AllowLocalRemotes && r != "" && !strings.HasPrefix(r, "-") {
		return nil
	}
	switch {
	case r == "" || strings.HasPrefix(r, "-") || strings.ContainsAny(r, " \t\r\n"):
	case strings.HasPrefix(r, "https://"), strings.HasPrefix(r, "ssh://"):
		u, err := url.Parse(r)
		if err == nil && u.Host != "" && !strings.HasPrefix(u.Host, "-") {
			return nil
		}
	case scpRemoteRe.MatchString(r) && !strings.Contains(r, "::"):
		return nil
	}
	return fmt.Errorf("%q isn't a remote a runner clones: use an https://, ssh:// or user@host:path URL", remote)
}

// Clone clones remote (checked with CheckRemote) into path, which must not
// exist or be empty. Only network transports are allowed.
func (g *Git) Clone(ctx context.Context, projectID, remote, path string) error {
	if err := CheckRemote(remote); err != nil {
		return err
	}
	if ents, err := os.ReadDir(path); err == nil && len(ents) > 0 {
		return fmt.Errorf("%s already exists and isn't empty", path)
	}
	parent := filepath.Dir(path)
	if err := os.MkdirAll(parent, 0o755); err != nil {
		return err
	}
	args := append(transportArgs(), "clone", "--", strings.TrimSpace(remote), path)
	_, err := g.git(ctx, projectID, parent, args...)
	return err
}
