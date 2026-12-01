// Package liveedit is the live-edit loop of a running preview: the user asks
// for a small change, a short agent run makes it in the very worktree the
// preview's server serves (no new worktree, no install), the dev server
// reloads it, and the change can be undone, discarded or committed.
//
// A Manager keeps one session per preview (its key: the commit preview's
// project, or the task). Before each run the worktree is recorded as a
// snapshot (gitops.Snapshot: a commit on a scratch ref, refs/dash/live/…),
// so Undo puts it back as it was before the latest run and Discard as it
// was before the first. The changes are counted from that first snapshot,
// so what the preview's setup made (an untracked build, say) isn't one.
// Only one run per session goes at a time; another request is refused
// with ErrBusy, as are Undo, Discard and a commit while it runs.
package liveedit

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/klahr/dash/internal/gitops"
)

var (
	// ErrBusy refuses a request while an edit run of the preview goes on.
	ErrBusy = errors.New("an edit is running in this preview: wait for it to finish")
	// ErrNothing is Undo or Discard with no live edits to undo.
	ErrNothing = errors.New("there are no live edits to undo")
)

// RunTimeout stops an edit run that takes longer: it is meant for small changes.
const RunTimeout = 10 * time.Minute

// Run makes the change asked for in the worktree, telling progress what it
// does (a line at a time), and returns the agent's short reply.
type Run func(ctx context.Context, progress func(string)) (reply string, err error)

// Turn is one edit run, as the pane lists it.
type Turn struct {
	Instruction string `json:"instruction"`
	// Attachments are the pictures given with it (the hub's upload ids).
	Attachments []string  `json:"attachments,omitempty"`
	Reply       string    `json:"reply,omitempty"`
	Error       string    `json:"error,omitempty"`
	Files       []string  `json:"files,omitempty"` // what this run changed
	At          time.Time `json:"at"`
}

// Status is a preview's live edits: the run going on, if any, and what has
// changed since the first.
type Status struct {
	Running     bool       `json:"running"`
	Instruction string     `json:"instruction,omitempty"` // the running one's
	Progress    []string   `json:"progress,omitempty"`    // its latest steps
	Started     *time.Time `json:"started,omitempty"`
	// Files are the files changed since the first run (still there).
	Files []string `json:"files"`
	// Turns are the runs kept (Undo drops the latest), oldest first.
	Turns []Turn `json:"turns"`
	// Last is the latest run to finish, kept or not, for its reply.
	Last *Turn `json:"last,omitempty"`
}

// maxProgress is how many progress lines a status keeps.
const maxProgress = 8

type session struct {
	projectID, dir string
	op             sync.Mutex // held by a run, Undo, Discard or a commit
	mu             sync.Mutex // guards the rest
	base           string     // the snapshot before the first run ("": no edits)
	checkpoints    []string   // the snapshot before each kept turn
	turns          []Turn
	seq            int
	running        *Turn
	progress       []string
	started        time.Time
	cancel         context.CancelFunc
	last           *Turn
	// gen counts the changes Dash made to the worktree (a run starting or
	// ending, Undo, Discard, a commit); files is the list of changed files
	// read at filesGen, filesAt (see changed).
	gen      int
	files    []string
	filesGen int
	filesAt  time.Time
}

// filesFresh is how long the changed files read while no run goes on are
// used again: the pane and the idle sweep poll them, and Dash itself
// changes the worktree only in a run or a restore, which read them anew.
const filesFresh = time.Minute

// Manager keeps the live-edit sessions of this computer's previews.
type Manager struct {
	Git *gitops.Git
	// Timeout overrides RunTimeout (tests).
	Timeout time.Duration

	mu sync.Mutex
	m  map[string]*session
}

// refPrefix is where key's snapshots are kept from git's garbage collection.
func refPrefix(key string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(key) {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-' {
			b.WriteRune(r)
		} else {
			b.WriteByte('-')
		}
	}
	return "refs/dash/live/" + b.String() + "/"
}

// get is key's session for the worktree dir, made if need be. A session of
// another worktree under the same key (the preview was replaced) is
// forgotten first.
func (m *Manager) get(key, projectID, dir string) *session {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.m == nil {
		m.m = map[string]*session{}
	}
	s := m.m[key]
	if s != nil && s.dir != dir {
		s = nil
	}
	if s == nil {
		s = &session{projectID: projectID, dir: dir}
		m.m[key] = s
	}
	return s
}

func (m *Manager) find(key, dir string) *session {
	m.mu.Lock()
	defer m.mu.Unlock()
	if s := m.m[key]; s != nil && (dir == "" || s.dir == dir) {
		return s
	}
	return nil
}

// Ask starts an edit run in dir, the worktree of key's preview (of
// project projectID): run makes the change; after, if set, is told what it
// changed once it is done (to restart a server without hot reload). It
// returns once the run has started, or ErrBusy while another goes on.
func (m *Manager) Ask(ctx context.Context, key, projectID, dir, instruction string, attachments []string, run Run, after func(files []string)) error {
	s := m.get(key, projectID, dir)
	if !s.op.TryLock() {
		return ErrBusy
	}
	cp, err := m.Git.Snapshot(ctx, projectID, dir, "", "dash: before live edit")
	if err != nil {
		s.op.Unlock()
		return fmt.Errorf("record the worktree before the edit: %w", err)
	}
	timeout := m.Timeout
	if timeout <= 0 {
		timeout = RunTimeout
	}
	rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), timeout)
	s.mu.Lock()
	if s.base == "" {
		s.base = cp
	}
	s.seq++
	s.gen++
	_ = m.Git.KeepRef(ctx, projectID, dir, fmt.Sprintf("%s%d", refPrefix(key), s.seq), cp)
	turn := Turn{Instruction: instruction, Attachments: attachments, At: time.Now()}
	s.running, s.progress, s.started, s.cancel = &turn, nil, time.Now(), cancel
	s.mu.Unlock()
	go func() {
		defer s.op.Unlock()
		defer cancel()
		reply, err := run(rctx, func(line string) {
			s.mu.Lock()
			s.progress = append(s.progress, line)
			if len(s.progress) > maxProgress {
				s.progress = s.progress[len(s.progress)-maxProgress:]
			}
			s.mu.Unlock()
		})
		turn.Reply = strings.TrimSpace(reply)
		if err != nil {
			turn.Error = err.Error()
			if errors.Is(rctx.Err(), context.DeadlineExceeded) {
				turn.Error = fmt.Sprintf("stopped after %d minutes: ask for a smaller change", int(timeout.Minutes()))
			}
		}
		bg := context.Background()
		if now, err := m.Git.Snapshot(bg, projectID, dir, "", "dash: after live edit"); err == nil {
			turn.Files, _ = m.Git.ChangedBetween(bg, projectID, dir, cp, now)
		}
		s.mu.Lock()
		s.checkpoints = append(s.checkpoints, cp)
		s.turns = append(s.turns, turn)
		s.running, s.cancel, s.progress = nil, nil, nil
		s.gen++
		last := turn
		s.last = &last
		s.mu.Unlock()
		if after != nil && len(turn.Files) > 0 {
			after(turn.Files)
		}
	}()
	return nil
}

// Cancel stops key's running edit, if any.
func (m *Manager) Cancel(key string) bool {
	s := m.find(key, "")
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cancel == nil {
		return false
	}
	s.cancel()
	return true
}

// Status is key's live edits in dir.
func (m *Manager) Status(ctx context.Context, key, dir string) (Status, error) {
	st := Status{Files: []string{}, Turns: []Turn{}}
	s := m.find(key, dir)
	if s == nil {
		return st, nil
	}
	s.mu.Lock()
	base := s.base
	st.Turns = append(st.Turns, s.turns...)
	if s.running != nil {
		st.Running, st.Instruction = true, s.running.Instruction
		st.Progress = append([]string(nil), s.progress...)
		t := s.started
		st.Started = &t
	}
	if s.last != nil {
		l := *s.last
		st.Last = &l
	}
	s.mu.Unlock()
	if base == "" {
		return st, nil
	}
	files, err := m.changed(ctx, s)
	if err != nil {
		return st, err
	}
	st.Files = files
	return st, nil
}

// changed lists the files of s's worktree that differ from its first
// snapshot, without making a snapshot. While no run goes on, a list read
// less than filesFresh ago with no change by Dash since is used again.
func (m *Manager) changed(ctx context.Context, s *session) ([]string, error) {
	s.mu.Lock()
	base, projectID, dir, gen, running := s.base, s.projectID, s.dir, s.gen, s.running != nil
	if base == "" {
		s.mu.Unlock()
		return []string{}, nil
	}
	if !running && s.files != nil && s.filesGen == gen && time.Since(s.filesAt) < filesFresh {
		files := append([]string{}, s.files...)
		s.mu.Unlock()
		return files, nil
	}
	s.mu.Unlock()
	files, err := m.Git.ChangedSince(ctx, projectID, dir, base)
	if err != nil {
		return []string{}, err
	}
	if files == nil {
		files = []string{}
	}
	s.mu.Lock()
	if s.gen == gen && s.running == nil {
		s.files, s.filesGen, s.filesAt = append([]string{}, files...), gen, time.Now()
	}
	s.mu.Unlock()
	return files, nil
}

// Edited reports whether key's worktree has live edits not committed or
// discarded yet (or one is running): such a worktree must not be removed
// as idle.
func (m *Manager) Edited(ctx context.Context, key string) bool {
	s := m.find(key, "")
	if s == nil {
		return false
	}
	s.mu.Lock()
	base, running := s.base, s.running != nil
	s.mu.Unlock()
	if running {
		return true
	}
	if base == "" {
		return false
	}
	files, err := m.changed(ctx, s)
	return err != nil || len(files) > 0 // when in doubt, keep it
}

// Diff is the patch of key's live edits in dir (since the first run).
func (m *Manager) Diff(ctx context.Context, key, dir string) (string, error) {
	s := m.find(key, dir)
	if s == nil {
		return "", nil
	}
	s.mu.Lock()
	base, projectID := s.base, s.projectID
	s.mu.Unlock()
	if base == "" {
		return "", nil
	}
	now, err := m.Git.Snapshot(ctx, projectID, dir, "", "dash: live edit diff")
	if err != nil {
		return "", err
	}
	return m.Git.DiffBetween(ctx, projectID, dir, base, now)
}

// Undo puts key's worktree back as it was before the latest kept run.
func (m *Manager) Undo(ctx context.Context, key, dir string) error {
	return m.restore(ctx, key, dir, false)
}

// Discard puts key's worktree back as it was before the first run, and
// forgets the runs.
func (m *Manager) Discard(ctx context.Context, key, dir string) error {
	return m.restore(ctx, key, dir, true)
}

func (m *Manager) restore(ctx context.Context, key, dir string, all bool) error {
	s := m.find(key, dir)
	if s == nil {
		return ErrNothing
	}
	if !s.op.TryLock() {
		return ErrBusy
	}
	defer s.op.Unlock()
	s.mu.Lock()
	n := len(s.checkpoints)
	if n == 0 {
		s.mu.Unlock()
		return ErrNothing
	}
	to := s.checkpoints[n-1]
	if all {
		to = s.checkpoints[0]
	}
	projectID := s.projectID
	s.mu.Unlock()
	if err := m.Git.RestoreSnapshot(ctx, projectID, dir, to); err != nil {
		return err
	}
	s.mu.Lock()
	s.last = nil
	s.gen++
	if all || n == 1 {
		drop := m.clearLocked(key, s)
		s.mu.Unlock()
		drop(ctx)
		return nil
	}
	s.checkpoints, s.turns = s.checkpoints[:n-1], s.turns[:n-1]
	s.mu.Unlock()
	return nil
}

// clearLocked forgets s's runs (s.mu held). It returns drop, which deletes
// their snapshots' refs: call it once s.mu is released, so Status, progress
// and Edited don't wait for git.
func (m *Manager) clearLocked(key string, s *session) (drop func(ctx context.Context)) {
	s.base, s.checkpoints, s.turns = "", nil, nil
	s.gen++
	s.files = nil
	projectID, dir := s.projectID, s.dir
	return func(ctx context.Context) {
		if err := m.Git.DropRefs(ctx, projectID, dir, refPrefix(key)); err != nil {
			slog.Debug("live edit: drop snapshots", "key", key, "err", err)
		}
	}
}

// Pending is what a commit of key's live edits needs: the snapshot before
// the first run (base), one of the worktree now (cur, its parent base),
// the runs, and release, which ends the hold on the session (no run starts
// until it is called). It is ErrNothing without changes.
func (m *Manager) Pending(ctx context.Context, key, dir string) (base, cur string, turns []Turn, release func(), err error) {
	s := m.find(key, dir)
	if s == nil {
		return "", "", nil, nil, ErrNothing
	}
	if !s.op.TryLock() {
		return "", "", nil, nil, ErrBusy
	}
	s.mu.Lock()
	base, projectID := s.base, s.projectID
	turns = append(turns, s.turns...)
	s.mu.Unlock()
	if base == "" {
		s.op.Unlock()
		return "", "", nil, nil, ErrNothing
	}
	cur, err = m.Git.Snapshot(ctx, projectID, dir, base, "dash: live edits")
	if err == nil {
		var files []string
		if files, err = m.Git.ChangedBetween(ctx, projectID, dir, base, cur); err == nil && len(files) == 0 {
			err = ErrNothing
		}
	}
	if err != nil {
		s.op.Unlock()
		return "", "", nil, nil, err
	}
	return base, cur, turns, s.op.Unlock, nil
}

// Committed forgets key's runs once they are committed (Pending's release
// still to be called): the worktree keeps the changes, which no longer count.
func (m *Manager) Committed(ctx context.Context, key string) {
	s := m.find(key, "")
	if s == nil {
		return
	}
	s.mu.Lock()
	s.last = nil
	drop := m.clearLocked(key, s)
	s.mu.Unlock()
	drop(ctx)
}

// Forget drops key's session, its worktree about to go: a running edit is
// stopped, and its snapshots' refs are deleted.
func (m *Manager) Forget(key string) {
	m.mu.Lock()
	s := m.m[key]
	delete(m.m, key)
	m.mu.Unlock()
	if s == nil {
		return
	}
	s.mu.Lock()
	if s.cancel != nil {
		s.cancel()
	}
	drop := m.clearLocked(key, s)
	s.mu.Unlock()
	drop(context.Background()) // while the worktree is still there
}
