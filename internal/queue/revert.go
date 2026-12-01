package queue

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/klahr/dash/internal/gitops"
	"github.com/klahr/dash/internal/model"
	"github.com/klahr/dash/internal/store"
	"github.com/klahr/dash/internal/textutil"
)

// revert undoes a merged todo: a revert commit on the default branch (then
// pushed), or in "pr" mode a pull request with the revert. When later work
// makes `git revert` conflict, Claude is given a todo to undo it by hand.
func (m *MergeQueue) revert(ctx context.Context, job model.MergeJob) {
	t, err := m.Store.GetTodo(job.TodoID)
	if err != nil || t.Status != model.StatusMerged || t.Revert != nil {
		return // gone, or a duplicate request
	}
	p, err := m.Store.GetProject(t.ProjectID)
	if err != nil {
		return
	}
	p = p.For(t) // it landed on the branch it started from
	fail := func(err error) {
		if ctx.Err() != nil {
			// A revert isn't kept across restarts: say so, rather than
			// the error of the git command the shutdown cut off.
			err = errors.New("interrupted by shutdown; revert it again")
		}
		m.Log.Line(t, "✖ revert: "+err.Error())
		_, _ = m.Store.UpdateTodo(t.ID, func(x *model.Todo) error { x.Error = "Revert failed: " + err.Error(); return nil })
	}
	m.Log.Line(t, "↶ reverting")
	if len(t.RevertConflict) > 0 {
		_, _ = m.Store.UpdateTodo(t.ID, func(x *model.Todo) error { x.RevertConflict = nil; return nil })
	}
	// Synced with origin first when the project syncs; in a shared project,
	// like a merge, pushed before it counts and redone on top of origin when
	// origin moved meanwhile.
	sha := t.MergedCommit
	var done *model.Revert
	var line string
	err = m.landRetrying(ctx, p, landing{
		again: func(moved error) { m.Log.Line(t, "↻ "+moved.Error()+"; reverting again on top of it") },
		retry: "revert it again",
	}, func(lp model.Project) (err error) {
		p = lp
		if sha == "" {
			if sha, err = m.Git.FindTodoCommit(ctx, p.ID, p.Path, p.Base(), t.ID); err != nil {
				return err
			}
		}
		done, line, err = m.revertOn(ctx, t, p, sha)
		return err
	})
	var conflict *gitops.ErrConflict
	switch {
	case errors.As(err, &conflict):
		m.revertByClaude(t, p, sha, conflict.Files)
	case errors.As(err, new(*gitops.ErrDirtyCheckout)):
		m.wait(ctx, job, err)
	case err != nil:
		fail(err)
	default:
		m.reverted(t, done, line)
	}
}

// revertOn reverts commit sha, t's, on p's default branch, the way p lands
// work, and returns the revert and the line to log for it. A revert in a
// shared project whose push origin rejected because it moved returns an
// *originMoved.
func (m *MergeQueue) revertOn(ctx context.Context, t model.Todo, p model.Project, sha string) (*model.Revert, string, error) {
	msg := fmt.Sprintf("Revert \"%s\"\n\nThis reverts commit %s.\n\nDash-Revert: %s", taskName(t), sha, t.ID)
	if p.LandsOnOrigin() {
		rsha, err := m.landPushed(ctx, p, func(dir string) (string, error) {
			return m.Git.RevertCommit(ctx, p.ID, dir, sha, msg)
		})
		if err != nil {
			return nil, "", err
		}
		return &model.Revert{Commit: rsha, At: time.Now()}, "↶ reverted in " + gitops.ShortSHA(rsha) + " and pushed", nil
	}
	if p.UsesPR() {
		return m.revertPR(ctx, t, p, sha, msg)
	}
	var rsha string
	if _, err := m.land(ctx, p, func(dir string) (err error) {
		rsha, err = m.Git.RevertCommit(ctx, p.ID, dir, sha, msg)
		return err
	}); err != nil {
		return nil, "", err
	}
	if p.AutoPush && p.RemoteURL != "" {
		m.pushDefault(ctx, p, t)
	}
	return &model.Revert{Commit: rsha, At: time.Now()}, "↶ reverted in " + gitops.ShortSHA(rsha), nil
}

func (m *MergeQueue) revertPR(ctx context.Context, t model.Todo, p model.Project, sha, msg string) (*model.Revert, string, error) {
	wt := model.Worktree{
		Name: "revert-" + t.ID, Path: filepath.Join(m.WorktreeRoot, p.ID, "revert-"+t.ID), Branch: "dash/revert-" + t.ID,
	}
	if err := m.Git.AddWorktreeAt(ctx, p.ID, p.Path, wt.Path, wt.Branch, p.Base()); err != nil {
		return nil, "", err
	}
	defer func() { _ = m.Git.RemoveWorktree(ctx, p.ID, p.Path, wt) }() // the pushed branch lives on in the PR
	if _, err := m.Git.RevertCommit(ctx, p.ID, wt.Path, sha, msg); err != nil {
		return nil, "", err
	}
	if err := m.Git.PushBranch(ctx, p.ID, wt.Path, wt.Branch); err != nil {
		return nil, "", err
	}
	n, url, err := m.Git.OpenPR(ctx, p.ID, wt.Path, p.Base(), wt.Branch, textutil.NoMentions("Revert: "+taskName(t)),
		textutil.NoMentions(fmt.Sprintf("Reverts %s, which landed \"%s\".\n\n---\nOpened by Dash.", sha, taskName(t))))
	if err != nil {
		return nil, "", err
	}
	return &model.Revert{PRURL: url, At: time.Now()}, fmt.Sprintf("↶ revert pull request #%d is open: %s", n, url), nil
}

func (m *MergeQueue) reverted(t model.Todo, r *model.Revert, line string) {
	m.Log.Line(t, line)
	_, _ = m.Store.UpdateTodo(t.ID, func(x *model.Todo) error { x.Revert, x.Error = r, ""; return nil })
}

// revertByClaude queues a todo asking Claude to undo the change by hand. A
// hub's task on a runner only records the conflict: its hub, which the
// people reviewing the work look at, queues that todo (see UndoTodo).
func (m *MergeQueue) revertByClaude(t model.Todo, p model.Project, sha string, files []string) {
	if t.HubTodoID != "" {
		m.Log.Line(t, "⚠ git revert conflicts with later work in "+strings.Join(files, ", ")+"; the hub queues a task for Claude to undo it by hand")
		_, _ = m.Store.UpdateTodo(t.ID, func(x *model.Todo) error {
			x.RevertConflict = files
			x.Error = "Reverting conflicts with later work in " + strings.Join(files, ", ")
			return nil
		})
		return
	}
	nt, err := UndoTodo(m.Store, t, sha, files)
	if err != nil {
		m.Log.Line(t, "✖ revert: "+err.Error())
		return
	}
	m.Log.Line(t, "⚠ git revert conflicts with later work in "+strings.Join(files, ", ")+"; queued \""+nt.Title+"\" for Claude")
	if m.Kick != nil {
		m.Kick()
	}
}

// UndoTodo queues a todo in t's project asking Claude to undo t, which
// landed as commit sha, by hand, since reverting it conflicts in files, and
// notes it on t.
func UndoTodo(st *store.Store, t model.Todo, sha string, files []string) (model.Todo, error) {
	prompt := fmt.Sprintf("Undo the change an earlier task made, which landed as commit %s (\"%s\"). "+
		"`git revert` conflicts because later work changed the same code (%s), so do it by hand: remove that "+
		"change's behaviour while keeping everything added since working. Run `git show %s` to see the "+
		"change.\n\nThe earlier task was:\n\n%s", gitops.ShortSHA(sha), taskName(t), strings.Join(files, ", "), sha, quote(t.Prompt))
	nt, err := st.CreateTodo(model.Todo{ProjectID: t.ProjectID, CreatedBy: t.CreatedBy, Title: "Undo: " + taskName(t), Prompt: prompt})
	if err == nil {
		nt, err = st.SetStatus(nt.ID, model.StatusQueued, "")
	}
	if err != nil {
		return nt, err
	}
	_, _ = st.UpdateTodo(t.ID, func(x *model.Todo) error {
		x.Error = "Reverting conflicts with later work, so Claude got a task to undo it by hand: " + nt.Title
		return nil
	})
	return nt, nil
}

func quote(s string) string {
	return "> " + strings.ReplaceAll(strings.TrimSpace(s), "\n", "\n> ")
}
