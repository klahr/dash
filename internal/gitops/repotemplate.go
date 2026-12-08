package gitops

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

// Tests make many new repositories, and InitRepo starts eight git processes
// for each one. Starting a process is slow on Windows (around a tenth of a
// second under load), so a test binary that calls UseRepoTemplateInTests
// seeds one repository per branch name once and copies its .git for every
// later new repository instead.

var (
	useRepoTemplate atomic.Bool

	repoTemplatesMu sync.Mutex
	repoTemplates   = map[string]*repoTemplate{} // branch -> template
)

// repoTemplate is a seeded repository's .git folder, read into memory.
type repoTemplate struct {
	once  sync.Once
	files []templateFile
	err   error
}

type templateFile struct {
	rel  string // slash-separated, relative to .git
	dir  bool
	data []byte
}

// UseRepoTemplateInTests makes InitRepo and SeedRepo copy a repository
// seeded once into a new, empty folder instead of running git for it. Only
// a folder that is missing or empty is copied into; anything else is seeded
// for real. It panics outside a test binary (built by go test): production
// always runs git. Call it from TestMain, before any test runs.
func UseRepoTemplateInTests() {
	if !testing.Testing() {
		panic("gitops: the repository template is for tests only")
	}
	useRepoTemplate.Store(true)
}

// copyRepoTemplate seeds path from the template for branch, if the template
// is on and path is a new folder. copied reports whether it did.
func (g *Git) copyRepoTemplate(ctx context.Context, path, branch string) (copied bool, err error) {
	if !useRepoTemplate.Load() || branch == "" || g.SignCommits || !emptyOrMissing(path) {
		return false, nil
	}
	repoTemplatesMu.Lock()
	tpl := repoTemplates[branch]
	if tpl == nil {
		tpl = &repoTemplate{}
		repoTemplates[branch] = tpl
	}
	repoTemplatesMu.Unlock()
	// Not canceled with the first caller's context: every later one shares
	// the result.
	tpl.once.Do(func() { tpl.files, tpl.err = g.buildRepoTemplate(context.WithoutCancel(ctx), branch) })
	if tpl.err != nil {
		return false, tpl.err
	}
	gitDir := filepath.Join(path, ".git")
	for _, f := range tpl.files {
		p := filepath.Join(gitDir, filepath.FromSlash(f.rel))
		if f.dir {
			err = os.MkdirAll(p, 0o755)
		} else {
			err = os.WriteFile(p, f.data, 0o644)
		}
		if err != nil {
			return false, err
		}
	}
	return true, nil
}

// buildRepoTemplate seeds a repository on branch in a temporary folder, with
// git, and returns its .git folder's files (without the sample hooks).
func (g *Git) buildRepoTemplate(ctx context.Context, branch string) ([]templateFile, error) {
	dir, err := os.MkdirTemp("", "dash-repo-template-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	repo := filepath.Join(dir, "repo")
	if _, err := g.seedRepo(ctx, "", repo, branch); err != nil {
		return nil, err
	}
	gitDir := filepath.Join(repo, ".git")
	files := []templateFile{{rel: ".", dir: true}}
	// The commit may leave git's auto maintenance running, detached
	// (maintenance.autoDetach): it takes a lock file in .git for a moment
	// and finds nothing to do in a one-commit repository. A lock isn't part
	// of the repository, and a file gone by the time it is read was one.
	err = filepath.WalkDir(gitDir, func(p string, d fs.DirEntry, err error) error {
		if errors.Is(err, fs.ErrNotExist) && p != gitDir {
			return nil
		}
		if err != nil || p == gitDir {
			return err
		}
		rel, err := filepath.Rel(gitDir, p)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if d.IsDir() {
			files = append(files, templateFile{rel: rel, dir: true})
			return nil
		}
		if strings.HasPrefix(rel, "hooks/") || strings.HasSuffix(rel, ".lock") {
			return nil // git's samples (nothing runs them), and locks
		}
		data, err := os.ReadFile(p)
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		files = append(files, templateFile{rel: rel, data: data})
		return err
	})
	if err != nil {
		return nil, err
	}
	return files, nil
}

// emptyOrMissing reports whether path is missing or an empty folder.
func emptyOrMissing(path string) bool {
	entries, err := os.ReadDir(path)
	if errors.Is(err, fs.ErrNotExist) {
		return true
	}
	return err == nil && len(entries) == 0
}
