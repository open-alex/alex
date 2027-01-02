package desktop

import (
	"errors"
	"fmt"
	"sync"
	"time"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
)

// shot is a picture of the screen as the system hands it over. Whoever has it releases it.
type shot struct {
	image    uintptr
	w, h     int
	at       time.Duration
	captured time.Time // when it was on the screen
}

func (s shot) free() {
	if s.image != 0 {
		mac.release(s.image)
	}
}

// screen is a display that is being watched.
type screen struct {
	stream, config, out id
	fps                 int
	got                 func(shot)
	over                func(error)
	once                sync.Once
}

var (
	screens  sync.Map // by the object that the system calls
	eyes     = sync.OnceValues(makeEyes)
	timebase struct{ num, den uint32 }
	ticks    func() uint64
)

const (
	bgra     = 0x42475241
	nv12full = 0x34323066 // 420f
)

// makeEyes is the class whose object the system hands the pictures to.
func makeEyes() (objc.Class, error) {
	purego.RegisterLibFunc(&ticks, mac.syms["System"], "mach_absolute_time")
	var base func(*struct{ num, den uint32 }) int32
	purego.RegisterLibFunc(&base, mac.syms["System"], "mach_timebase_info")
	base(&timebase)
	var protocols []*objc.Protocol
	for _, name := range []string{"SCStreamOutput", "SCStreamDelegate"} {
		if p := objc.GetProtocol(name); p != nil {
			protocols = append(protocols, p)
		}
	}
	return objc.RegisterClass("AlexScreenEyes", objc.GetClass("NSObject"), protocols, nil, []objc.MethodDef{
		{Cmd: sel("stream:didOutputSampleBuffer:ofType:"), Fn: func(self id, _ objc.SEL, _ id, sample uintptr, kind int) {
			if s, ok := screens.Load(self); ok && kind == 0 {
				s.(*screen).sample(sample)
			}
		}},
		{Cmd: sel("stream:didStopWithError:"), Fn: func(self id, _ objc.SEL, _, e id) {
			if s, ok := screens.Load(self); ok {
				s.(*screen).end(said(e))
			}
		}},
	})
}

func (s *screen) end(err error) { s.once.Do(func() { s.over(err) }) }

// await turns an answer that comes later into one that is waited for.
func await(ask func(done objc.Block), within time.Duration) error {
	answer := make(chan error, 1)
	block := objc.NewBlock(func(_ objc.Block, e id) {
		select {
		case answer <- said(e):
		default:
		}
	})
	defer block.Release()
	ask(block)
	select {
	case err := <-answer:
		return err
	case <-time.After(within):
		return errors.New("the system does not answer")
	}
}

// watch hands over every picture of a display, as large as asked for.
func watch(display uint32, w, h, fps int, got func(shot), over func(error)) (*screen, error) {
	if err := load(); err != nil {
		return nil, err
	}
	kind, err := eyes()
	if err != nil {
		return nil, err
	}
	type content struct {
		of  id
		err error
	}
	found := make(chan content, 1)
	block := objc.NewBlock(func(_ objc.Block, c, e id) {
		if c != 0 {
			c.Send(sel("retain"))
		}
		select {
		case found <- content{c, said(e)}:
		default:
		}
	})
	defer block.Release()
	class("SCShareableContent").Send(sel("getShareableContentExcludingDesktopWindows:onScreenWindowsOnly:completionHandler:"), false, true, block)
	var c content
	select {
	case c = <-found:
	case <-time.After(10 * time.Second):
		return nil, errors.New("the system does not say what screens there are")
	}
	if c.of == 0 {
		if !mac.mayCapture() {
			return nil, errNotAllowed
		}
		return nil, fmt.Errorf("the screen cannot be seen: %w", c.err)
	}
	defer c.of.Send(sel("release"))
	s := &screen{fps: fps, got: got, over: over}
	err = errNoScreen
	pooled(func() {
		list := c.of.Send(sel("displays"))
		for i := range objc.Send[uint64](list, sel("count")) {
			d := list.Send(sel("objectAtIndex:"), i)
			if objc.Send[uint32](d, sel("displayID")) != display {
				continue
			}
			filter := class("SCContentFilter").Send(sel("alloc")).Send(sel("initWithDisplay:excludingWindows:"), d, class("NSArray").Send(sel("array")))
			defer filter.Send(sel("release"))
			s.config = class("SCStreamConfiguration").Send(sel("alloc")).Send(sel("init"))
			s.shape(w, h)
			s.config.Send(sel("setPixelFormat:"), uint32(nv12full))
			s.config.Send(sel("setColorMatrix:"), id(named("CoreGraphics", "kCGDisplayStreamYCbCrMatrix_ITU_R_709_2")))
			s.config.Send(sel("setColorSpaceName:"), id(named("CoreGraphics", "kCGColorSpaceITUR_709")))
			s.config.Send(sel("setShowsCursor:"), false) // the page draws it, without waiting for a picture
			s.config.Send(sel("setQueueDepth:"), 5)
			s.out = id(kind).Send(sel("alloc")).Send(sel("init"))
			screens.Store(s.out, s)
			s.stream = class("SCStream").Send(sel("alloc")).Send(sel("initWithFilter:configuration:delegate:"), filter, s.config, s.out)
			queue := mac.queueCreate("io.github.open-alex.screen", 0)
			var e id
			if s.stream == 0 || !objc.Send[bool](s.stream, sel("addStreamOutput:type:sampleHandlerQueue:error:"), s.out, 0, queue, unsafe.Pointer(&e)) {
				err = fmt.Errorf("the screen cannot be watched: %w", said(e))
				return
			}
			err = nil
			return
		}
	})
	if err == nil {
		err = await(func(done objc.Block) { s.stream.Send(sel("startCaptureWithCompletionHandler:"), done) }, 10*time.Second)
	}
	if err != nil {
		screens.Delete(s.out)
		return nil, err
	}
	return s, nil
}

func (s *screen) shape(w, h int) {
	s.config.Send(sel("setWidth:"), uint64(w))
	s.config.Send(sel("setHeight:"), uint64(h))
	// Half of it, or a picture that comes a little early is left out and the pace halves.
	s.config.Send(sel("setMinimumFrameInterval:"), when{Value: 1, Scale: int32(s.fps * 2), Flags: 1})
}

// resize has the system draw the pictures in another size from the next one on.
func (s *screen) resize(w, h int) error {
	return await(func(done objc.Block) {
		pooled(func() {
			s.shape(w, h)
			s.stream.Send(sel("updateConfiguration:completionHandler:"), s.config, done)
		})
	}, 5*time.Second)
}

func (s *screen) stop() {
	s.once.Do(func() {})
	_ = await(func(done objc.Block) { s.stream.Send(sel("stopCaptureWithCompletionHandler:"), done) }, 3*time.Second)
	screens.Delete(s.out)
	// What is left of it is let go with this program, which ends with the last viewer.
}

// sample is called for every picture, and also to say that nothing has changed.
func (s *screen) sample(sample uintptr) {
	image := mac.sampleImage(sample)
	if image == 0 {
		return
	}
	now := time.Now()
	status, shown := 0, uint64(0)
	pooled(func() {
		notes := id(mac.sampleNotes(sample, false))
		if notes == 0 || objc.Send[uint64](notes, sel("count")) == 0 {
			return
		}
		first := notes.Send(sel("objectAtIndex:"), uint64(0))
		if v := first.Send(sel("objectForKey:"), id(named("ScreenCaptureKit", "SCStreamFrameInfoStatus"))); v != 0 {
			status = objc.Send[int](v, sel("integerValue"))
		}
		if v := first.Send(sel("objectForKey:"), id(named("ScreenCaptureKit", "SCStreamFrameInfoDisplayTime"))); v != 0 {
			shown = objc.Send[uint64](v, sel("unsignedLongLongValue"))
		}
	})
	if status != 0 {
		return
	}
	captured := now
	if was := ticks(); shown != 0 && shown < was && timebase.den != 0 {
		if age := time.Duration((was - shown) * uint64(timebase.num) / uint64(timebase.den)); age < time.Second {
			captured = now.Add(-age)
		}
	}
	t := mac.sampleTime(sample)
	mac.retain(image)
	s.got(shot{image: image, w: int(mac.imageWidth(image)), h: int(mac.imageHeight(image)),
		at: time.Duration(float64(t.Value) / float64(max(t.Scale, 1)) * float64(time.Second)), captured: captured})
}

// displaysHere are the screens that show something, the main one first.
func displaysHere() []Display {
	if load() != nil {
		return nil
	}
	var ids [16]uint32
	var n uint32
	if mac.displays(uint32(len(ids)), &ids[0], &n) != 0 {
		return nil
	}
	var list []Display
	for _, one := range ids[:n] {
		b := mac.bounds(one)
		d := Display{ID: one, X: b.X, Y: b.Y, W: b.W, H: b.H, Main: one == mac.mainDisplay(), Builtin: mac.isBuiltin(one) != 0}
		if mode := mac.modeOf(one); mode != 0 {
			d.PixelW, d.PixelH = int(mac.modeWide(mode)), int(mac.modeHigh(mode))
			mac.release(mode)
		}
		if d.Main {
			list = append([]Display{d}, list...)
		} else {
			list = append(list, d)
		}
	}
	return list
}
