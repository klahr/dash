// Package testload stretches tests' deadlines on a loaded machine: with
// several checkouts' tests running at once, a step that takes a second alone
// can take a minute, and a fixed deadline then fails a test that works.
package testload

import (
	"os"
	"runtime"
	"strconv"
	"time"
)

// maxLoadFactor bounds how far the load average alone stretches a deadline,
// so a test that really hangs still fails in reasonable time.
const maxLoadFactor = 4

// Slow stretches the deadline d by whichever is larger: $DASH_TEST_SLOW (a
// factor, say 3), or how far the load average is over the CPUs (on Linux and
// macOS), up to 4 times. It never shortens d. A wait that polls can ask
// again as it goes, as the load changes.
func Slow(d time.Duration) time.Duration {
	load, _ := loadAverage()
	return time.Duration(float64(d) * factor(os.Getenv("DASH_TEST_SLOW"), load, runtime.NumCPU()))
}

func factor(env string, load float64, cpus int) float64 {
	f := max(1, min(maxLoadFactor, load/float64(cpus)))
	if v, err := strconv.ParseFloat(env, 64); err == nil && v > f {
		f = v
	}
	return f
}
