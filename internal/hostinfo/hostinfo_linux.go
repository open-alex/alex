//go:build linux

package hostinfo

import (
	"os"
	"strconv"
	"strings"
)

// SampleMemTotal returns physical memory capacity in bytes from /proc/meminfo.
func SampleMemTotal() int64 {
	raw, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return 0
	}
	for line := range strings.SplitSeq(string(raw), "\n") {
		if rest, ok := strings.CutPrefix(line, "MemTotal:"); ok {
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

func sampleOSVersion() string {
	raw, err := os.ReadFile("/etc/os-release")
	if err != nil {
		return ""
	}
	var name, ver string
	for line := range strings.SplitSeq(string(raw), "\n") {
		if v, ok := strings.CutPrefix(line, "PRETTY_NAME="); ok {
			return strings.Trim(strings.TrimSpace(v), `"`)
		}
		if v, ok := strings.CutPrefix(line, "NAME="); ok {
			name = strings.Trim(strings.TrimSpace(v), `"`)
		}
		if v, ok := strings.CutPrefix(line, "VERSION_ID="); ok {
			ver = strings.Trim(strings.TrimSpace(v), `"`)
		}
	}
	return strings.TrimSpace(name + " " + ver)
}
