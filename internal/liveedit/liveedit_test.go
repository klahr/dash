package liveedit

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/klahr/dash/internal/gitops"
	"github.com/klahr/dash/internal/testgit"
)

func TestMain(m *testing.M) { os.Exit(testgit.Run(m)) }

func worktree(t *testing.T) (*gitops.Git, string) {
	t.Helper()
	ctx, g := context.Background(), gitops.New(nil)
	dir := filepath.Join(t.TempDir(), "repo")
	if err := g.InitRepo(ctx, "p", dir, "main"); err != nil {
		t.Fatal(err)
	}
	write(t, dir, "a.css", "red")
	if _, err := g.CommitAll(ctx, "p", dir, "start"); err != nil {
		t.Fatal(err)
	}
	write(t, dir, "setup.out", "made by the setup") // before any edit: not a change
	return g, dir
}

func write(t *testing.T, dir, name, s string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(s), 0o644); err != nil {
		t.Fatal(err)
	}
}

func read(t *testing.T, dir, name string) string {
	b, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		return "<missing>"
	}
	return string(b)
}

// edit is a run that writes name, waiting for go_ to close first (nil: at once).
func edit(t *testing.T, dir, name, s string, go_ chan struct{}) Run {
	return func(ctx context.Context, progress func(string)) (string, error) {
		if go_ != nil {
			select {
			case <-go_:
			case <-ctx.Done():
				return "", ctx.Err()
			}
		}
		progress("Edit " + name)
		write(t, dir, name, s)
		return "Changed " + name + ".", nil
	}
}

func waitIdle(t *testing.T, m *Manager, key, dir string) Status {
	t.Helper()
	for i := 0; i < 500; i++ {
		st, err := m.Status(context.Background(), key, dir)
		if err != nil {
			t.Fatal(err)
		}
		if !st.Running {
			return st
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("the edit never finished")
	return Status{}
}

func TestLoop(t *testing.T) {
	ctx := context.Background()
	g, dir := worktree(t)
	m := &Manager{Git: g}
	key := "try:p1"

	if m.Edited(ctx, key) {
		t.Fatal("edited before any run")
	}
	release := make(chan struct{})
	var after []string
	done := make(chan struct{})
	if err := m.Ask(ctx, key, "p", dir, "make it green", []string{"up1"}, edit(t, dir, "a.css", "green", release), func(f []string) { after = f; close(done) }); err != nil {
		t.Fatal(err)
	}
	// One run at a time: another request, Undo and a commit wait.
	if err := m.Ask(ctx, key, "p", dir, "again", nil, edit(t, dir, "a.css", "blue", nil), nil); !errors.Is(err, ErrBusy) {
		t.Fatalf("second ask: %v, want ErrBusy", err)
	}
	if err := m.Undo(ctx, key, dir); !errors.Is(err, ErrBusy) {
		t.Fatalf("undo while running: %v", err)
	}
	if _, _, _, _, err := m.Pending(ctx, key, dir); !errors.Is(err, ErrBusy) {
		t.Fatalf("commit while running: %v", err)
	}
	if st, _ := m.Status(ctx, key, dir); !st.Running || st.Instruction != "make it green" {
		t.Fatalf("status while running: %+v", st)
	}
	if !m.Edited(ctx, key) {
		t.Error("a running edit's worktree isn't kept")
	}
	close(release)
	st := waitIdle(t, m, key, dir)
	<-done
	if !slices.Equal(st.Files, []string{"a.css"}) || !slices.Equal(after, []string{"a.css"}) {
		t.Fatalf("files = %v, after = %v; want a.css (not the setup's output)", st.Files, after)
	}
	if st.Last == nil || st.Last.Reply != "Changed a.css." || len(st.Turns) != 1 || st.Turns[0].Attachments[0] != "up1" {
		t.Fatalf("turns: %+v last %+v", st.Turns, st.Last)
	}
	if !m.Edited(ctx, key) {
		t.Error("uncommitted edits aren't kept")
	}
	if d, _ := m.Diff(ctx, key, dir); d == "" {
		t.Error("no diff")
	}

	// A second run, then Undo: back to green.
	if err := m.Ask(ctx, key, "p", dir, "blue now", nil, edit(t, dir, "b.css", "blue", nil), nil); err != nil {
		t.Fatal(err)
	}
	if st := waitIdle(t, m, key, dir); len(st.Files) != 2 {
		t.Fatalf("files after two runs: %v", st.Files)
	}
	if err := m.Undo(ctx, key, dir); err != nil {
		t.Fatal(err)
	}
	if read(t, dir, "b.css") != "<missing>" || read(t, dir, "a.css") != "green" {
		t.Fatalf("undo: a=%q b=%q", read(t, dir, "a.css"), read(t, dir, "b.css"))
	}
	if st, _ := m.Status(ctx, key, dir); len(st.Turns) != 1 {
		t.Fatalf("turns after undo: %d", len(st.Turns))
	}

	// Pending holds the session; Committed forgets the runs, not the files.
	base, cur, turns, rel, err := m.Pending(ctx, key, dir)
	if err != nil || base == "" || cur == "" || len(turns) != 1 {
		t.Fatalf("pending: %v %q %q %d", err, base, cur, len(turns))
	}
	if err := m.Ask(ctx, key, "p", dir, "x", nil, edit(t, dir, "c.css", "x", nil), nil); !errors.Is(err, ErrBusy) {
		t.Fatalf("ask during a commit: %v", err)
	}
	m.Committed(ctx, key)
	rel()
	if m.Edited(ctx, key) || read(t, dir, "a.css") != "green" {
		t.Fatal("committed edits still count, or were lost")
	}

	// Discard all: two runs, back to before the first.
	for _, c := range []string{"one", "two"} {
		if err := m.Ask(ctx, key, "p", dir, c, nil, edit(t, dir, "a.css", c, nil), nil); err != nil {
			t.Fatal(err)
		}
		waitIdle(t, m, key, dir)
	}
	if err := m.Discard(ctx, key, dir); err != nil {
		t.Fatal(err)
	}
	if read(t, dir, "a.css") != "green" || m.Edited(ctx, key) {
		t.Fatalf("discard: a=%q", read(t, dir, "a.css"))
	}
	if err := m.Undo(ctx, key, dir); !errors.Is(err, ErrNothing) {
		t.Fatalf("undo with nothing: %v", err)
	}
	if out, _ := g.Snapshot(ctx, "p", dir, "", "x"); out == "" {
		t.Fatal("snapshot")
	}
}

// A run that fails or times out is kept (it may have changed files), with its error.
func TestFailedRunKept(t *testing.T) {
	ctx := context.Background()
	g, dir := worktree(t)
	m := &Manager{Git: g, Timeout: 50 * time.Millisecond}
	block := make(chan struct{})
	defer close(block)
	if err := m.Ask(ctx, "k", "p", dir, "slow", nil, func(ctx context.Context, _ func(string)) (string, error) {
		write(t, dir, "a.css", "half")
		<-ctx.Done()
		return "", ctx.Err()
	}, nil); err != nil {
		t.Fatal(err)
	}
	st := waitIdle(t, m, "k", dir)
	if st.Last == nil || st.Last.Error == "" || !slices.Equal(st.Files, []string{"a.css"}) {
		t.Fatalf("status: %+v", st)
	}
	if err := m.Undo(ctx, "k", dir); err != nil || read(t, dir, "a.css") != "red" {
		t.Fatalf("undo: %v, a=%q", err, read(t, dir, "a.css"))
	}
}
