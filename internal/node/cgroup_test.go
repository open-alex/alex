package node

import (
	"testing"
	"testing/fstest"

	"github.com/open-alex/alex/internal/domain"
)

func TestDeviceContainerLimits(t *testing.T) {
	const gib = 1 << 30
	host := domain.NodeResources{CPUMillis: 16000, MemoryBytes: 32 * gib}
	for _, tc := range []struct {
		name        string
		files       map[string]string
		cpu, memory int64
	}{
		{"v2 nested", map[string]string{
			"proc/self/cgroup":                  "0::/box/step",
			"proc/self/mountinfo":               "20 21 0:1 / /sys/fs/cgroup rw - cgroup2 cgroup rw",
			"sys/fs/cgroup/cpu.max":             "900000 100000",
			"sys/fs/cgroup/box/cpu.max":         "350000 100000",
			"sys/fs/cgroup/box/step/cpu.max":    "max 100000",
			"sys/fs/cgroup/box/memory.max":      "max",
			"sys/fs/cgroup/box/step/memory.max": "8589934592",
		}, 3500, 8 * gib},
		{"v1 bind mounts", map[string]string{
			"proc/self/cgroup":               "1:cpu,cpuacct:/work/a\n2:memory:/work/b",
			"proc/self/mountinfo":            "20 21 0:1 /work /cg/core rw - cgroup cgroup rw,cpuacct,cpu\n21 22 0:2 /work /cg/ram rw - cgroup cgroup rw,memory",
			"cg/core/a/cpu.cfs_quota_us":     "400000",
			"cg/core/a/cpu.cfs_period_us":    "100000",
			"cg/ram/b/memory.limit_in_bytes": "2147483648",
		}, 4000, 2 * gib},
		{"v2 namespace root", map[string]string{
			"proc/self/cgroup":         "0::/",
			"sys/fs/cgroup/cpu.max":    "50000 100000",
			"sys/fs/cgroup/memory.max": "4294967296",
		}, 500, 4 * gib},
		{"unknown", nil, 16000, 32 * gib},
		{"unlimited or invalid", map[string]string{
			"sys/fs/cgroup/cpu.max":                      "9223372036854775807 1",
			"sys/fs/cgroup/memory.max":                   "max",
			"sys/fs/cgroup/cpu/cpu.cfs_quota_us":         "-1",
			"sys/fs/cgroup/cpu/cpu.cfs_period_us":        "0",
			"sys/fs/cgroup/memory/memory.limit_in_bytes": "9223372036854771712",
		}, 16000, 32 * gib},
		{"host is smaller", map[string]string{
			"sys/fs/cgroup/cpu.max":    "3200000 100000",
			"sys/fs/cgroup/memory.max": "68719476736",
		}, 16000, 32 * gib},
	} {
		t.Run(tc.name, func(t *testing.T) {
			files := fstest.MapFS{}
			for path, value := range tc.files {
				files[path] = &fstest.MapFile{Data: []byte(value + "\n")}
			}
			want := domain.NodeResources{CPUMillis: tc.cpu, MemoryBytes: tc.memory, CPULimited: tc.cpu < host.CPUMillis, MemoryLimited: tc.memory < host.MemoryBytes}
			if got := limitedResources(host, files); got != want {
				t.Errorf("got %+v, want %+v", got, want)
			}
		})
	}
}
