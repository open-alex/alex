package desktop

import (
	"testing"
	"time"

	"github.com/ebitengine/purego"
)

// The time of a picture is the one it was given, also long after the first. A page cannot
// show one whose time has run over.
func TestThePicturesKeepTheirTime(t *testing.T) {
	made := make(chan picture, 1)
	e, err := newEncoder(640, 400, fps, first, func(p picture) { made <- p }, func(bool) {})
	if err != nil {
		t.Skip("this Mac has no encoder: ", err)
	}
	defer e.end()
	var create func(a uintptr, w, h uintptr, format uint32, attrs uintptr, out *uintptr) int32
	purego.RegisterLibFunc(&create, mac.syms["CoreVideo"], "CVPixelBufferCreate")
	var image uintptr
	pooled(func() {
		create(0, 640, 400, 0x42475241, uintptr(dict(named("CoreVideo", "kCVPixelBufferIOSurfacePropertiesKey"), uintptr(dict()))), &image)
	})
	defer mac.release(image)
	for _, at := range []time.Duration{time.Millisecond, 10 * time.Second, 30 * time.Hour} {
		e.key.Store(true)
		if err := e.encode(image, at, time.Time{}); err != nil {
			t.Fatal(err)
		}
		select {
		case p := <-made:
			if p.at != at || !p.key {
				t.Errorf("at %v it says %v, alone %v", at, p.at, p.key)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("nothing came of the one at %v", at)
		}
	}
}
