package auth

import (
	"errors"
	"os"

	"github.com/klahr/dash/internal/fsutil"
)

// LoadDotEnv reads KEY=VALUE lines from path into the process environment.
// Variables already set in the environment win, so `DASH_PASSWORD=… dash`
// overrides the file. A missing file is not an error.
//
// The format is fsutil.ParseEnv's: blank lines, # comments, an optional
// `export ` prefix, and values wrapped in single or double quotes. Lines
// that aren't KEY=VALUE are skipped, so a stray line doesn't stop Dash
// from starting.
func LoadDotEnv(path string) error {
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer f.Close()

	pairs, err := fsutil.ParseEnv(f, true)
	if err != nil {
		return err
	}
	for _, kv := range pairs {
		if _, set := os.LookupEnv(kv[0]); !set {
			os.Setenv(kv[0], kv[1])
		}
	}
	return nil
}
