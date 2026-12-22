package testload

import (
	"os"
	"strconv"
	"strings"
)

// loadAverage is the load average over the last minute.
func loadAverage() (float64, bool) {
	raw, err := os.ReadFile("/proc/loadavg")
	if err != nil {
		return 0, false
	}
	first, _, _ := strings.Cut(string(raw), " ")
	load, err := strconv.ParseFloat(first, 64)
	return load, err == nil
}
