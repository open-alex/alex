package domain

import "testing"

func TestRecommendCapacitySlots(t *testing.T) {
	t.Parallel()

	const gib = int64(1024 * 1024 * 1024)

	cases := []struct {
		name     string
		cpuCores int
		memBytes int64
		want     int
	}{
		{name: "unknown_hardware_fallback", cpuCores: 0, memBytes: 0, want: DefaultFallbackCapacitySlots},
		{name: "negative_inputs_fallback", cpuCores: -2, memBytes: -1024, want: DefaultFallbackCapacitySlots},
		{name: "tiny_vps_1c_2g", cpuCores: 1, memBytes: 2 * gib, want: 1},
		{name: "small_box_4c_8g", cpuCores: 4, memBytes: 8 * gib, want: 2},
		{name: "linux_16g_kernel_reserved", cpuCores: 8, memBytes: 15*gib + 614*1024*1024, want: 4},
		{name: "laptop_10c_32g", cpuCores: 10, memBytes: 32 * gib, want: 5},
		{name: "gpu_worker_12c_62g", cpuCores: 12, memBytes: 62 * gib, want: 6},
		{name: "workstation_18c_64g", cpuCores: 18, memBytes: 64 * gib, want: 9},
		{name: "memory_bottlenecked_16c_16g", cpuCores: 16, memBytes: 16 * gib, want: 4},
		{name: "large_server_64c_252g_capped", cpuCores: 64, memBytes: 252 * gib, want: DefaultMaxCapacitySlots},
		{name: "cpu_only_reported", cpuCores: 12, memBytes: 0, want: 6},
		{name: "mem_only_reported", cpuCores: 0, memBytes: 24 * gib, want: 6},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := RecommendCapacitySlots(tc.cpuCores, tc.memBytes); got != tc.want {
				t.Fatalf("RecommendCapacitySlots(%d, %d) = %d, want %d", tc.cpuCores, tc.memBytes, got, tc.want)
			}
		})
	}
}
