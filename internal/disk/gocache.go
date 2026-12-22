package disk

import (
	"context"
	"errors"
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
func cleanGoCache(ctx context.Context, dir string) error {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	aside, err := os.MkdirTemp(dir, trimmedPrefix+"*")
	if err != nil {
		return err
	}
	var errs []error
	for _, e := range entries {
		if !e.IsDir() || !isHexPair(e.Name()) {
			continue // go's own files (trim.txt, …) and the fuzz corpus
		}
		from := filepath.Join(dir, e.Name())
		if err := os.Rename(from, filepath.Join(aside, e.Name())); err != nil {
			errs = append(errs, err)
			continue
		}
		// go makes these folders only as it starts: one that already
		// started needs them back to write to.
		if err := os.Mkdir(from, 0o777); err != nil && !errors.Is(err, fs.ErrExist) {
			errs = append(errs, err)
		}
	}
	return errors.Join(append(errs, removeTrimmed(ctx, dir))...)
}

// removeTrimmed deletes the entries that trims moved aside in the Go build
// cache dir, until ctx ends (the next call deletes the rest).
func removeTrimmed(ctx context.Context, dir string) error {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var errs []error
	for _, e := range entries {
		if !e.IsDir() || !strings.HasPrefix(e.Name(), trimmedPrefix) {
			continue
		}
		aside := filepath.Join(dir, e.Name())
		subs, err := os.ReadDir(aside)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		for _, s := range subs {
			if ctx.Err() != nil {
				return errors.Join(append(errs, ctx.Err())...)
			}
			if err := os.RemoveAll(filepath.Join(aside, s.Name())); err != nil {
				errs = append(errs, err)
			}
		}
		if err := os.RemoveAll(aside); err != nil {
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
