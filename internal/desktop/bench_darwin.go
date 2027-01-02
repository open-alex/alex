//go:build deskbench

package desktop

import (
	"image"
	"image/draw"
	"image/png"
	"os"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	"github.com/ebitengine/purego"
)

// Pattern draws a page of code that scrolls or rests, with two rows of blocks that say
// what was asked last and when it was drawn.
type Pattern struct {
	W, H  int
	Load  string
	Tail  bool
	Asked atomic.Uint32
	Spent atomic.Int64 // drawing, which a real screen would not cost
	Ms    atomic.Int64 // capture to encoded, total us
	N     atomic.Int64
	Bytes atomic.Int64
	enc   *encoder
	stop  chan struct{}
	done  chan struct{}
}

type Picture struct {
	Data []byte
	Key  bool
	At   time.Duration
}

func (p *Pattern) Key()          { p.enc.key.Store(true) }
func (p *Pattern) Pace(rate int) { p.enc.pace(rate) }

func (p *Pattern) Start(file string, fps, rate int, out func(Picture)) error {
	f, err := os.Open(file)
	if err != nil {
		return err
	}
	src, err := png.Decode(f)
	if err != nil {
		return err
	}
	page := image.NewRGBA(src.Bounds())
	draw.Draw(page, page.Bounds(), src, image.Point{}, draw.Src)
	for i := 0; i < len(page.Pix); i += 4 {
		page.Pix[i], page.Pix[i+2] = page.Pix[i+2], page.Pix[i]
	}
	p.enc, err = newEncoder(p.W, p.H, fps, rate, func(x picture) {
		p.Ms.Add(x.encoded.Sub(x.captured).Microseconds())
		p.N.Add(1)
		p.Bytes.Add(int64(len(x.data)))
		out(Picture{x.data, x.key, x.at})
	})
	if err != nil {
		return err
	}
	cv := mac.syms["CoreVideo"]
	var create func(a uintptr, w, h uintptr, format uint32, attrs uintptr, out *uintptr) int32
	var lock, unlock func(b uintptr, f uint64) int32
	var base, stride func(b uintptr) uintptr
	purego.RegisterLibFunc(&create, cv, "CVPixelBufferCreate")
	purego.RegisterLibFunc(&lock, cv, "CVPixelBufferLockBaseAddress")
	purego.RegisterLibFunc(&unlock, cv, "CVPixelBufferUnlockBaseAddress")
	purego.RegisterLibFunc(&base, cv, "CVPixelBufferGetBaseAddress")
	purego.RegisterLibFunc(&stride, cv, "CVPixelBufferGetBytesPerRow")
	var bufs [4]uintptr
	pooled(func() {
		attrs := dict(named("CoreVideo", "kCVPixelBufferIOSurfacePropertiesKey"), uintptr(dict()))
		for i := range bufs {
			create(0, uintptr(p.W), uintptr(p.H), 0x42475241, uintptr(attrs), &bufs[i])
		}
	})
	p.stop, p.done = make(chan struct{}), make(chan struct{})
	go func() {
		defer close(p.done)
		tick := time.NewTicker(time.Second / time.Duration(fps))
		defer tick.Stop()
		began, seen, last := time.Now(), uint32(0), time.Time{}
		var changed time.Time
		for n := 0; ; n++ {
			select {
			case <-p.stop:
				p.enc.end()
				return
			case <-tick.C:
			}
			asked := p.Asked.Load()
			if p.Load == "type" && asked == seen && time.Since(last) < 500*time.Millisecond && n > 30 && !(p.Tail && time.Since(changed) < 250*time.Millisecond) {
				continue
			}
			if asked != seen {
				changed = time.Now()
			}
			seen, last = asked, time.Now()
			t := time.Now()
			b := bufs[n%len(bufs)]
			lock(b, 0)
			wide := int(stride(b))
			addr := base(b)
			to := unsafe.Slice(*(**byte)(unsafe.Pointer(&addr)), wide*p.H)
			off := 0
			if p.Load == "scroll" {
				off = n * 8 % (page.Rect.Dy() - p.H)
			}
			for y := 0; y < p.H; y++ {
				copy(to[y*wide:y*wide+p.W*4], page.Pix[(y+off)*page.Stride:])
			}
			bar(to, wide, 0, asked)
			bar(to, wide, 32, uint32(time.Now().UnixMilli()&0xffffff))
			unlock(b, 0)
			p.Spent.Add(int64(time.Since(t)))
			_ = p.enc.encode(b, time.Since(began), time.Now())
		}
	}()
	return nil
}

func (p *Pattern) Stop() { close(p.stop); <-p.done }

func bar(to []byte, wide, top int, v uint32) {
	for bit := 0; bit < 24; bit++ {
		c := byte(0)
		if v>>bit&1 == 1 {
			c = 255
		}
		for y := top; y < top+32; y++ {
			row := to[y*wide+bit*32*4:]
			for x := 0; x < 32*4; x++ {
				row[x] = c
			}
		}
	}
}

var _ sync.Mutex
