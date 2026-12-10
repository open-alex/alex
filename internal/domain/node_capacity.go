package domain

const (
	// DefaultMinCapacitySlots is the lower bound of hardware-recommended concurrent slots.
	DefaultMinCapacitySlots = 1
	// DefaultMaxCapacitySlots is the upper bound of hardware-recommended concurrent slots.
	DefaultMaxCapacitySlots = 16
	// DefaultFallbackCapacitySlots is used when a node reports neither CPU cores nor memory total.
	DefaultFallbackCapacitySlots = 4
	// MaxAllowedCapacitySlots is the maximum manual slot limit accepted by the Hub API.
	MaxAllowedCapacitySlots = 64

	recommendedCoresPerSlot  = 2
	recommendedMemGiBPerSlot = 4
	bytesPerGiB              = int64(1024 * 1024 * 1024)
)

// RecommendCapacitySlots computes a deterministic default concurrent slot limit
// from a node's CPU core count and total physical memory.
//
// Policy: 1 slot per 2 CPU cores and per 4 GiB RAM (bounded by the tighter resource),
// clamped to [DefaultMinCapacitySlots, DefaultMaxCapacitySlots]. Memory is rounded to
// the nearest GiB so kernel-reserved memory on Linux hosts does not lose a slot.
// When neither metric is positive, it falls back to DefaultFallbackCapacitySlots.
func RecommendCapacitySlots(cpuCores int, memTotalBytes int64) int {
	byCPU := 0
	if cpuCores > 0 {
		byCPU = max(DefaultMinCapacitySlots, cpuCores/recommendedCoresPerSlot)
	}
	byMem := 0
	if memTotalBytes > 0 {
		memGiB := int((memTotalBytes + bytesPerGiB/2) / bytesPerGiB)
		byMem = max(DefaultMinCapacitySlots, memGiB/recommendedMemGiBPerSlot)
	}

	var raw int
	switch {
	case byCPU > 0 && byMem > 0:
		raw = min(byCPU, byMem)
	case byCPU > 0:
		raw = byCPU
	case byMem > 0:
		raw = byMem
	default:
		return DefaultFallbackCapacitySlots
	}
	return min(max(raw, DefaultMinCapacitySlots), DefaultMaxCapacitySlots)
}
