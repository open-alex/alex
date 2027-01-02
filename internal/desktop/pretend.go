package desktop

import (
	"embed"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Four pictures of a screen that is made up, each of which stands alone.
//
//go:embed pretend/*.h264
var pretended embed.FS

// Pretend shows a screen that is only made up, for tests: blue at rest, green once it was
// clicked, orange once something was typed, and violet on its second display. What is done
// with it is written to a file.
func Pretend(in io.Reader, out io.Writer, path string) error {
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600) // #nosec G304 -- a test says which
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	p := &pretender{log: f, shows: "rest", path: path}
	Stuns = nil // it asks nobody outside
	h := &host{m: p, notice: func(on bool) { p.write("seen %v", on) }}
	h.run(in, out)
	return nil
}

// PretendState is how the screen that is made up stands. A test writes it next to what was
// done, and without that all is well.
func PretendState(path string) string {
	if raw, err := os.ReadFile(path + ".state"); err == nil && len(raw) > 0 { // #nosec G304 -- a test says which
		return string(raw)
	}
	return Ready
}

// PretendAllowed is whether a test has given one of the consents of a Mac. It writes those
// that are given next to what was done, and without that all are.
func PretendAllowed(path, what string) bool {
	raw, err := os.ReadFile(path + ".allowed") // #nosec G304 -- a test says which
	return err != nil || slices.Contains(strings.Fields(string(raw)), what)
}

// PretendAsk notes what the system would have asked for.
func PretendAsk(path, what string) error {
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600) // #nosec G304 -- a test says which
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(f, "ask %s\n", what)
	return errors.Join(err, f.Close())
}

type pretender struct {
	path  string
	mu    sync.Mutex
	log   io.Writer
	shows string
	cam   *pretendCamera
}

func (p *pretender) write(format string, args ...any) {
	p.mu.Lock()
	defer p.mu.Unlock()
	_, _ = fmt.Fprintf(p.log, format+"\n", args...)
}

func (p *pretender) turn(to string) {
	p.mu.Lock()
	p.shows = to
	cam := p.cam
	p.mu.Unlock()
	if cam != nil {
		cam.look()
	}
}

func (p *pretender) displays() []Display {
	if PretendState(p.path) == NoDisplay {
		return nil
	}
	return []Display{{ID: 1, W: 960, H: 600, PixelW: 960, PixelH: 600, Main: true}, {ID: 2, X: 960, W: 960, H: 600, PixelW: 960, PixelH: 600}}
}

func (p *pretender) watch(display uint32, w, h, rate int, room func() bool, out func(picture), over func(error)) (camera, error) {
	p.write("watch %d", display)
	c := &pretendCamera{p: p, display: display, room: room, out: out, over: over, come: make(chan struct{}, 1), stop: make(chan struct{})}
	p.mu.Lock()
	p.cam = c
	p.mu.Unlock()
	go c.run()
	return c, nil
}

func (p *pretender) move(x, y float64) { p.write("move %.0f %.0f", x, y) }
func (p *pretender) press(button int, down bool, clicks int, x, y float64) {
	p.write("press %d %v %d %.0f %.0f", button, down, clicks, x, y)
	p.turn("click")
}
func (p *pretender) scroll(dx, dy float64) { p.write("scroll %.0f %.0f", dx, dy) }
func (p *pretender) key(code string, down bool) {
	p.write("key %s %v", code, down)
	p.turn("type")
}
func (p *pretender) typed(text string) {
	p.write("text %s", text)
	p.turn("type")
}
func (p *pretender) letGo()                                         { p.write("let go") }
func (p *pretender) pointers(stop <-chan struct{}, _ func(pointer)) { <-stop }
func (p *pretender) clips(stop <-chan struct{}, _ func(string))     { <-stop }
func (p *pretender) setClip(text string)                            { p.write("clip %s", text) }
func (p *pretender) locked() bool                                   { return false }
func (p *pretender) mayType() bool                                  { return true }
func (p *pretender) stayAwake() func()                              { return func() {} }

type pretendCamera struct {
	p       *pretender
	display uint32
	room    func() bool
	out     func(picture)
	over    func(error)
	come    chan struct{}
	sole    atomic.Bool // asked for one that stands alone
	stop    chan struct{}
	once    sync.Once
}

func (c *pretendCamera) look() {
	select {
	case c.come <- struct{}{}:
	default:
	}
}
func (c *pretendCamera) whole()        { c.sole.Store(true); c.look() }
func (c *pretendCamera) pace(int)      {}
func (c *pretendCamera) size(int, int) {}
func (c *pretendCamera) end()          { c.once.Do(func() { close(c.stop) }) }

func (c *pretendCamera) run() {
	began, tick, sent := time.Now(), time.NewTicker(100*time.Millisecond), ""
	defer tick.Stop()
	for {
		due := false
		select {
		case <-c.stop:
			return
		case <-c.come:
		case <-tick.C:
			due = true
		}
		if PretendState(c.p.path) == NotAllowed {
			c.over(errNotAllowed)
			return
		}
		if !c.room() {
			continue
		}
		c.p.mu.Lock()
		name := c.p.shows
		c.p.mu.Unlock()
		if c.display == 2 {
			name = "second"
		}
		// As on a Mac: what the page has already is not sent once more because there is room.
		if !c.sole.Swap(false) && !due && name == sent {
			continue
		}
		sent = name
		raw, err := pretended.ReadFile("pretend/" + name + ".h264")
		if err != nil {
			return
		}
		now := time.Now()
		c.out(picture{data: raw, key: true, at: now.Sub(began), captured: now, encodedFrom: now, encoded: now, w: 960, h: 600})
	}
}
