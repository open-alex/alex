// Package desktop shows the screen of a device on a page of the owner and has the page
// work its mouse and keyboard.
//
// What the screen shows, what is typed and what is on the clipboard goes from one end to
// the other and nowhere else: none of it is kept or logged, and what lies between can
// read none of it.
package desktop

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
