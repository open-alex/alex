package protocol

const (
	// MethodDesktopFrame carries what goes on between the screen of a device and a page that
	// shows it, in both directions and without an answer.
	MethodDesktopFrame = "desktop.frame"
	// MethodDesktopSet turns it on or off and says how the device stands.
	MethodDesktopSet = "desktop.set"
)

// DesktopFrame belongs to one page that shows the screen of a device, the Viewer. The two
// ends first say their keys in Text. After that all is in Data, shut, so that the Hub
// passes on what it cannot read.
type DesktopFrame struct {
	Viewer string `json:"viewer"`
	Start  bool   `json:"start,omitempty"` // to the device: a page is there
	Leave  bool   `json:"leave,omitempty"` // to the device: no longer
	Over   string `json:"over,omitempty"`  // from it: why there is nothing more
	Way    string `json:"way,omitempty"`   // from it, for the Hub and no page: how it stands by now
	Text   []byte `json:"text,omitempty"`
	Data   []byte `json:"data,omitempty"`
}

type DesktopSetParams struct {
	Open *bool `json:"open,omitempty"` // nil leaves it as it is
	Ask  bool  `json:"ask,omitempty"`  // have the system there ask for what is missing
}

// DesktopStanding is what a device answers.
type DesktopStanding struct {
	Way     string `json:"way"`               // one of WayOpen and its like
	Types   bool   `json:"types,omitempty"`   // its mouse and keyboard may be worked
	Program string `json:"program,omitempty"` // what the owner lets see the screen there
	System  string `json:"system,omitempty"`  // the version of macOS
}
