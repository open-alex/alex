package hostinfo

import "os"

func processDigest() string {
	// procfs binds this handle to the running image even after an atomic replacement.
	f, err := os.Open("/proc/self/exe")
	if err != nil {
		return ""
	}
	return imageDigest(f)
}
