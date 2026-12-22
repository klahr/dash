package testload

import (
	"encoding/binary"

	"golang.org/x/sys/unix"
)

// loadAverage is the load average over the last minute. The kernel returns
// a struct loadavg: three uint32 fixed-point averages, 4 bytes of padding
// and the int64 scale to divide them by.
func loadAverage() (float64, bool) {
	raw, err := unix.SysctlRaw("vm.loadavg")
	if err != nil || len(raw) < 24 {
		return 0, false
	}
	scale := binary.NativeEndian.Uint64(raw[16:])
	if scale == 0 {
		return 0, false
	}
	return float64(binary.NativeEndian.Uint32(raw)) / float64(scale), true
}
