package node

import (
	"os"
	"runtime"

	"golang.org/x/sys/unix"

	"github.com/open-alex/alex/internal/domain"
)

func resources() domain.NodeResources {
	r := domain.NodeResources{CPUMillis: int64(runtime.NumCPU()) * 1000}
	var info unix.Sysinfo_t
	if unix.Sysinfo(&info) == nil {
		r.MemoryBytes = int64(info.Totalram) * int64(info.Unit)
	}
	return limitedResources(r, os.DirFS("/"))
}
