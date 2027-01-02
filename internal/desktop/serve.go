package desktop

import (
	"bufio"
	"encoding/json"
	"io"
	"sync"

	"github.com/open-alex/alex/internal/protocol"
)

const longest = 32 << 20 // a line with a large picture in it

// host lets in one page at a time, the last that came.
type host struct {
	m      machine
	notice func(on bool) // for whoever sits in front of it
	out    chan protocol.DesktopFrame

	mu  sync.Mutex
	now *visit
	who string
}

func (h *host) hear(f protocol.DesktopFrame) {
	h.mu.Lock()
	v, who := h.now, h.who
	h.mu.Unlock()
	switch {
	case f.Start:
		if v != nil {
			v.end("taken")
		}
		id := f.Viewer
		var next *visit
		next = newVisit(h.m, func(raw []byte) {
			h.send(next, protocol.DesktopFrame{Viewer: id, Data: raw})
		}, func(raw []byte) {
			h.send(next, protocol.DesktopFrame{Viewer: id, Text: raw})
		}, func(why string) {
			h.mu.Lock()
			if h.now == next {
				h.now, h.who = nil, ""
				h.notice(false)
			}
			h.mu.Unlock()
			h.send(nil, protocol.DesktopFrame{Viewer: id, Over: why})
		})
		h.mu.Lock()
		h.now, h.who = next, id
		h.mu.Unlock()
		h.notice(true)
	case v == nil || who != f.Viewer:
	case f.Leave:
		v.end("left")
	case f.Text != nil:
		v.open(f.Text)
	case f.Data != nil:
		v.sealed(f.Data)
	}
}

// send waits for room. What made it waits too, and makes less.
func (h *host) send(of *visit, f protocol.DesktopFrame) {
	if of == nil {
		h.out <- f
		return
	}
	select {
	case h.out <- f:
	case <-of.stop:
	}
}

// cut is when somebody in front of the device ends it.
func (h *host) cut() {
	h.mu.Lock()
	v := h.now
	h.mu.Unlock()
	if v != nil {
		v.end("cut")
	}
}

// run speaks with the program of the device until that is gone.
func (h *host) run(in io.Reader, out io.Writer) {
	h.out = make(chan protocol.DesktopFrame, 8)
	go func() {
		w := json.NewEncoder(out)
		for f := range h.out {
			if w.Encode(f) != nil {
				return
			}
		}
	}()
	r := bufio.NewScanner(in)
	r.Buffer(make([]byte, 64<<10), longest)
	for r.Scan() {
		var f protocol.DesktopFrame
		if json.Unmarshal(r.Bytes(), &f) == nil {
			h.hear(f)
		}
	}
	h.cut()
}
