//go:build !darwin && !linux

package hostinfo

// SampleMemTotal returns 0 on unsupported platforms.
func SampleMemTotal() int64 { return 0 }

func sampleOSVersion() string { return "" }
