package desktop

import (
	"sync"
	"time"

	"github.com/ebitengine/purego/objc"
)

// again is when a picture is made once more after the screen has come to rest. Browsers keep
// back the last picture until another one comes, so one follows right behind it: at once if
// the screen was at rest before, else when the next one is overdue. What was made in a hurry
// gets sharp with the others.
var again = []time.Duration{20 * time.Millisecond, 16 * time.Millisecond, 33 * time.Millisecond, 90 * time.Millisecond, 250 * time.Millisecond, 700 * time.Millisecond, 1500 * time.Millisecond}

// source is where the pictures come from.
type source interface {
	resize(w, h int) error
	stop()
}

// lens brings the screen and the encoder together.
type lens struct {
	s    source
	room func() bool
	out  func(picture)
	over func(error)
	come chan struct{}
	stop chan struct{}
	once sync.Once

	mu    sync.Mutex
	last  shot // the newest picture of the screen
	fresh bool // and it has not been sent
	busy  bool // the encoder has one. The next waits here, where a newer one can take its place
	sole  bool // and that one is to stand alone
	key   bool
	rate  int
}

func (*thisMac) watch(display uint32, w, h, rate int, room func() bool, out func(picture), over func(error)) (camera, error) {
	l := &lens{room: room, out: out, over: over, rate: rate, key: true, come: make(chan struct{}, 1), stop: make(chan struct{})}
	s, err := watch(display, w, h, fps, l.got, over)
	if err != nil {
		return nil, err
	}
	l.s = s
	go l.run()
	return l, nil
}

func (l *lens) got(s shot) {
	l.mu.Lock()
	l.last.free()
	l.last, l.fresh = s, true
	l.mu.Unlock()
	l.look()
}

func (l *lens) look() {
	select {
	case l.come <- struct{}{}:
	default:
	}
}

func (l *lens) whole() {
	l.mu.Lock()
	l.key = true
	l.mu.Unlock()
	l.look()
}

func (l *lens) pace(rate int) {
	l.mu.Lock()
	l.rate = rate
	l.mu.Unlock()
}

func (l *lens) size(w, h int) {
	if err := l.s.resize(w, h); err != nil {
		l.over(err)
	}
}

func (l *lens) end() {
	l.once.Do(func() {
		l.s.stop()
		close(l.stop)
	})
}

// idle is when the encoder is done with a picture. One that it left out is made again.
func (l *lens) idle(made bool) {
	l.mu.Lock()
	l.busy = false
	if !made {
		l.fresh, l.key = true, l.key || l.sole
	}
	l.mu.Unlock()
	if !made {
		time.Sleep(4 * time.Millisecond)
	}
	l.look()
}

func (l *lens) run() {
	var e *encoder
	var w, h, rest int
	var moved time.Time // when the screen last did
	timer := time.NewTimer(time.Hour)
	defer func() {
		timer.Stop()
		if e != nil {
			e.end()
		}
		l.mu.Lock()
		l.last.free()
		l.last = shot{}
		l.mu.Unlock()
	}()
	began := time.Now()
	for {
		due := false
		select {
		case <-l.stop:
			return
		case <-l.come:
		case <-timer.C:
			due = true
		}
		if !l.room() {
			if due { // what is still to come gets sharp later
				timer.Reset(again[0])
			}
			continue
		}
		l.mu.Lock()
		s, fresh, key, rate := l.last, l.fresh, l.key, l.rate
		busy := l.busy
		if s.image == 0 || busy || !fresh && !key && !due {
			l.mu.Unlock()
			if busy && due {
				timer.Reset(3 * time.Millisecond)
			}
			continue
		}
		mac.retain(s.image)
		l.fresh, l.key, l.busy, l.sole = false, false, true, key
		l.mu.Unlock()
		if e == nil || s.w != w || s.h != h {
			if e != nil {
				e.end()
			}
			w, h = s.w, s.h
			made, err := newEncoder(w, h, fps, rate, l.out, l.idle)
			if err != nil {
				s.free()
				e = nil
				l.over(err)
				return
			}
			e = made
		}
		if key {
			e.key.Store(true)
		}
		e.pace(rate)
		captured := s.captured
		if !fresh {
			captured = time.Time{}
		}
		err := e.encode(s.image, time.Since(began), captured)
		s.free()
		if err != nil { // the chip was taken away, as when the Mac slept
			e.end()
			e = nil
			l.whole()
			l.idle(false)
			time.Sleep(50 * time.Millisecond)
			continue
		}
		alone := false
		if fresh {
			rest, alone, moved = 0, time.Since(moved) > 50*time.Millisecond, time.Now()
		} else if due {
			rest++
		}
		timer.Stop()
		switch {
		case alone:
			timer.Reset(6 * time.Millisecond)
		case rest < len(again):
			timer.Reset(again[rest])
		}
	}
}

// thisMac is the machine that this program runs on.
type thisMac struct{ *hands }

func here() (machine, error) {
	if err := load(); err != nil {
		return nil, err
	}
	return &thisMac{newHands()}, nil
}

func (*thisMac) displays() []Display { return displaysHere() }

func (*thisMac) pointers(stop <-chan struct{}, tell func(pointer)) { pointers(stop, tell) }

func (*thisMac) setClip(s string) {
	n := setClip(s)
	clipMu.Lock()
	clipOurs = n
	clipMu.Unlock()
}

var (
	clipMu   sync.Mutex
	clipOurs int // what came from the page need not go back there
)

// clips tells what is copied on this Mac from now on.
func (*thisMac) clips(stop <-chan struct{}, tell func(string)) {
	last := clipCount()
	tick := time.NewTicker(400 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-stop:
			return
		case <-tick.C:
		}
		n := clipCount()
		if n == last {
			continue
		}
		last = n
		clipMu.Lock()
		ours := clipOurs == n
		clipMu.Unlock()
		if !ours {
			if s, _ := clip(); s != "" {
				tell(s)
			}
		}
	}
}

func (*thisMac) locked() (yes bool) {
	pooled(func() {
		d := id(mac.session())
		if d == 0 {
			return
		}
		defer mac.release(uintptr(d))
		if v := d.Send(sel("objectForKey:"), text("CGSSessionScreenIsLocked")); v != 0 {
			yes = objc.Send[bool](v, sel("boolValue"))
		}
	})
	return yes
}

func (*thisMac) mayType() bool { return mac.mayPost() }

// stayAwake wakes the screen and keeps it on for as long as somebody looks at it.
func (*thisMac) stayAwake() func() {
	var active, hold uint32
	pooled(func() {
		why := uintptr(text("Alex remote desktop"))
		mac.userActive(why, 0, &active)
		mac.assertNamed(uintptr(text("PreventUserIdleDisplaySleep")), 255, why, &hold)
	})
	return func() {
		mac.assertEnd(hold)
		mac.assertEnd(active)
	}
}

// State is how this Mac stands, see Ready.
func State() string {
	if load() != nil {
		return Unsupported
	}
	var displays uint32
	if mac.attached(0, nil, &displays) != 0 {
		displays = 0
	}
	session := mac.session()
	if session != 0 {
		mac.release(session)
	}
	return stateOf(session != 0, int(displays), mac.mayCapture())
}

// stateOf counts a display that sleeps: it wakes as soon as somebody looks. That holds for
// the one under a shut lid too, as long as the Mac itself is awake.
func stateOf(desktop bool, displays int, allowed bool) string {
	switch {
	case !desktop:
		return NoScreen
	case displays == 0:
		return NoDisplay
	case !allowed:
		return NotAllowed
	}
	return Ready
}
