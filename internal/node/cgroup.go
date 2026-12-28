package node

import (
	"io/fs"
	"math"
	"path"
	"strconv"
	"strings"

	"github.com/open-alex/alex/internal/domain"
)

// limitedResources reads the current process's own cgroup, not just the
// hierarchy root. A parent can be narrower than the leaf. A private cgroup
// namespace may expose only the root. The kernel already accounts for CPU
// affinity (including cpusets) in runtime.NumCPU.
func limitedResources(r domain.NodeResources, files fs.FS) domain.NodeResources {
	read := func(name string) string {
		data, _ := fs.ReadFile(files, name)
		return strings.TrimSpace(string(data))
	}
	number := func(s string) int64 {
		n, err := strconv.ParseInt(s, 10, 64)
		if err != nil || n < 0 {
			return 0
		}
		return n
	}
	cpuLimit := func(quota, period int64) {
		if quota > 0 && period > 0 && quota <= math.MaxInt64/1000 {
			if n := max(1, quota*1000/period); r.CPUMillis <= 0 || n < r.CPUMillis {
				r.CPUMillis, r.CPULimited = n, true
			}
		}
	}
	memoryLimit := func(n int64) {
		// v1 represents unlimited memory by LONG_MAX rounded to pages.
		if n > 0 && n < 1<<60 && (r.MemoryBytes <= 0 || n < r.MemoryBytes) {
			r.MemoryBytes, r.MemoryLimited = n, true
		}
	}
	paths := map[string]string{}
	for line := range strings.SplitSeq(read("proc/self/cgroup"), "\n") {
		parts := strings.SplitN(line, ":", 3)
		if len(parts) == 3 && strings.HasPrefix(parts[2], "/") {
			for key := range strings.SplitSeq(parts[1], ",") {
				paths[key] = path.Clean(parts[2])
			}
		}
	}
	visit := func(mount, root, controller string) {
		leaf := paths[controller]
		if root != "/" && (leaf == root || strings.HasPrefix(leaf, root+"/")) {
			leaf = strings.TrimPrefix(leaf, root)
		}
		for dir := path.Join(mount, leaf); ; dir = path.Dir(dir) {
			switch controller {
			case "":
				if fields := strings.Fields(read(dir + "/cpu.max")); len(fields) == 2 {
					cpuLimit(number(fields[0]), number(fields[1]))
				}
				memoryLimit(number(read(dir + "/memory.max")))
			case "cpu":
				cpuLimit(number(read(dir+"/cpu.cfs_quota_us")), number(read(dir+"/cpu.cfs_period_us")))
			case "memory":
				memoryLimit(number(read(dir + "/memory.limit_in_bytes")))
			}
			if dir == mount || dir == path.Dir(dir) {
				break
			}
		}
	}
	mounted := false
	for line := range strings.SplitSeq(read("proc/self/mountinfo"), "\n") {
		left, right, _ := strings.Cut(line, " - ")
		m, opts := strings.Fields(left), strings.Fields(right)
		if len(m) < 5 || len(opts) < 3 || !strings.HasPrefix(m[4], "/") {
			continue
		}
		mount := path.Clean(strings.TrimPrefix(m[4], "/"))
		switch opts[0] {
		case "cgroup2":
			visit(mount, m[3], "")
			mounted = true
		case "cgroup":
			for controller := range strings.SplitSeq(opts[2], ",") {
				if controller == "cpu" || controller == "memory" {
					visit(mount, m[3], controller)
					mounted = true
				}
			}
		}
	}
	if !mounted {
		visit("sys/fs/cgroup", "/", "")
		visit("sys/fs/cgroup/cpu", "/", "cpu")
		visit("sys/fs/cgroup/memory", "/", "memory")
	}
	return r
}
