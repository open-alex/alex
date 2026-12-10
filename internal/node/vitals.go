package node

import (
	"runtime"

	"github.com/open-alex/alex/internal/hostinfo"
)

// Vitals holds real OS-sampled host resource telemetry reported in NodeHello and Heartbeat frames.
type Vitals struct {
	CPUUsage       float64
	CPUCores       int
	MemFreeBytes   int64
	MemTotalBytes  int64
	DiskFreeBytes  int64
	DiskTotalBytes int64
}

// ReadHostSpec returns real OS identity and hardware capacity (never guessed from display names).
func ReadHostSpec() hostinfo.Spec {
	return hostinfo.Read()
}

// SampleVitals collects real host CPU load ratio (0..1), memory, and disk telemetry.
func SampleVitals(workspacesDir string) Vitals {
	var diskFree, diskTotal int64
	if workspacesDir != "" {
		if df, err := DiskFreeBytes(workspacesDir); err == nil {
			diskFree = df
		}
		if dt, err := DiskTotalBytes(workspacesDir); err == nil {
			diskTotal = dt
		}
	}
	return Vitals{
		CPUUsage:       sampleOSCPU(),
		CPUCores:       max(runtime.NumCPU(), 0),
		MemFreeBytes:   sampleOSMemFree(),
		MemTotalBytes:  hostinfo.SampleMemTotal(),
		DiskFreeBytes:  diskFree,
		DiskTotalBytes: diskTotal,
	}
}
