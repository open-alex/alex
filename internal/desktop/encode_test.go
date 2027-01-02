//go:build deskbench

package desktop

import (
	"fmt"
	"os"
	"os/exec"
	"slices"
	"sync/atomic"
	"testing"
	"time"
)

// What the encoder of this Mac takes, without anything else in the way:
// ALEX_DESKTOP_BENCH_PAGE=page.png go test -tags deskbench -run TestHowLongTheEncoderTakes ./internal/desktop
func TestHowLongTheEncoderTakes(t *testing.T) {
	p := &painted{pretender: &pretender{}}
	p.scrolls.Store(true)
	for _, size := range [][2]int{{1720, 720}, {2580, 1080}, {3440, 1440}} {
		var ms []float64
		var bytes int
		var out []byte
		var left atomic.Int32
		free := make(chan struct{}, 1)
		free <- struct{}{}
		e, err := newEncoder(size[0], size[1], fps, 8_000_000, func(x picture) {
			bytes += len(x.data)
			out = append(out, x.data...)
			ms = append(ms, x.encoded.Sub(x.encodedFrom).Seconds()*1000)
		}, func(made bool) {
			if !made {
				left.Add(1)
			}
			free <- struct{}{}
		})
		if err != nil {
			t.Fatal(err)
		}
		b, began := &brush{p: p, w: size[0], h: size[1], stopped: make(chan struct{})}, time.Now()
		b.got = func(s shot) {
			select {
			case <-free:
				_ = e.encode(s.image, time.Since(began), time.Now())
			default:
			}
			s.free()
		}
		if err := b.open(); err != nil {
			t.Fatal(err)
		}
		go b.run()
		time.Sleep(2 * time.Second)
		b.stop()
		time.Sleep(200 * time.Millisecond)
		e.end()
		slices.Sort(ms)
		if len(ms) < 2 {
			t.Fatalf("%v: %d pictures, %d left out", size, len(ms), left.Load())
		}
		fmt.Printf("%v %d pictures, %d left out, p50 %.1f ms, p95 %.1f ms, %.1f Mbps\n", size, len(ms), left.Load(), ms[len(ms)/2], ms[len(ms)*95/100], float64(bytes)*8/2e6)
		if path, err := exec.LookPath("ffmpeg"); err == nil && size[0] == 1720 {
			_ = os.WriteFile("/tmp/rd-proto/x.h264", out, 0o600)
			said, _ := exec.Command(path, "-v", "trace", "-i", "/tmp/rd-proto/x.h264", "-c", "copy", "-bsf:v", "trace_headers", "-frames:v", "1", "-f", "null", "-").CombinedOutput()
			_ = os.WriteFile("/tmp/rd-proto/sps.txt", said, 0o600)
		}
	}
}
