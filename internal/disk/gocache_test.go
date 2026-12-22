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
	for _, f := range []string{"00/a-d", "ff/exe-d/tool", "trim.txt", "fuzz/corpus", "zz/other"} {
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
	for _, f := range []string{"00", "ff", "trim.txt", "fuzz/corpus", "zz/other"} {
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

// Every entry leaves the cache before the slow delete begins, so a build
// that starts during it never finds an entry that is then deleted; a delete
// cut short is finished when the cache is next measured.
func TestCleanGoCacheMovesEntriesBeforeDeleting(t *testing.T) {
	dir := t.TempDir()
	writeCacheFile(t, filepath.Join(dir, "00/a-d"))
	writeCacheFile(t, filepath.Join(dir, "ff/b-d"))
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
	m := &Monitor{GoCache: func(context.Context) (string, error) { return dir, nil }}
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
