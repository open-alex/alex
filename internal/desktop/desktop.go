// Package desktop shows the screen of a device on a page of the owner and has the page
// work its mouse and keyboard.
//
// What the screen shows, what is typed and what is on the clipboard goes from one end to
// the other and nowhere else: none of it is kept or logged, and what lies between can
// read none of it.
package desktop

import "errors"

// Display is a screen of the device, in the points its mouse moves in.
type Display struct {
	ID      uint32  `json:"id"`
	X       float64 `json:"x"`
	Y       float64 `json:"y"`
	W       float64 `json:"w"`
	H       float64 `json:"h"`
	PixelW  int     `json:"pw"`
	PixelH  int     `json:"ph"`
	Main    bool    `json:"main,omitempty"`
	Builtin bool    `json:"builtin,omitempty"`
}

var errNotAllowed = errors.New("the system does not let this program see the screen")

// Log takes what goes wrong, never what is seen or typed.
var Log = func(format string, args ...any) {}

// Standing is how a device stands with showing its screen.
type Standing struct {
	State    string    `json:"state"`
	Sees     bool      `json:"sees,omitempty"`  // its system lets this program see the screen
	Types    bool      `json:"types,omitempty"` // its mouse and keyboard may be worked
	Displays []Display `json:"displays,omitempty"`
}

// Allowance is what a Mac lets the program of the device do itself, apart from the one for
// the screen.
type Allowance struct {
	Files   string `json:"files"` // a word of protocol.ConsentGiven and its like
	Control bool   `json:"control,omitempty"`
}

// How a device can stand.
const (
	Ready       = "ready"
	NotAllowed  = "not-allowed" // the system does not let Alex see the screen yet
	NoScreen    = "no-screen"   // there is no desktop here
	NoDisplay   = "no-display"  // there is one, but no display that would show it
	Unsupported = "unsupported"
)
