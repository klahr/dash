package gitops

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

// A repository copied from the template is one InitRepo would have made: a
// work tree on the branch, with one commit, that worktrees can branch
// from. A folder with files in it is seeded with git as before.
func TestRepoTemplate(t *testing.T) {
	useRepoTemplate.Store(true)
	t.Cleanup(func() { useRepoTemplate.Store(false) })
	ctx := context.Background()
	g := New(nil)
	root := t.TempDir()

	a, b := filepath.Join(root, "a"), filepath.Join(root, "b")
	for _, p := range []string{a, b} {
		seeded, err := g.SeedRepo(ctx, "", p, "trunk")
		if err != nil || !seeded {
			t.Fatalf("SeedRepo(%s) = %v, %v; want seeded", p, seeded, err)
		}
	}
	if !g.isRepoRoot(ctx, "", b) {
		t.Fatalf("%s isn't a repository", b)
	}
	if br, err := g.git(ctx, "", b, "symbolic-ref", "--short", "HEAD"); err != nil || br != "trunk" {
		t.Fatalf("HEAD = %q, %v; want trunk", br, err)
	}
	ha, _ := g.Head(ctx, "", a, "HEAD")
	hb, err := g.Head(ctx, "", b, "HEAD")
	if err != nil || hb != ha {
		t.Fatalf("copies' HEADs: %q and %q (%v); want the template's commit in both", ha, hb, err)
	}
	if _, err := g.git(ctx, "", b, "worktree", "add", "-q", "-b", "x", filepath.Join(root, "wt"), "trunk"); err != nil {
		t.Fatal(err)
	}
	if _, err := g.git(ctx, "", b, "fsck", "--strict"); err != nil {
		t.Fatal(err)
	}
	// Seeding again leaves the repository as it is.
	if seeded, err := g.SeedRepo(ctx, "", b, "trunk"); err != nil || seeded {
		t.Fatalf("SeedRepo on a seeded repository = %v, %v; want not seeded", seeded, err)
	}

	// A folder with files is a project's own: git init in it, not a copy.
	c := filepath.Join(root, "c")
	if err := os.MkdirAll(c, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(c, "keep.txt"), []byte("mine\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if seeded, err := g.SeedRepo(ctx, "", c, "trunk"); err != nil || !seeded {
		t.Fatalf("SeedRepo(c) = %v, %v; want seeded", seeded, err)
	}
	if !g.isRepoRoot(ctx, "", c) {
		t.Fatalf("%s isn't a repository", c)
	}
	if _, err := os.Stat(filepath.Join(c, "keep.txt")); err != nil {
		t.Fatal(err)
	}
}
