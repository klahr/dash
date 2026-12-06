package gitops

import (
	"context"
	"strings"
)

// plumb runs git in repo with extra environment and input, for plumbing
// commands that don't touch any checkout.
func (g *Git) plumb(ctx context.Context, repo string, env []string, stdin []byte, args ...string) (string, error) {
	return g.exec(ctx, runOpts{env: env, stdin: stdin}, "", repo, "git", args...)
}

// CommitFile makes a commit on top of parent that sets path to content and
// changes nothing else, without a checkout: no branch moves and no files
// are written. It returns the new commit and the file's new blob.
func (g *Git) CommitFile(ctx context.Context, projectID, repo, parent, path, content, msg string) (commit, blob string, err error) {
	blob, err = g.plumb(ctx, repo, nil, []byte(content), "hash-object", "-w", "--stdin", "--path", path)
	if err != nil {
		return "", "", err
	}
	mode := "100644"
	if out, _ := g.plumb(ctx, repo, nil, nil, "ls-tree", parent, "--", path); out != "" {
		if f := strings.Fields(out); len(f) > 0 && strings.HasPrefix(f[0], "100") {
			mode = f[0] // keep an executable bit
		}
	}
	err = withTempIndex(func(env []string, _ string) error {
		if _, err := g.plumb(ctx, repo, env, nil, "read-tree", parent); err != nil {
			return err
		}
		if _, err := g.plumb(ctx, repo, env, nil, "update-index", "--add", "--cacheinfo", mode+","+blob+","+path); err != nil {
			return err
		}
		tree, err := g.plumb(ctx, repo, env, nil, "write-tree")
		if err != nil {
			return err
		}
		commit, err = g.commitTree(ctx, projectID, repo, tree, parent, msg)
		return err
	})
	if err != nil {
		return "", "", err
	}
	return commit, blob, nil
}

// PushCommit pushes sha to origin's branch, only as a fast-forward: when
// origin moved on meanwhile, the push is rejected and nothing changes there.
func (g *Git) PushCommit(ctx context.Context, projectID, repo, sha, branch string) error {
	_, err := g.git(ctx, projectID, repo, "push", "origin", sha+":refs/heads/"+branch)
	return err
}
