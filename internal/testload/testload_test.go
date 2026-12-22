package testload

import (
	"runtime"
	"testing"
)

func TestFactor(t *testing.T) {
	for _, c := range []struct {
		env  string
		load float64
		want float64
	}{
		{"", 0, 1},
		{"", 6, 1},
		{"", 24, 2},
		{"", 160, 4},
		{"3", 6, 3},
		{"3", 160, 4},
		{"8", 160, 8},
		{"0.5", 6, 1},
		{"junk", 24, 2},
	} {
		if got := factor(c.env, c.load, 12); got != c.want {
			t.Errorf("factor(%q, load %v, 12 CPUs) = %v, want %v", c.env, c.load, got, c.want)
		}
	}
}

// The load average can be read, and is a plausible number (not a wrongly
// decoded one), where Slow says it uses it.
func TestLoadAverage(t *testing.T) {
	load, ok := loadAverage()
	if want := runtime.GOOS == "linux" || runtime.GOOS == "darwin"; ok != want {
		t.Fatalf("loadAverage ok = %v on %s, want %v", ok, runtime.GOOS, want)
	}
	if load < 0 || load > 100_000 {
		t.Errorf("load average %v", load)
	}
	t.Logf("load average %v", load)
}
