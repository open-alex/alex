package desktop

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"math"
	"sync"
	"time"
)

// visit is one page of the owner that has the screen of this device.
//
// The page speaks first and in the open, with a key. Everything after that is shut, and
// goes through the Hub until the two ends have found a way of their own. Then the pictures
// and what is typed take that, and come back through the Hub when it breaks.
type visit struct {
	m     machine
	post  func([]byte) // through the Hub, shut
	plain func([]byte) // and in the open
	done  func(why string)
	once  sync.Once
	stop  chan struct{}

	lock   *lock // none until the page has given its key
	gentle bool  // its browser stalls when it is told to show pictures at once

	mu      sync.Mutex
	pace    *pace
	cam     camera
	opening bool
	waking  bool // no display shows anything yet
	wanted  asks // and what the page asked to see meanwhile
	at      Display
	room    struct{ w, h int }
	w, h    int // of the pictures
	sent    []sent
	number  uint32
	since   int           // pictures since one that stood alone
	echo    time.Duration // round trip
	heard   time.Time     // when something last came back
	began   time.Time
	route   *direct // nil as long as it goes through the Hub
	offered *direct
	moved   uint32
	tally   tally
}

// sent is a picture on its way to the page.
type sent struct {
	n     uint32
	at    time.Time
	bytes int
	key   bool
}

type tally struct {
	pictures, bytes   int
	capture, encoding time.Duration
	seen, made        int // of how many
	since             time.Time
}

// asks is what the page sends.
type asks struct {
	Do      string          `json:"do"`
	Key     []byte          `json:"key"`
	Gentle  bool            `json:"gentle"`
	W       int             `json:"w"`
	H       int             `json:"h"`
	Display uint32          `json:"display"`
	SDP     string          `json:"sdp"`
	Ice     json.RawMessage `json:"ice"`
	N       uint32          `json:"n"`
	At      float64         `json:"at"`   // ms, on the clock of the page
	Echo    float64         `json:"echo"` // ms, the round trip as the page measured it
	X       float64         `json:"x"`    // of the display, from 0 to 1
	Y       float64         `json:"y"`
	DX      float64         `json:"dx"`
	DY      float64         `json:"dy"`
	Button  int             `json:"button"`
	Clicks  int             `json:"clicks"`
	Code    string          `json:"code"`
	Codes   []string        `json:"codes"`
	Down    bool            `json:"down"`
	Text    string          `json:"text"`
}

const (
	kindText    = 1
	kindPicture = 2
	headLong    = 1 + 4 + 1 + 8 + 2 + 2 // kind, number, whole, time, size
)

// wakesIn is how long a display may take until it shows something.
var wakesIn = 6 * time.Second

func newVisit(m machine, post, plain func([]byte), done func(string)) *visit {
	now := time.Now()
	return &visit{m: m, post: post, plain: plain, done: done, stop: make(chan struct{}), pace: newPace(), began: now, heard: now, tally: tally{since: now}}
}

func (v *visit) end(why string) {
	v.once.Do(func() {
		close(v.stop)
		v.mu.Lock()
		cam, a, b := v.cam, v.route, v.offered
		v.cam, v.route, v.offered = nil, nil, nil
		v.mu.Unlock()
		if cam != nil {
			cam.end()
		}
		for _, d := range []*direct{a, b} {
			if d != nil {
				d.close()
			}
		}
		if v.lock != nil {
			v.m.letGo()
		}
		v.done(why)
	})
}

func (v *visit) over() bool {
	select {
	case <-v.stop:
		return true
	default:
		return false
	}
}

// open hears what the page says in the open: its key, and nothing else.
func (v *visit) open(raw []byte) {
	var a asks
	if v.lock != nil || json.Unmarshal(raw, &a) != nil || a.Do != "hello" {
		return
	}
	lock, key, err := meet(a.Key)
	if err != nil {
		v.end("failed")
		return
	}
	v.lock, v.gentle = lock, a.Gentle
	answer, _ := json.Marshal(map[string]any{"key": key})
	v.plain(answer)
	go v.begin()
}

func (v *visit) begin() {
	awake := v.m.stayAwake()
	defer awake()
	go v.m.pointers(v.stop, func(p pointer) {
		v.say(map[string]any{"cursor": map[string]any{"png": p.png, "w": p.w, "h": p.h, "x": p.tx, "y": p.ty}})
	})
	go v.m.clips(v.stop, func(text string) { v.say(map[string]any{"clip": text}) })
	v.tell()
	tick := time.NewTicker(500 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-v.stop:
			return
		case now := <-tick.C:
			v.tend(now)
		}
	}
}

// tell says how the device stands.
func (v *visit) tell() {
	v.mu.Lock()
	at := v.at.ID
	v.mu.Unlock()
	v.say(map[string]any{"displays": v.m.displays(), "at": at, "locked": v.m.locked(), "types": v.m.mayType(), "stuns": Stuns})
}

// tend is done twice a second.
func (v *visit) tend(now time.Time) {
	v.mu.Lock()
	t := v.tally
	v.tally = tally{since: now}
	if len(v.sent) > 0 && now.Sub(v.sent[0].at) > forgotten {
		if now.Sub(v.heard) > forgotten {
			v.pace.stuck(now)
		}
		v.forget(now)
	}
	cam, rate, route := v.cam, v.pace.rate, "relay"
	if v.route != nil {
		route = "direct"
	}
	wait := v.pace.wait
	v.mu.Unlock()
	if cam != nil {
		if len(v.m.displays()) == 0 { // the pictures may not end by themselves when the last one goes
			v.end("stopped")
			return
		}
		cam.pace(rate)
		cam.look()
		v.fit()
	}
	ms := func(d time.Duration) float64 { return math.Round(float64(d)/float64(time.Millisecond)*10) / 10 }
	s := map[string]any{"route": route, "rate": rate, "wait": ms(wait), "pictures": float64(t.pictures) / max(now.Sub(t.since).Seconds(), 0.1),
		"bits": float64(t.bytes*8) / max(now.Sub(t.since).Seconds(), 0.1)}
	if t.made > 0 {
		s["capture"], s["encode"] = ms(t.capture/time.Duration(max(t.seen, 1))), ms(t.encoding/time.Duration(t.made))
	}
	v.say(map[string]any{"how": s, "locked": v.m.locked(), "types": v.m.mayType()})
}

// forget drops what was sent long ago and never heard of again. With v.mu held.
func (v *visit) forget(now time.Time) {
	i := 0
	for i < len(v.sent) && now.Sub(v.sent[i].at) > forgotten {
		i++
	}
	v.sent = v.sent[i:]
}

// say tells the page something, by the way that is open.
func (v *visit) say(what any) {
	raw, err := json.Marshal(what)
	if err != nil || v.over() {
		return
	}
	v.mu.Lock()
	d := v.route
	v.mu.Unlock()
	if d != nil && d.say(raw) {
		return
	}
	v.shut(kindText, raw)
}

var shutting sync.Mutex // what is shut first goes first

func (v *visit) shut(kind byte, raw []byte) {
	shutting.Lock()
	defer shutting.Unlock()
	v.post(v.lock.shut(append([]byte{kind}, raw...)))
}

// sealed hears what came through the Hub.
func (v *visit) sealed(raw []byte) {
	if v.lock == nil {
		return
	}
	what, err := v.lock.open(raw)
	if err != nil {
		v.end("failed")
		return
	}
	v.hear(what, nil)
}

// hear does what the page asks. from is the way of its own that it came by, if it did.
func (v *visit) hear(raw []byte, from *direct) {
	var a asks
	if json.Unmarshal(raw, &a) != nil || v.over() {
		return
	}
	switch a.Do {
	case "view":
		v.view(a)
	case "offer":
		v.offer(a.SDP)
	case "ice":
		v.mu.Lock()
		d := v.offered
		if d == nil {
			d = v.route
		}
		v.mu.Unlock()
		if d != nil {
			d.candidate(a.Ice)
		}
	case "relay": // the page sees nothing by the other way
		v.mu.Lock()
		d := v.route
		v.mu.Unlock()
		v.broken(d)
	case "drawn":
		v.drawn(a)
	case "whole":
		v.mu.Lock()
		cam := v.cam
		v.mu.Unlock()
		if cam != nil {
			cam.whole()
		}
	case "echo":
		v.mu.Lock()
		if a.Echo > 0 {
			v.echo = time.Duration(a.Echo * float64(time.Millisecond))
		}
		v.mu.Unlock()
		v.say(map[string]any{"echo": a.At})
	default:
		v.work(a)
	}
}

// work is what is done with the mouse and the keyboard.
func (v *visit) work(a asks) {
	v.mu.Lock()
	d := v.at
	if a.Do == "move" {
		// These may overtake each other.
		if a.N != 0 && a.N < v.moved {
			v.mu.Unlock()
			return
		}
		v.moved = a.N
	}
	v.mu.Unlock()
	unit := func(f float64) float64 {
		if math.IsNaN(f) {
			return 0
		}
		return min(max(f, 0), 1)
	}
	x, y := d.X+unit(a.X)*max(d.W-1, 0), d.Y+unit(a.Y)*max(d.H-1, 0)
	switch a.Do {
	case "move":
		v.m.move(x, y)
	case "press":
		v.m.press(a.Button, a.Down, a.Clicks, x, y)
	case "scroll":
		v.m.scroll(a.DX, a.DY)
	case "key":
		v.m.key(a.Code, a.Down)
	case "chord":
		for _, c := range a.Codes[:min(len(a.Codes), 6)] {
			v.m.key(c, true)
			time.Sleep(12 * time.Millisecond)
		}
		for i := min(len(a.Codes), 6) - 1; i >= 0; i-- {
			v.m.key(a.Codes[i], false)
		}
	case "text":
		v.m.typed(a.Text)
	case "clip":
		v.m.setClip(a.Text)
	case "lift":
		v.m.letGo()
	}
}

// view says which display the page wants and how large it shows it.
func (v *visit) view(a asks) {
	all := v.m.displays()
	if len(all) == 0 {
		v.wake(a)
		return
	}
	d := all[0]
	for _, one := range all {
		if one.ID == a.Display {
			d = one
		}
	}
	v.mu.Lock()
	v.room.w, v.room.h = a.W, a.H
	same := v.cam != nil && v.at.ID == d.ID && v.at == d
	if same || v.opening {
		v.mu.Unlock()
		v.fit()
		return
	}
	old := v.cam
	v.cam, v.opening, v.at = nil, true, d
	w, h := fit(d.PixelW, d.PixelH, a.W, a.H, v.pace.rate)
	v.w, v.h = w, h
	rate := v.pace.rate
	v.mu.Unlock()
	if old != nil {
		old.end()
	}
	go func() {
		cam, err := v.m.watch(d.ID, w, h, rate, v.hasRoom, v.picture, func(err error) {
			Log("the screen is no longer seen: %v", err)
			v.end("stopped")
		})
		v.mu.Lock()
		v.opening = false
		if err == nil && !v.over() {
			v.cam = cam
			v.mu.Unlock()
			v.tell()
			return
		}
		v.mu.Unlock()
		if err != nil {
			Log("the screen cannot be seen: %v", err)
			why := "failed"
			if errors.Is(err, errNotAllowed) {
				why = NotAllowed
			}
			v.end(why)
			return
		}
		cam.end()
	}()
}

// wake gives a display that slept the time to come back. That it should was said in begin.
func (v *visit) wake(a asks) {
	v.mu.Lock()
	already := v.waking
	v.waking, v.wanted = true, a
	v.mu.Unlock()
	if already {
		return
	}
	go func() {
		tick := time.NewTicker(100 * time.Millisecond)
		defer tick.Stop()
		for end := time.Now().Add(wakesIn); time.Now().Before(end); {
			select {
			case <-v.stop:
				return
			case <-tick.C:
			}
			if len(v.m.displays()) > 0 {
				v.mu.Lock()
				a := v.wanted
				v.waking = false
				v.mu.Unlock()
				v.view(a)
				return
			}
		}
		v.end(NoDisplay)
	}()
}

// fit makes the pictures as large as is of use now.
func (v *visit) fit() {
	v.mu.Lock()
	cam := v.cam
	w, h := fit(v.at.PixelW, v.at.PixelH, v.room.w, v.room.h, v.pace.rate)
	// Not for a few pixels, and not back and forth.
	small := math.Abs(float64(w-v.w)) < 0.08*float64(v.w)
	if cam == nil || w == v.w && h == v.h || small && w < v.at.PixelW {
		v.mu.Unlock()
		return
	}
	v.w, v.h = w, h
	v.mu.Unlock()
	cam.size(w, h)
}

// hasRoom is asked before a picture is made, so that one that was made is never thrown
// away: those after it would lean on it.
func (v *visit) hasRoom() bool {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.forget(time.Now())
	// The page says of each picture at once that it came through the Hub. Of those that came
	// by the other way browsers say so only ten times a second or so.
	told := 20 * time.Millisecond
	if v.route != nil {
		told = 130 * time.Millisecond
	}
	most := 3 + int((v.echo+told)*fps/time.Second)
	bytes := 0
	for _, s := range v.sent {
		if !s.key {
			bytes += s.bytes
		}
	}
	// What is on its way should be there within a moment.
	return len(v.sent) < most && float64(bytes*8) < float64(v.pace.rate)*(v.echo+told).Seconds()+600_000
}

// count has Safari begin anew in time. The chip that it leaves the pictures to is said to
// stumble when the count within them starts over, every 1024. With v.mu held.
func (v *visit) count(key bool) {
	if v.since++; key {
		v.since = 0
	}
	if v.gentle && v.since == 1000 && v.cam != nil {
		v.cam.whole()
	}
}

// picture is called for every one that was made, in order.
func (v *visit) picture(p picture) {
	now := time.Now()
	v.mu.Lock()
	if v.over() {
		v.mu.Unlock()
		return
	}
	v.number++
	n, d := v.number, v.route
	v.count(p.key)
	v.sent = append(v.sent, sent{n: n, at: now, bytes: len(p.data), key: p.key})
	v.tally.pictures++
	v.tally.bytes += len(p.data)
	if !p.encodedFrom.IsZero() {
		v.tally.made++
		v.tally.encoding += p.encoded.Sub(p.encodedFrom)
		if !p.captured.IsZero() {
			v.tally.seen++
			v.tally.capture += p.encodedFrom.Sub(p.captured)
		}
	}
	v.mu.Unlock()
	if d != nil {
		d.picture(n, p)
		return
	}
	head := make([]byte, headLong-1, headLong-1+len(p.data))
	binary.BigEndian.PutUint32(head, n)
	if p.key {
		head[4] = 1
	}
	binary.BigEndian.PutUint64(head[5:], uint64(p.at.Microseconds()))
	binary.BigEndian.PutUint16(head[13:], uint16(p.w))
	binary.BigEndian.PutUint16(head[15:], uint16(p.h))
	v.shut(kindPicture, append(head, p.data...))
}

// drawn is the page's word that a picture came through the Hub, and when.
func (v *visit) drawn(a asks) {
	v.came(a.N, time.Duration(a.At*float64(time.Millisecond)))
}

// came takes up to which picture all is there.
func (v *visit) came(n uint32, arrived time.Duration) {
	now := time.Now()
	v.mu.Lock()
	v.heard = now
	i := 0
	for i < len(v.sent) && v.sent[i].n <= n {
		if s := v.sent[i]; s.n == n {
			v.pace.came(s.at.Sub(v.began), arrived, s.bytes, s.key, now)
		}
		i++
	}
	v.sent = v.sent[i:]
	cam, rate := v.cam, v.pace.rate
	v.mu.Unlock()
	if cam != nil {
		cam.pace(rate)
		cam.look()
	}
}

// offer begins to look for a way of their own.
func (v *visit) offer(sdp string) {
	v.mu.Lock()
	old := v.offered
	v.offered = nil
	v.mu.Unlock()
	if old != nil {
		old.close()
	}
	d, answer, err := answerTo(v, sdp)
	if err != nil {
		Log("no way of their own: %v", err)
		return
	}
	v.mu.Lock()
	v.offered = d
	v.mu.Unlock()
	v.say(map[string]any{"answer": answer})
	d.start()
}

// found is called when a way of their own is open. From the next picture on it goes there.
func (v *visit) found(d *direct) {
	v.mu.Lock()
	if v.over() || v.offered != d {
		v.mu.Unlock()
		return
	}
	old := v.route
	v.route, v.offered = d, nil
	v.turnTo()
	cam := v.cam
	v.mu.Unlock()
	if old != nil {
		old.close()
	}
	if cam != nil {
		cam.whole()
	}
}

// turnTo begins anew with what is known of the way there. With v.mu held.
func (v *visit) turnTo() {
	rate := v.pace.rate
	v.pace = newPace()
	v.pace.rate = max(rate, 2_000_000)
	v.sent = nil
	v.heard = time.Now()
}

// broken goes back to the Hub.
func (v *visit) broken(d *direct) {
	if d == nil {
		return
	}
	v.mu.Lock()
	if v.offered == d {
		v.offered = nil
	}
	back := v.route == d
	if back {
		v.route = nil
		v.turnTo()
	}
	cam := v.cam
	v.mu.Unlock()
	d.close()
	if back {
		v.m.letGo() // what is held down would stay so if the word of it was lost
		if cam != nil {
			cam.whole()
		}
	}
}
