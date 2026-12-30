package node

import (
	"os"
	"strconv"
	"strings"
)

// loadAverage is how many programs wanted to run over the last minute.
func loadAverage() float64 {
	b, _ := os.ReadFile("/proc/loadavg")
	first, _, _ := strings.Cut(string(b), " ")
	n, _ := strconv.ParseFloat(first, 64)
	return n
}
