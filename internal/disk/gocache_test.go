package disk

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func writeCacheFile(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
}

func exists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

func TestCleanGoCache(t *testing.T) {
	dir := t.TempDir()
	for _, f := range []string{"00/a-d", "ff/exe-d/tool", "README", "trim.txt", "fuzz/corpus", "zz/other"} {
		writeCacheFile(t, filepath.Join(dir, f))
	}
	if err := cleanGoCache(context.Background(), dir); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"00/a-d", "ff/exe-d"} {
		if exists(filepath.Join(dir, f)) {
			t.Errorf("%s is still there", f)
		}
	}
	for _, f := range []string{"00", "ff", "README", "trim.txt", "fuzz/corpus", "zz/other"} {
		if !exists(filepath.Join(dir, f)) {
			t.Errorf("%s is gone", f)
		}
	}
	if left, _ := filepath.Glob(filepath.Join(dir, trimmedPrefix+"*")); len(left) > 0 {
		t.Errorf("left behind: %v", left)
	}
	if err := cleanGoCache(context.Background(), filepath.Join(dir, "none")); err != nil {
		t.Errorf("no cache yet: %v", err)
	}
}

// A task that can replace the cache folder may link it to another folder
// with entries named 00 to ff: that one is left alone. A link to a real
// cache is the user's, and is followed.
func TestCleanGoCacheLinked(t *testing.T) {
	for _, tc := range []struct {
		name  string
		files []string
		clean bool
	}{
		{"git objects", []string{"pack/p"}, false},
		{"no trim.txt", []string{"README"}, false},
		{"no README", []string{"trim.txt"}, false},
		{"not files", []string{"README/x", "trim.txt/x"}, false},
		{"Go cache", []string{"README", "trim.txt"}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			target := t.TempDir()
			for _, f := range append(tc.files, "00/a", "ff/b") {
				writeCacheFile(t, filepath.Join(target, f))
			}
			link := filepath.Join(t.TempDir(), "go-build")
			if err := os.Symlink(target, link); err != nil {
				t.Skipf("no symlinks here: %v", err)
			}
			if err := cleanGoCache(context.Background(), link); (err == nil) != tc.clean {
				t.Errorf("error = %v, want cleaned %v", err, tc.clean)
			}
			for _, f := range []string{"00/a", "ff/b"} {
				if exists(filepath.Join(target, f)) == tc.clean {
					t.Errorf("%s: want cleaned %v", f, tc.clean)
				}
			}
			if left, _ := filepath.Glob(filepath.Join(target, trimmedPrefix+"*")); len(left) > 0 {
				t.Errorf("left behind: %v", left)
			}
		})
	}
}

// Every entry leaves the cache before the slow delete begins, so a build
// that starts during it never finds an entry that is then deleted; a delete
// cut short is finished when the cache is next measured.
func TestCleanGoCacheMovesEntriesBeforeDeleting(t *testing.T) {
	dir := t.TempDir()
	for _, f := range []string{"00/a-d", "ff/b-d", "README", "trim.txt"} {
		writeCacheFile(t, filepath.Join(dir, f))
	}
	stopped, cancel := context.WithCancel(context.Background())
	cancel() // stops the delete before it removes anything
	if err := cleanGoCache(stopped, dir); err == nil {
		t.Fatal("no error from a delete cut short")
	}
	if exists(filepath.Join(dir, "00/a-d")) || exists(filepath.Join(dir, "ff/b-d")) {
		t.Error("entries still in the cache when the delete began")
	}
	left := func() []string {
		l, _ := filepath.Glob(filepath.Join(dir, trimmedPrefix+"*", "*", "*"))
		return l
	}
	if len(left()) != 2 {
		t.Fatalf("moved aside: %v, want both entries", left())
	}

	writeCacheFile(t, filepath.Join(dir, "00/new-d")) // a build since
	busy := true
	m := &Monitor{
		GoCache: func(context.Context) (string, error) { return dir, nil },
		Busy:    func() bool { return busy },
	}
	if _, _, err := m.measureGoCache(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(left()) != 2 {
		t.Errorf("deleted while a task was running: %v left", left())
	}
	busy = false
	if _, size, err := m.measureGoCache(context.Background()); err != nil || size == 0 {
		t.Fatalf("measure: size %d, %v", size, err)
	}
	if len(left()) != 0 {
		t.Errorf("not deleted: %v", left())
	}
	if !exists(filepath.Join(dir, "00/new-d")) {
		t.Error("a new entry was deleted")
	}
}

// hookCtx calls hook each time its Err is asked for: between two deletes.
type hookCtx struct {
	context.Context
	hook func()
}

func (c hookCtx) Err() error {
	c.hook()
	return c.Context.Err()
}

// A task that can write to the cache may swap a folder there for a link
// after the runner listed it: what the link points to must survive.
func TestRemoveTrimmedSwappedForLink(t *testing.T) {
	dir, target := t.TempDir(), t.TempDir()
	files := []string{"id_file", "00/a", "project/main.go"}
	for _, f := range files {
		writeCacheFile(t, filepath.Join(target, f))
	}
	link := filepath.Join(dir, "probe")
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("no symlinks here: %v", err)
	}
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	first, second := filepath.Join(dir, trimmedPrefix+"0"), filepath.Join(dir, trimmedPrefix+"1")
	writeCacheFile(t, filepath.Join(first, "00/a-d"))
	writeCacheFile(t, filepath.Join(second, "00/b-d"))

	swapped := false
	ctx := hookCtx{context.Background(), func() {
		if swapped {
			return
		}
		swapped = true // the listing is done, the first folder is next
		if err := os.RemoveAll(second); err != nil {
			t.Error(err)
		}
		if err := os.Symlink(target, second); err != nil {
			t.Error(err)
		}
	}}
	if err := removeTrimmed(ctx, dir); err != nil {
		t.Error(err)
	}
	if !swapped {
		t.Fatal("the folder was never swapped")
	}
	for _, f := range files {
		if !exists(filepath.Join(target, f)) {
			t.Errorf("%s, outside the cache, was deleted", f)
		}
	}
	if exists(first) || exists(second) {
		t.Error("the trimmed folders are still there")
	}
}
