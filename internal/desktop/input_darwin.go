package desktop

import (
	"bytes"
	"sync"
	"time"
	"unicode/utf16"
	"unsafe"

	"github.com/ebitengine/purego/objc"
)

// hands do on this Mac what the owner does on the page.
type hands struct {
	mu     sync.Mutex
	source uintptr
	down   map[int]bool    // mouse buttons
	keys   map[uint16]bool // keys that are down
	x, y   float64
}

func newHands() *hands {
	// As a keyboard and a mouse of their own would do it.
	return &hands{source: mac.sourceCreate(1), down: map[int]bool{}, keys: map[uint16]bool{}}
}

const (
	tapHID       = 0
	clickState   = 1
	deltaX       = 4
	deltaY       = 5
	continuous   = 88
	flagShift    = 0x00020000
	flagControl  = 0x00040000
	flagOption   = 0x00080000
	flagCommand  = 0x00100000
	flagFunction = 0x00800000
	flagPad      = 0x00200000
)

func (h *hands) send(event uintptr, flags uint64) {
	if event == 0 {
		return
	}
	mac.setFlags(event, flags)
	mac.post(tapHID, event)
	mac.release(event)
}

// flags are the modifiers that are held, by the keys that are down.
func (h *hands) flags() (f uint64) {
	for k := range h.keys {
		f |= modifierOf[k]
	}
	return f
}

func (h *hands) move(x, y float64) {
	h.mu.Lock()
	defer h.mu.Unlock()
	kind, button := uint32(5), uint32(0) // moved
	switch {
	case h.down[0]:
		kind = 6
	case h.down[2]:
		kind, button = 7, 1
	case h.down[1]:
		kind, button = 27, 2
	}
	e := mac.mouseEvent(h.source, kind, pt{x, y}, button)
	if e != 0 {
		mac.setInt(e, deltaX, int64(x-h.x))
		mac.setInt(e, deltaY, int64(y-h.y))
	}
	h.x, h.y = x, y
	h.send(e, h.flags())
}

// press takes the buttons as a page numbers them: left, middle, right.
func (h *hands) press(button int, down bool, clicks int, x, y float64) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if button < 0 || button > 2 || h.down[button] == down {
		return
	}
	kind := [3][2]uint32{{2, 1}, {26, 25}, {4, 3}}[button]
	which := [3]uint32{0, 2, 1}[button]
	k := kind[0]
	if down {
		k = kind[1]
		h.down[button] = true
	} else {
		delete(h.down, button)
	}
	e := mac.mouseEvent(h.source, k, pt{x, y}, which)
	if e != 0 {
		mac.setInt(e, clickState, int64(max(clicks, 1)))
	}
	h.x, h.y = x, y
	h.send(e, h.flags())
}

func (h *hands) scroll(dx, dy float64) {
	h.mu.Lock()
	defer h.mu.Unlock()
	e := mac.scrollEvent(h.source, 0, 2, int32(-dy), int32(-dx), 0)
	if e != 0 {
		mac.setInt(e, continuous, 1)
	}
	h.send(e, h.flags())
}

// key takes the name that a page has for the place of a key.
func (h *hands) key(code string, down bool) {
	k, ok := keyOf[code]
	if !ok {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.turn(k, down)
}

func (h *hands) turn(k uint16, down bool) {
	if down {
		h.keys[k] = true
	} else {
		delete(h.keys, k)
	}
	h.send(mac.keyEvent(h.source, k, down), h.flags()|extraFlags[k])
}

// write types text that no key may have, in pieces the system takes.
func (h *hands) write(s string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	units := utf16.Encode([]rune(s))
	for len(units) > 0 {
		n := min(len(units), 20)
		if n < len(units) && utf16.IsSurrogate(rune(units[n-1])) && units[n-1] < 0xdc00 {
			n--
		}
		for _, down := range []bool{true, false} {
			e := mac.keyEvent(h.source, 0, down)
			if e == 0 {
				return
			}
			mac.setString(e, uintptr(n), &units[0])
			h.send(e, 0)
		}
		units = units[n:]
		if len(units) > 0 {
			time.Sleep(4 * time.Millisecond)
		}
	}
}

// letGo lifts whatever is down, when the page is gone or looks elsewhere.
func (h *hands) letGo() {
	h.mu.Lock()
	held := make([]uint16, 0, len(h.keys))
	for k := range h.keys {
		held = append(held, k)
	}
	for _, k := range held {
		h.turn(k, false)
	}
	var buttons []int
	for b := range h.down {
		buttons = append(buttons, b)
	}
	x, y := h.x, h.y
	h.mu.Unlock()
	for _, b := range buttons {
		h.press(b, false, 1, x, y)
	}
}

func (h *hands) end() {
	h.letGo()
	mac.release(h.source)
}

// pointer is how the mouse looks on this Mac, as PNG, and where in it the tip is.
type pointer struct {
	png          []byte
	w, h, tx, ty float64
}

// pointers says so whenever it looks different.
func pointers(stop <-chan struct{}, tell func(pointer)) {
	var last []byte
	tick := time.NewTicker(60 * time.Millisecond)
	defer tick.Stop()
	for {
		pooled(func() {
			c := class("NSCursor").Send(sel("currentSystemCursor"))
			if c == 0 {
				return
			}
			image := c.Send(sel("image"))
			raw := bytesOf(image.Send(sel("TIFFRepresentation")))
			if len(raw) == 0 || bytes.Equal(raw, last) {
				return
			}
			last = raw
			rep := class("NSBitmapImageRep").Send(sel("imageRepWithData:"), image.Send(sel("TIFFRepresentation")))
			png := bytesOf(rep.Send(sel("representationUsingType:properties:"), uint64(4), dict()))
			size, tip := objc.Send[pt](image, sel("size")), objc.Send[pt](c, sel("hotSpot"))
			if len(png) > 0 {
				tell(pointer{png: png, w: size.X, h: size.Y, tx: tip.X, ty: tip.Y})
			}
		})
		select {
		case <-stop:
			return
		case <-tick.C:
		}
	}
}

func bytesOf(data id) []byte {
	if data == 0 {
		return nil
	}
	n, from := objc.Send[uint64](data, sel("length")), objc.Send[uintptr](data, sel("bytes"))
	if n == 0 || from == 0 {
		return nil
	}
	return bytes.Clone(unsafe.Slice(*(**byte)(unsafe.Pointer(&from)), n))
}

const maxClip = 1 << 20

// clip is the text on the clipboard. What a password manager put there is left alone.
func clip() (s string, n int) {
	pooled(func() {
		p := class("NSPasteboard").Send(sel("generalPasteboard"))
		n = objc.Send[int](p, sel("changeCount"))
		kinds := p.Send(sel("types"))
		for _, secret := range []string{"org.nspasteboard.ConcealedType", "org.nspasteboard.TransientType"} {
			if kinds != 0 && objc.Send[bool](kinds, sel("containsObject:"), text(secret)) {
				return
			}
		}
		v := p.Send(sel("stringForType:"), text("public.utf8-plain-text"))
		if v != 0 && objc.Send[uint64](v, sel("length")) <= maxClip {
			s = objc.Send[string](v, sel("UTF8String"))
		}
	})
	return s, n
}

func clipCount() (n int) {
	pooled(func() { n = objc.Send[int](class("NSPasteboard").Send(sel("generalPasteboard")), sel("changeCount")) })
	return n
}

func setClip(s string) (n int) {
	pooled(func() {
		p := class("NSPasteboard").Send(sel("generalPasteboard"))
		p.Send(sel("clearContents"))
		p.Send(sel("setString:forType:"), text(s), text("public.utf8-plain-text"))
		n = objc.Send[int](p, sel("changeCount"))
	})
	return n
}
