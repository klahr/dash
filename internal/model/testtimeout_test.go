package model

import (
	"testing"
	"time"
)

// With no limit set, a run of the Test command gets 20 minutes, and 40 on
// Windows, where the same tests run slower; a limit set applies everywhere.
func TestTestTimeoutDefaultPerOS(t *testing.T) {
	for _, c := range []struct {
		minutes int
		goos    string
		want    time.Duration
	}{
		{0, "linux", 20 * time.Minute},
		{0, "darwin", 20 * time.Minute},
		{0, "windows", 40 * time.Minute},
		{15, "windows", 15 * time.Minute},
		{90, "linux", 90 * time.Minute},
		{1 << 20, "windows", 24 * time.Hour},
	} {
		if got := (Project{TestTimeoutMinutes: c.minutes}).testTimeout(c.goos); got != c.want {
			t.Errorf("%d minutes on %s: %s, want %s", c.minutes, c.goos, got, c.want)
		}
	}
}
