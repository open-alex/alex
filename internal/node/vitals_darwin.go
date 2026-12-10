//go:build darwin

package node

import (
	"encoding/binary"
	"runtime"

	"golang.org/x/sys/unix"
)

func sampleOSCPU() float64 {
	// BSD struct loadavg on 64-bit Darwin: uint32 ldavg[3] (12 bytes) + padding (4 bytes) + int64 fscale (8 bytes).
	raw, err := unix.SysctlRaw("vm.loadavg")
	if err != nil || len(raw) < 24 {
		return 0
	}
	load1 := binary.LittleEndian.Uint32(raw[0:4])
	fscale := binary.LittleEndian.Uint64(raw[16:24])
	if fscale == 0 {
		return 0
	}
	ratio := (float64(load1) / float64(fscale)) / float64(max(runtime.NumCPU(), 1))
	if ratio < 0 {
		return 0
	}
	if ratio > 1 {
		return 1
	}
	return ratio
}

func sampleOSMemFree() int64 {
	pageSize, err := unix.SysctlUint32("hw.pagesize")
	if err != nil || pageSize == 0 {
		return 0
	}
	freePages, err := unix.SysctlUint32("vm.page_free_count")
	if err != nil {
		return 0
	}
	specPages, specErr := unix.SysctlUint32("vm.page_speculative_count")
	if specErr != nil {
		specPages = 0
	}
	inactivePages, inactErr := unix.SysctlUint32("vm.page_inactive_count")
	if inactErr != nil {
		inactivePages = 0
	}
	return int64(uint64(freePages)+uint64(specPages)+uint64(inactivePages)) * int64(pageSize)
}
