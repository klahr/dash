//go:build !darwin && !linux

package testload

// loadAverage isn't known here; $DASH_TEST_SLOW still stretches deadlines.
func loadAverage() (float64, bool) { return 0, false }
