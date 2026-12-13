//go:build !linux && (!darwin || !cgo)

package hostinfo

// No pathname-only fallback on builds without a kernel-backed identity.
func processDigest() string { return "" }
