package disk

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// trimmedPrefix starts the name of the folder, inside the Go build cache,
// that a trim moves the cache's entries to before it deletes them.
const trimmedPrefix = "dash-trimmed-"

// cleanGoCache empties the Go build cache dir as `go clean -cache` does,
// but safely for a build that starts meanwhile. Deleting a large cache
// takes minutes, and a build that finds an entry whose file is then deleted
// fails. So the entries (dir's folders 00 to ff) are first moved aside,
// which takes a moment, and deleted there: a build that starts during the
// delete sees an empty cache. They stay inside dir, which may be a mount or
// a link, or have a parent that can't be written.
//
// A sandboxed task may be able to write to the cache, and so swap a folder
// in it for a symlink at any moment. Everything in dir is therefore reached
// through an os.Root, which never follows a link out of it.
//
// dir itself may be a link (the user may keep the cache elsewhere), but a
// task may be able to replace it with one too, to a folder it can't write,
// such as a repository's .git/objects, which has folders 00 to ff as well.
// So only a folder with the files go keeps in its cache is emptied.
func cleanGoCache(ctx context.Context, dir string) error {
	root, err := os.OpenRoot(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer root.Close()
	if err := checkGoCache(root); err != nil {
		return err
	}
	entries, err := fs.ReadDir(root.FS(), ".")
	if err != nil {
		return err
	}
	aside := trimmedPrefix + rand.Text()
	if err := root.Mkdir(aside, 0o700); err != nil {
		return err
	}
	var errs []error
	for _, e := range entries {
		if !e.IsDir() || !isHexPair(e.Name()) {
			continue // go's own files (trim.txt, …) and the fuzz corpus
		}
		if err := root.Rename(e.Name(), filepath.Join(aside, e.Name())); err != nil {
			errs = append(errs, err)
			continue
		}
		// go makes these folders only as it starts: one that already
		// started needs them back to write to.
		if err := root.Mkdir(e.Name(), 0o777); err != nil && !errors.Is(err, fs.ErrExist) {
			errs = append(errs, err)
		}
	}
	return errors.Join(append(errs, removeTrimmedIn(ctx, root))...)
}

// checkGoCache returns an error unless root has the files that go writes in
// its build cache. It looks in the open folder, not at a path, so what it
// checked is what is emptied.
func checkGoCache(root *os.Root) error {
	for _, name := range []string{"README", "trim.txt"} {
		fi, err := root.Lstat(name)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		if err != nil || !fi.Mode().IsRegular() {
			return fmt.Errorf("%s doesn't look like a Go build cache (no %s file): not emptied", root.Name(), name)
		}
	}
	return nil
}

// removeTrimmed deletes the entries that trims moved aside in the Go build
// cache dir, until ctx ends (the next call deletes the rest).
func removeTrimmed(ctx context.Context, dir string) error {
	root, err := os.OpenRoot(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer root.Close()
	return removeTrimmedIn(ctx, root)
}

// removeTrimmedIn is removeTrimmed for a cache that is already open.
func removeTrimmedIn(ctx context.Context, root *os.Root) error {
	entries, err := fs.ReadDir(root.FS(), ".")
	if err != nil {
		return err
	}
	var errs []error
	for _, e := range entries {
		if !e.IsDir() || !strings.HasPrefix(e.Name(), trimmedPrefix) {
			continue
		}
		// One entry folder at a time, to stop between them when ctx ends.
		// Their names are known, so the folder isn't opened to list it: by
		// now it may be something else (a link, or a pipe that blocks).
		for i := range 256 {
			if ctx.Err() != nil {
				return errors.Join(append(errs, ctx.Err())...)
			}
			// What can't be deleted here fails again, and is reported, below.
			_ = root.RemoveAll(filepath.Join(e.Name(), fmt.Sprintf("%02x", i)))
		}
		// If the folder was swapped for a link, this removes only the link.
		if err := root.RemoveAll(e.Name()); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// isHexPair reports whether name is one of the Go build cache's entry
// folders, 00 to ff.
func isHexPair(name string) bool {
	hex := func(c byte) bool { return '0' <= c && c <= '9' || 'a' <= c && c <= 'f' }
	return len(name) == 2 && hex(name[0]) && hex(name[1])
}
