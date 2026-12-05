package gitops

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestNameListKeepsSpaces(t *testing.T) {
	got := nameList("a\x00 lead\x00trail \x00\x00b c")
	want := []string{"a", " lead", "trail ", "b c"}
	if !slices.Equal(got, want) {
		t.Fatalf("nameList = %q, want %q", got, want)
	}
	if got := nameList(""); got != nil {
		t.Fatalf("nameList(\"\") = %q, want nil", got)
	}
}

func writeIn(t *testing.T, dir, name, content string) {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func readIn(t *testing.T, dir, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		return "<missing>"
	}
	return string(b)
}

// liveRepo is a repository on main with a.css and app.js committed, an
// ignored node_modules, and a detached worktree of it, as a commit preview has.
func liveRepo(t *testing.T) (g *Git, repo, wt string) {
	t.Helper()
	ctx := testCtx(t)
	g = New(nil)
	repo = filepath.Join(t.TempDir(), "repo")
	if err := g.InitRepo(ctx, "p", repo, "main"); err != nil {
		t.Fatal(err)
	}
	writeIn(t, repo, ".gitignore", "node_modules/\n")
	writeIn(t, repo, "a.css", "button { color: red; }\n")
	writeIn(t, repo, "app.js", "line 1\nline 2\nline 3\n")
	if _, err := g.CommitAll(ctx, "p", repo, "start"); err != nil {
		t.Fatal(err)
	}
	wt = filepath.Join(t.TempDir(), "wt")
	if err := g.AddDetachedWorktree(ctx, "p", repo, wt, "main"); err != nil {
		t.Fatal(err)
	}
	writeIn(t, wt, "node_modules/x.js", "installed")
	writeIn(t, wt, "build.out", "made by setup") // not ignored: noise the changes mustn't count
	return g, repo, wt
}

func TestSnapshotRestore(t *testing.T) {
	t.Parallel()
	ctx := testCtx(t)
	g, _, wt := liveRepo(t)

	base, err := g.Snapshot(ctx, "p", wt, "", "base")
	if err != nil {
		t.Fatal(err)
	}
	writeIn(t, wt, "a.css", "button { color: green; }\n")
	writeIn(t, wt, "new/b.css", "p {}\n")
	if err := os.Remove(filepath.Join(wt, "app.js")); err != nil {
		t.Fatal(err)
	}
	cur, err := g.Snapshot(ctx, "p", wt, "", "cur")
	if err != nil {
		t.Fatal(err)
	}
	files, err := g.ChangedBetween(ctx, "p", wt, base, cur)
	if err != nil {
		t.Fatal(err)
	}
	// ChangedSince lists the same without a snapshot (build.out, untracked
	// before, isn't one).
	since, err := g.ChangedSince(ctx, "p", wt, base)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(since, files) {
		t.Errorf("ChangedSince = %q, want %q", since, files)
	}
	if want := []string{"a.css", "app.js", "new/b.css"}; !slices.Equal(files, want) {
		t.Fatalf("changed = %v, want %v", files, want)
	}
	if d, _ := g.DiffBetween(ctx, "p", wt, base, cur); !strings.Contains(d, "+button { color: green; }") {
		t.Fatalf("diff:\n%s", d)
	}
	// The worktree's index wasn't touched by the snapshots.
	if st, _ := g.git(ctx, "p", wt, "diff", "--cached", "--name-only"); strings.TrimSpace(st) != "" {
		t.Fatalf("index changed: %q", st)
	}

	if err := g.RestoreSnapshot(ctx, "p", wt, base); err != nil {
		t.Fatal(err)
	}
	if got := readIn(t, wt, "a.css"); got != "button { color: red; }\n" {
		t.Errorf("a.css = %q", got)
	}
	if got := readIn(t, wt, "app.js"); got != "line 1\nline 2\nline 3\n" {
		t.Errorf("app.js = %q", got)
	}
	if _, err := os.Stat(filepath.Join(wt, "new")); !os.IsNotExist(err) {
		t.Errorf("new/ still there: %v", err)
	}
	if readIn(t, wt, "node_modules/x.js") != "installed" || readIn(t, wt, "build.out") != "made by setup" {
		t.Error("restore touched files the edits didn't")
	}
	// And forward again, to the later snapshot (redo is a restore too).
	if err := g.RestoreSnapshot(ctx, "p", wt, cur); err != nil {
		t.Fatal(err)
	}
	if readIn(t, wt, "a.css") != "button { color: green; }\n" || readIn(t, wt, "app.js") != "<missing>" {
		t.Error("restoring the later snapshot didn't bring its files back")
	}

	if err := g.KeepRef(ctx, "p", wt, "refs/dash/live/k/1", cur); err != nil {
		t.Fatal(err)
	}
	if err := g.KeepRef(ctx, "p", wt, "refs/heads/main", cur); err == nil {
		t.Error("KeepRef moved a branch")
	}
	if err := g.DropRefs(ctx, "p", wt, "refs/dash/live/k/"); err != nil {
		t.Fatal(err)
	}
	if out, _ := g.git(ctx, "p", wt, "for-each-ref", "refs/dash/"); strings.TrimSpace(out) != "" {
		t.Errorf("refs left: %s", out)
	}
}

func TestRebaseSnapshot(t *testing.T) {
	t.Parallel()
	testRebaseSnapshot(t, false)
}

// A git before 2.40 has no merge-tree --merge-base: a cherry-pick in a
// throwaway worktree does the same.
func TestRebaseSnapshotByCherryPick(t *testing.T) {
	t.Parallel()
	testRebaseSnapshot(t, true)
}

func testRebaseSnapshot(t *testing.T, cherryPick bool) {
	ctx := testCtx(t)
	g, repo, wt := liveRepo(t)
	rebase := g.RebaseSnapshot
	if cherryPick {
		rebase = func(ctx context.Context, projectID, repo, _, cur, onto, msg string) (string, []string, error) {
			return g.cherryPickOnto(ctx, projectID, repo, cur, onto, msg)
		}
	}
	base, err := g.Snapshot(ctx, "p", wt, "", "base")
	if err != nil {
		t.Fatal(err)
	}
	writeIn(t, wt, "a.css", "button { color: green; }\n")
	cur, err := g.Snapshot(ctx, "p", wt, base, "cur") // on base, as liveedit.Pending makes it
	if err != nil {
		t.Fatal(err)
	}

	// main moved on in another file: the edit applies cleanly on top.
	writeIn(t, repo, "app.js", "line 1\nline 2 changed on main\nline 3\n")
	if _, err := g.CommitAll(ctx, "p", repo, "main moves"); err != nil {
		t.Fatal(err)
	}
	main, _ := g.Head(ctx, "p", repo, "main")
	main = strings.TrimSpace(main)
	c, conflicts, err := rebase(ctx, "p", repo, base, cur, main, "Make the button green")
	if err != nil || len(conflicts) != 0 {
		t.Fatalf("clean rebase: %v, conflicts %v", err, conflicts)
	}
	if parent, _ := g.Head(ctx, "p", repo, c+"^"); strings.TrimSpace(parent) != main {
		t.Errorf("parent = %s, want main %s", parent, main)
	}
	files, _ := g.ChangedBetween(ctx, "p", repo, main, c)
	if !slices.Equal(files, []string{"a.css"}) {
		t.Errorf("commit changes %v, want only a.css (not the setup's build.out)", files)
	}
	show := func(rev, path string) string {
		out, err := testCommand(t, "git", "-C", repo, "show", rev+":"+path).Output()
		if err != nil {
			t.Fatalf("show %s:%s: %v", rev, path, err)
		}
		return string(out)
	}
	if got := show(c, "app.js"); !strings.Contains(got, "changed on main") {
		t.Errorf("main's change lost: %q", got)
	}

	// main changed the same line: the commit has the conflict in it, and says so.
	writeIn(t, repo, "a.css", "button { color: blue; }\n")
	if _, err := g.CommitAll(ctx, "p", repo, "main turns it blue"); err != nil {
		t.Fatal(err)
	}
	main, _ = g.Head(ctx, "p", repo, "main")
	main = strings.TrimSpace(main)
	c, conflicts, err = rebase(ctx, "p", repo, base, cur, main, "Make the button green")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(conflicts, []string{"a.css"}) {
		t.Fatalf("conflicts = %v, want a.css", conflicts)
	}
	if out, _ := g.git(ctx, "p", repo, "worktree", "list"); strings.Count(out, "\n") > 1 {
		t.Errorf("worktrees left: %s", out)
	}
	if got := show(c, "a.css"); !strings.Contains(got, "<<<<<<<") || !strings.Contains(got, "green") || !strings.Contains(got, "blue") {
		t.Errorf("a.css has no conflict markers: %q", got)
	}
}
