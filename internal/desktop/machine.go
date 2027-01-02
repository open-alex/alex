package desktop

import "time"

const fps = 60

// A picture is one of the screen that is ready to go: H.264 in Annex B.
type picture struct {
	data []byte
	key  bool          // it stands alone
	at   time.Duration // on the clock of the screen
	// When it was on the screen, was given to the encoder and came out of it. The first is
	// zero for one that was made again, the second for the first of an encoder, which has to
	// wake up before that and says nothing of the others.
	captured, encodedFrom, encoded time.Time
	w, h                           int
}

// pointer is how the mouse looks on the device, as PNG, and where in it the tip is.
type pointer struct {
	png          []byte
	w, h, tx, ty float64
}

// camera has the pictures of one display made. None is made while room says no, and the
// newest is as soon as there is some.
type camera interface {
	look()         // there may be room again
	whole()        // the next one has to stand alone
	pace(rate int) // bits a second
	size(w, h int) // of the pictures from now on
	end()
}

// machine is what a system has to offer for its screen to be worked from afar.
type machine interface {
	displays() []Display
	watch(display uint32, w, h, rate int, room func() bool, out func(picture), over func(error)) (camera, error)

	move(x, y float64)
	press(button int, down bool, clicks int, x, y float64)
	scroll(dx, dy float64)
	key(code string, down bool)
	typed(text string)
	letGo()

	pointers(stop <-chan struct{}, tell func(pointer))
	clips(stop <-chan struct{}, tell func(string))
	setClip(text string)
	locked() bool
	mayType() bool
	stayAwake() (sleep func())
}
