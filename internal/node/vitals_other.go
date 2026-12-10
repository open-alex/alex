//go:build !darwin && !linux

package node

func sampleOSCPU() float64   { return 0 }
func sampleOSMemFree() int64 { return 0 }
