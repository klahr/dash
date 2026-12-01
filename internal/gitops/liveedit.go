package gitops

// Live edits (see internal/liveedit): Claude changes a preview's worktree
// while its server runs, and each state of the worktree is kept as a
// snapshot, a commit on a scratch ref, so a run can be undone and the
// changes committed or rebased later. Snapshots never touch the worktree's
// index, HEAD or branch: they are made in a throwaway index.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// Snapshot records the worktree dir as it is now (tracked and untracked
// files git doesn't ignore) as a commit with parent ("" for HEAD), and
// returns it. The worktree's own index is left as it is.
func (g *Git) Snapshot(ctx context.Context, projectID, dir, parent, msg string) (string, error) {
	if parent == "" {
		parent = "HEAD"
	}
	var commit string
	err := g.staged(ctx, projectID, dir, parent, func(env []string) error {
		tree, err := g.runEnv(ctx, false, env, projectID, dir, "git", "write-tree")
		if err != nil {
			return err
		}
		commit, err = g.commitTree(ctx, projectID, dir, strings.TrimSpace(tree), parent, msg)
		return err
	})
	return commit, err
}

// WorkTree is the tree object of the files checked out in dir as they are
// now: what committing every change (as CommitAll does: tracked and
// untracked files, not ignored ones) would commit. dir's own index and
// files stay as they are; a copy of the index is used, so the files git
// already knows aren't read again. Two equal trees are the same code, on
// whatever commit.
func (g *Git) WorkTree(ctx context.Context, projectID, dir string) (string, error) {
	var tree string
	err := g.staged(ctx, projectID, dir, "", func(env []string) error {
		out, err := g.runEnv(ctx, false, env, projectID, dir, "git", "write-tree")
		tree = strings.TrimSpace(out)
		return err
	})
	return tree, err
}

// ChangedSince lists the files of the worktree dir (tracked and untracked
// files git doesn't ignore) that differ from commit base, a snapshot. It is
// ChangedBetween(base, Snapshot(…)) without making a commit: what a status
// poll needs.
func (g *Git) ChangedSince(ctx context.Context, projectID, dir, base string) ([]string, error) {
	var files []string
	err := g.staged(ctx, projectID, dir, "HEAD", func(env []string) error {
		out, err := g.runEnv(ctx, false, env, projectID, dir, "git", "diff", "--cached", "--no-renames", "--name-only", "-z", base, "--")
		if err != nil {
			return err
		}
		files = nameList(out)
		return nil
	})
	return files, err
}

// staged calls f with the environment of a throwaway index that holds the
// worktree dir as it is now (git add -A), made from the worktree's own index
// (or from tree when it has none; empty for tree ""), which is left as it is.
func (g *Git) staged(ctx context.Context, projectID, dir, tree string, f func(env []string) error) error {
	tmp, err := os.CreateTemp("", "dash-live-index-*")
	if err != nil {
		return err
	}
	idx := tmp.Name()
	tmp.Close()
	defer os.Remove(idx)
	// Start from the worktree's index: git add then only hashes what changed.
	if real, err := g.gitQuiet(ctx, projectID, dir, "rev-parse", "--path-format=absolute", "--git-path", "index"); err == nil {
		if copyFile(strings.TrimSpace(real), idx) != nil {
			_ = os.Remove(idx)
		}
	} else {
		_ = os.Remove(idx)
	}
	env := []string{"GIT_INDEX_FILE=" + idx}
	if _, err := os.Stat(idx); err != nil && tree != "" {
		if _, err := g.runEnv(ctx, false, env, projectID, dir, "git", "read-tree", tree); err != nil {
			return err
		}
	}
	if _, err := g.runEnv(ctx, false, env, projectID, dir, "git", "add", "-A"); err != nil {
		return err
	}
	return f(env)
}

// nameList splits git's -z list of paths.
func nameList(out string) []string {
	var files []string
	for _, f := range strings.Split(out, "\x00") {
		if f = strings.TrimSpace(f); f != "" {
			files = append(files, f)
		}
	}
	return files
}

// commitTree makes a commit of tree with parent, as Dash commits (see committing).
func (g *Git) commitTree(ctx context.Context, projectID, dir, tree, parent, msg string) (string, error) {
	out, err := g.gitQuiet(ctx, projectID, dir, g.committing(ctx, dir, "commit-tree", tree, "-p", parent, "-m", msg)...)
	return strings.TrimSpace(out), err
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

// KeepRef points ref (refs/dash/…) at commit, so git's garbage collection
// keeps a snapshot.
func (g *Git) KeepRef(ctx context.Context, projectID, dir, ref, commit string) error {
	if !strings.HasPrefix(ref, "refs/dash/") {
		return fmt.Errorf("not a scratch ref: %s", ref)
	}
	_, err := g.gitQuiet(ctx, projectID, dir, "update-ref", ref, commit)
	return err
}

// DropRefs deletes the scratch refs under prefix (refs/dash/…/): one git
// process to list them and one to delete them all, however many there are.
func (g *Git) DropRefs(ctx context.Context, projectID, dir, prefix string) error {
	if !strings.HasPrefix(prefix, "refs/dash/") || !strings.HasSuffix(prefix, "/") {
		return fmt.Errorf("not a scratch ref prefix: %s", prefix)
	}
	out, err := g.gitQuiet(ctx, projectID, dir, "for-each-ref", "--format=%(refname)", prefix)
	if err != nil {
		return err
	}
	var del strings.Builder
	for _, ref := range strings.Fields(out) {
		del.WriteString("delete " + ref + "\n")
	}
	if del.Len() == 0 {
		return nil
	}
	_, err = g.runIn(ctx, false, nil, []byte(del.String()), projectID, dir, "git", "update-ref", "--stdin")
	return err
}

// ChangedBetween lists the files that differ between commits a and b.
func (g *Git) ChangedBetween(ctx context.Context, projectID, dir, a, b string) ([]string, error) {
	out, err := g.gitQuiet(ctx, projectID, dir, "diff", "--no-renames", "--name-only", "-z", a, b, "--")
	if err != nil {
		return nil, err
	}
	return nameList(out), nil
}

// DiffBetween is the patch from commit a to commit b (cut at MaxPatch).
func (g *Git) DiffBetween(ctx context.Context, projectID, dir, a, b string) (string, error) {
	return g.runPatch(ctx, false, projectID, dir, "diff", "--no-color", "--no-ext-diff", a, b, "--")
}

// RestoreSnapshot makes the files of worktree dir that differ from snapshot
// (a commit Snapshot made) as they are there again: changed files are
// written back, files the snapshot hasn't are removed. Ignored files, the
// index and HEAD are left alone.
func (g *Git) RestoreSnapshot(ctx context.Context, projectID, dir, snapshot string) error {
	now, err := g.Snapshot(ctx, projectID, dir, "", "dash: before restoring a live edit")
	if err != nil {
		return err
	}
	files, err := g.ChangedBetween(ctx, projectID, dir, snapshot, now)
	if err != nil || len(files) == 0 {
		return err
	}
	in, err := g.gitQuiet(ctx, projectID, dir, append([]string{"ls-tree", "-r", "-z", "--name-only", snapshot, "--"}, literal(files)...)...)
	if err != nil {
		return err
	}
	keep := map[string]bool{}
	for _, f := range strings.Split(in, "\x00") {
		if f != "" {
			keep[strings.TrimSpace(f)] = true
		}
	}
	var restore []string
	for _, f := range files {
		if keep[f] {
			restore = append(restore, f)
			continue
		}
		p := filepath.Join(dir, filepath.FromSlash(f))
		if !filepath.IsLocal(filepath.FromSlash(f)) {
			continue
		}
		if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		// Folders the file was the last of go with it.
		for d := filepath.Dir(p); d != dir && strings.HasPrefix(d, dir); d = filepath.Dir(d) {
			if os.Remove(d) != nil {
				break
			}
		}
	}
	if len(restore) == 0 {
		return nil
	}
	_, err = g.gitQuiet(ctx, projectID, dir, append([]string{"restore", "--source=" + snapshot, "--worktree", "--"}, literal(restore)...)...)
	return err
}

// literal marks paths as literal pathspecs (no globbing).
func literal(paths []string) []string {
	out := make([]string, len(paths))
	for i, p := range paths {
		out[i] = ":(literal)" + p
	}
	return out
}

// RebaseSnapshot applies the change from snapshot base to snapshot cur
// (whose parent is base) onto commit onto, as one new commit with message
// msg, touching no checkout or ref of repo's. Where onto changed the same
// lines, the commit has the files with conflict markers in them, and
// conflicts lists those files. It uses git merge-tree --merge-base (git
// 2.40), or with an older git a cherry-pick in a throwaway worktree.
func (g *Git) RebaseSnapshot(ctx context.Context, projectID, repo, base, cur, onto, msg string) (commit string, conflicts []string, err error) {
	tree, conflicts, err := g.mergeTreeOnto(ctx, projectID, repo, base, cur, onto)
	if errors.Is(err, ErrNoMergeTree) {
		return g.cherryPickOnto(ctx, projectID, repo, cur, onto, msg)
	}
	if err != nil {
		return "", nil, err
	}
	commit, err = g.commitTree(ctx, projectID, repo, tree, onto, msg)
	return commit, conflicts, err
}

// mergeTreeOnto is the tree of cur's change since base merged onto onto.
func (g *Git) mergeTreeOnto(ctx context.Context, projectID, repo, base, cur, onto string) (tree string, conflicts []string, err error) {
	out, err := g.gitQuiet(ctx, projectID, repo, "merge-tree", "--write-tree", "--name-only", "-z", "--no-messages", "--merge-base="+base, onto, cur)
	if err != nil {
		var ce *CmdError
		var ee *exec.ExitError
		switch {
		case !errors.As(err, &ce) || !errors.As(err, &ee):
			return "", nil, err
		case ee.ExitCode() == 1 && IsSHA(strings.SplitN(ce.Output, "\x00", 2)[0]):
			out, conflicts = ce.Output, ParseMergeTree(ce.Output)
		case ee.ExitCode() == 129 || strings.Contains(ce.Output, "usage: git merge-tree") || strings.Contains(ce.Output, "unknown option"):
			return "", nil, ErrNoMergeTree
		default:
			return "", nil, err
		}
	}
	tree = strings.TrimSpace(strings.SplitN(out, "\x00", 2)[0])
	return strings.TrimSpace(strings.SplitN(tree, "\n", 2)[0]), conflicts, nil
}

// cherryPickOnto is RebaseSnapshot for a git without merge-tree
// --merge-base: cur cherry-picked onto onto in a throwaway worktree, its
// conflicts left in as markers.
func (g *Git) cherryPickOnto(ctx context.Context, projectID, repo, cur, onto, msg string) (commit string, conflicts []string, err error) {
	tmp, err := os.MkdirTemp("", "dash-live-rebase-*")
	if err != nil {
		return "", nil, err
	}
	defer func() {
		g.RemoveDetachedWorktree(context.WithoutCancel(ctx), projectID, repo, tmp)
		_ = os.RemoveAll(tmp)
		g.PruneWorktrees(context.WithoutCancel(ctx), projectID, repo)
	}()
	if err := g.AddDetachedWorktree(ctx, projectID, repo, tmp, onto); err != nil {
		return "", nil, err
	}
	if _, err := g.gitQuiet(ctx, projectID, tmp, g.committing(ctx, tmp, "cherry-pick", "--no-commit", cur)...); err != nil {
		out, uerr := g.gitQuiet(ctx, projectID, tmp, "diff", "--name-only", "-z", "--diff-filter=U")
		if uerr != nil {
			return "", nil, err
		}
		for _, f := range strings.Split(out, "\x00") {
			if f = strings.TrimSpace(f); f != "" {
				conflicts = append(conflicts, f)
			}
		}
		if len(conflicts) == 0 {
			return "", nil, err
		}
	}
	if _, err := g.gitQuiet(ctx, projectID, tmp, "add", "-A"); err != nil {
		return "", nil, err
	}
	tree, err := g.gitQuiet(ctx, projectID, tmp, "write-tree")
	if err != nil {
		return "", nil, err
	}
	commit, err = g.commitTree(ctx, projectID, tmp, strings.TrimSpace(tree), onto, msg)
	return commit, conflicts, err
}

// FastForwardTo moves the worktree dir's branch on to commit, a descendant
// of its HEAD, and checks it out.
func (g *Git) FastForwardTo(ctx context.Context, projectID, dir, commit string) error {
	_, err := g.git(ctx, projectID, dir, "merge", "--ff-only", "-q", commit)
	return err
}
