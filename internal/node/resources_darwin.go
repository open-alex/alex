package node

import (
	"runtime"

	"golang.org/x/sys/unix"

	"github.com/open-alex/alex/internal/domain"
)

func resources() domain.NodeResources {
	ram, _ := unix.SysctlUint64("hw.memsize")
	return domain.NodeResources{CPUMillis: int64(runtime.NumCPU()) * 1000, MemoryBytes: int64(ram)}
}
