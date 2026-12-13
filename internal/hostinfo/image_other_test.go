//go:build !linux && (!darwin || !cgo)

package hostinfo

import "testing"

func TestUnboundImageIsUnknown(t *testing.T) {
	t.Parallel()
	if Process().Digest != "" || processDigest() != "" {
		t.Fatal("unsupported build supplied a digest")
	}
}
