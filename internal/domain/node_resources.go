package domain

// NodeResources describes the CPU and RAM available to a device program at
// registration, after any narrower process or container limits. Zero means
// unknown. No machine name, mount path or cgroup identifier goes to the Hub.
type NodeResources struct {
	CPUMillis     int64 `json:"cpu_millis,omitempty"`
	MemoryBytes   int64 `json:"memory_bytes,omitempty"`
	CPULimited    bool  `json:"cpu_limited,omitempty"`
	MemoryLimited bool  `json:"memory_limited,omitempty"`
}

// RecommendedSlots returns zero for an older device which reported neither
// resource. Each slot needs 2 cores and 4 GiB, subject to the tighter resource.
// Physical RAM is rounded to the nearest GiB for kernel reservations. Never
// round a cgroup's hard limit up.
func (r NodeResources) RecommendedSlots() int {
	if r.CPUMillis <= 0 && r.MemoryBytes <= 0 {
		return 0
	}
	slots := int64(16)
	if r.CPUMillis > 0 {
		slots = min(slots, r.CPUMillis/2000)
	}
	if r.MemoryBytes > 0 {
		const gib = 1 << 30
		memory := r.MemoryBytes / gib
		if !r.MemoryLimited && r.MemoryBytes%gib >= gib/2 {
			memory++
		}
		slots = min(slots, memory/4)
	}
	return int(max(slots, 1))
}
