//go:build linux

package node

import (
	"os"
	"runtime"
	"strconv"
	"strings"
)

func sampleOSCPU() float64 {
	raw, err := os.ReadFile("/proc/loadavg")
	if err != nil {
		return 0
	}
	fields := strings.Fields(string(raw))
	if len(fields) == 0 {
		return 0
	}
	load1, err := strconv.ParseFloat(fields[0], 64)
	if err != nil {
		return 0
	}
	ratio := load1 / float64(max(runtime.NumCPU(), 1))
	if ratio < 0 {
		return 0
	}
	if ratio > 1 {
		return 1
	}
	return ratio
}

func sampleOSMemFree() int64 {
	raw, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return 0
	}
	for line := range strings.SplitSeq(string(raw), "\n") {
		if rest, ok := strings.CutPrefix(line, "MemAvailable:"); ok {
			fields := strings.Fields(rest)
			if len(fields) > 0 {
				kb, parseErr := strconv.ParseInt(fields[0], 10, 64)
				if parseErr == nil {
					return kb * 1024
				}
			}
			break
		}
	}
	return 0
}
