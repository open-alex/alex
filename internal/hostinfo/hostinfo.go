// Package hostinfo reports real OS identity, hardware capacity, and compiled VCS revision
// for both Hub and Node without introducing a dependency from Hub onto internal/node.
package hostinfo

import (
	"os"
	"runtime"
	"runtime/debug"
	"strings"
	"sync"
)

// Spec holds static OS identity, hardware capacity, and build metadata (never guessed from display names).
type Spec struct {
	Hostname      string
	OS            string
	OSVersion     string
	Arch          string
	CPUCores      int
	MemTotalBytes int64
	Version       string
	Commit        string
}

var (
	once   sync.Once
	cached Spec
)

// BuildInfo reads compiled Go module version and short VCS revision when available.
func BuildInfo() (version, commit string) {
	version = "dev"
	bi, ok := debug.ReadBuildInfo()
	if !ok || bi == nil {
		return version, ""
	}
	if v := strings.TrimSpace(bi.Main.Version); v != "" && v != "(devel)" && !strings.HasPrefix(v, "v0.0.0-") {
		version = v
	}
	for _, s := range bi.Settings {
		if s.Key == "vcs.revision" && len(s.Value) >= 7 {
			commit = s.Value[:7]
			break
		}
	}
	return version, commit
}

// Read returns cached OS identity and total hardware capacity for the current process host.
func Read() Spec {
	once.Do(func() {
		hn, err := os.Hostname()
		if err != nil {
			hn = ""
		}
		ver, commit := BuildInfo()
		cached = Spec{
			Hostname:      strings.TrimSpace(hn),
			OS:            runtime.GOOS,
			OSVersion:     sampleOSVersion(),
			Arch:          runtime.GOARCH,
			CPUCores:      max(runtime.NumCPU(), 0),
			MemTotalBytes: SampleMemTotal(),
			Version:       ver,
			Commit:        commit,
		}
	})
	return cached
}
