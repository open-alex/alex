//go:build deskbench

package desktop

import (
	"image"
	"image/draw"
	"image/png"
	"os"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"

	"github.com/ebitengine/purego"
)

// With this the made-up screen is a page of code of 3440 × 1440 that scrolls or rests, and
// goes the whole way of a real one from the encoder on. Two rows of blocks say how many keys
// were pressed and when it was drawn. ALEX_DESKTOP_BENCH_PAGE is the page. F13 has it scroll,
// F14 rest.
func init() {
	madeUp = func(p *pretender) machine { return &painted{pretender: p} }
}

type painted struct {
	*pretender
	scrolls atomic.Bool
	pressed atomic.Uint32
}

func (p *painted) displays() []Display {
	return []Display{{ID: 1, W: 3440, H: 1440, PixelW: 3440, PixelH: 1440, Main: true}}
}

func (p *painted) key(code string, down bool) {
	switch {
	case code == "F13":
		p.scrolls.Store(true)
	case code == "F14":
		p.scrolls.Store(false)
	case down:
		p.pressed.Add(1)
	}
}

func (p *painted) press(int, bool, int, float64, float64) {}
func (p *painted) move(float64, float64)                  {}

func (p *painted) watch(_ uint32, w, h, rate int, room func() bool, out func(picture), over func(error)) (camera, error) {
	if err := load(); err != nil {
		return nil, err
	}
	var frames, bytes, encoding atomic.Int64
	l := &lens{room: room, over: over, rate: rate, key: true, come: make(chan struct{}, 1), stop: make(chan struct{})}
	l.out = func(x picture) {
		frames.Add(1)
		bytes.Add(int64(len(x.data)))
		encoding.Add(x.encoded.Sub(x.encodedFrom).Microseconds())
		out(x)
	}
	b := &brush{p: p, w: w, h: h, got: l.got, stopped: make(chan struct{})}
	if err := b.open(); err != nil {
		return nil, err
	}
	l.s = b
	go l.run()
	go b.run()
	go func() {
		cpu := func() int64 {
			var u syscall.Rusage
			_ = syscall.Getrusage(syscall.RUSAGE_SELF, &u)
			return (u.Utime.Nano() + u.Stime.Nano()) / 1000
		}
		was, drew := cpu(), b.spent.Load()
		for range time.Tick(time.Second) {
			now, drawn, n := cpu(), b.spent.Load(), frames.Swap(0)
			p.write("cost cpu=%d drawing=%d frames=%d encode=%d bytes=%d", now-was, drawn-drew, n, encoding.Swap(0)/max(n, 1), bytes.Swap(0))
			was, drew = now, drawn
			select {
			case <-l.stop:
				return
			default:
			}
		}
	}()
	return l, nil
}

type brush struct {
	p       *painted
	got     func(shot)
	page    *image.RGBA
	stopped chan struct{}
	once    sync.Once
	spent   atomic.Int64

	mu   sync.Mutex
	w, h int
	bufs []uintptr

	lock, unlock func(b uintptr, f uint64) int32
	base, stride func(b uintptr) uintptr
}

func (b *brush) stop() { b.once.Do(func() { close(b.stopped) }) }

func (b *brush) open() error {
	f, err := os.Open(os.Getenv("ALEX_DESKTOP_BENCH_PAGE"))
	if err != nil {
		return err
	}
	src, err := png.Decode(f)
	if err != nil {
		return err
	}
	b.page = image.NewRGBA(src.Bounds())
	draw.Draw(b.page, b.page.Bounds(), src, image.Point{}, draw.Src)
	for i := 0; i < len(b.page.Pix); i += 4 {
		b.page.Pix[i], b.page.Pix[i+2] = b.page.Pix[i+2], b.page.Pix[i]
	}
	cv := mac.syms["CoreVideo"]
	purego.RegisterLibFunc(&b.lock, cv, "CVPixelBufferLockBaseAddress")
	purego.RegisterLibFunc(&b.unlock, cv, "CVPixelBufferUnlockBaseAddress")
	purego.RegisterLibFunc(&b.base, cv, "CVPixelBufferGetBaseAddress")
	purego.RegisterLibFunc(&b.stride, cv, "CVPixelBufferGetBytesPerRow")
	return b.resize(b.w, b.h)
}

func (b *brush) resize(w, h int) error {
	var create func(a uintptr, w, h uintptr, format uint32, attrs uintptr, out *uintptr) int32
	purego.RegisterLibFunc(&create, mac.syms["CoreVideo"], "CVPixelBufferCreate")
	bufs := make([]uintptr, 6)
	pooled(func() {
		attrs := dict(named("CoreVideo", "kCVPixelBufferIOSurfacePropertiesKey"), uintptr(dict()))
		for i := range bufs {
			create(0, uintptr(w), uintptr(h), 0x42475241, uintptr(attrs), &bufs[i])
		}
	})
	b.mu.Lock()
	b.w, b.h, b.bufs = w, h, bufs
	b.mu.Unlock()
	return nil
}

func (b *brush) run() {
	tick := time.NewTicker(time.Second / fps)
	defer tick.Stop()
	began, seen, drawn := time.Now(), uint32(1<<31), 0
	for n := 0; ; n++ {
		select {
		case <-b.stopped:
			return
		case <-tick.C:
		}
		pressed := b.p.pressed.Load()
		b.mu.Lock()
		w, h, bufs := b.w, b.h, b.bufs
		b.mu.Unlock()
		if !b.p.scrolls.Load() && pressed == seen && drawn == w {
			continue
		}
		seen, drawn = pressed, w
		t := time.Now()
		buf := bufs[n%len(bufs)]
		b.lock(buf, 0)
		wide, addr := int(b.stride(buf)), b.base(buf)
		to := unsafe.Slice(*(**byte)(unsafe.Pointer(&addr)), wide*h)
		off := 0
		if b.p.scrolls.Load() {
			off = n * 8 % (b.page.Rect.Dy() - h)
		}
		for y := range h {
			copy(to[y*wide:y*wide+w*4], b.page.Pix[(y+off)*b.page.Stride:])
		}
		// In the same part of the picture, however large it is.
		row := h / 45
		blocks(to, wide, 0, row, w, pressed)
		blocks(to, wide, row, row, w, uint32(time.Now().UnixMilli()&0xffffff)) // #nosec G115 -- masked
		b.unlock(buf, 0)
		b.spent.Add(time.Since(t).Microseconds())
		mac.retain(buf)
		now := time.Now()
		b.got(shot{image: buf, w: w, h: h, at: now.Sub(began), captured: now})
	}
}

func blocks(to []byte, wide, top, high, w int, v uint32) {
	each := w / 27
	for bit := range 24 {
		c := byte(v >> bit & 1 * 255)
		for y := top; y < top+high; y++ {
			row := to[y*wide+bit*each*4:]
			for x := range each * 4 {
				row[x] = c
			}
		}
	}
}
