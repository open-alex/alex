package domain

import (
	"math"
	"testing"
)

func TestNodeCapacityRecommendation(t *testing.T) {
	const gib = 1 << 30
	for _, tc := range []struct {
		cpu, memory int64
		limited     bool
		want        int
	}{
		{0, 0, false, 0}, {-1, -1, false, 0}, {500, gib, false, 1},
		{10000, 0, false, 5}, {0, 32 * gib, false, 8}, {18000, 64 * gib, false, 9},
		{32000, 8 * gib, false, 2}, {12000, 16*gib - 1, false, 4},
		{12000, 16*gib - 1, true, 3}, {3999, 64 * gib, false, 1},
		{math.MaxInt64, math.MaxInt64, false, 16},
	} {
		r := NodeResources{CPUMillis: tc.cpu, MemoryBytes: tc.memory, MemoryLimited: tc.limited}
		if got := r.RecommendedSlots(); got != tc.want {
			t.Errorf("%+v: got %d, want %d", r, got, tc.want)
		}
	}
}
