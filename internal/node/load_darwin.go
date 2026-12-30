package node

import (
	"encoding/binary"

	"golang.org/x/sys/unix"
)

// loadAverage is how many programs wanted to run over the last minute.
func loadAverage() float64 {
	b, err := unix.SysctlRaw("vm.loadavg") // three uint32, then the scale as a long
	if err != nil || len(b) < 24 {
		return 0
	}
	scale := binary.NativeEndian.Uint64(b[16:])
	if scale == 0 {
		return 0
	}
	return float64(binary.NativeEndian.Uint32(b)) / float64(scale)
}
