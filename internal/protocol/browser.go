package protocol

import (
	"encoding/json"

	"github.com/open-alex/alex/internal/domain"
)

// MethodBrowserFrame carries what goes on between the browser of a device and a page that
// shows it, in both directions and without an answer.
const MethodBrowserFrame = "browser.frame"

// BrowserMark is in what the browser of a device says of itself to every site. The owner
// may be signed in to Alex there: what comes from it is still not taken for his own hand,
// for an agent drives it as well.
const BrowserMark = "AlexBrowser/1"

// What a device says of its browser when it registers. Older ones say nothing.
const (
	BrowserOpen   = "open"
	BrowserClosed = "closed" // its grant holds the owner's work to some directories
	BrowserNone   = "none"   // there is none that will do
)

// BrowserFrame belongs to one page that shows the browser of a conversation, the Viewer.
type BrowserFrame struct {
	Viewer string          `json:"viewer"`
	Thread domain.ThreadID `json:"thread,omitempty"` // to the device: begin to show it
	Leave  bool            `json:"leave,omitempty"`  // to the device: no longer
	Over   string          `json:"over,omitempty"`   // from it: why there is nothing more
	Text   json.RawMessage `json:"text,omitempty"`   // in both directions, see package browser
	Data   []byte          `json:"data,omitempty"`   // a picture
}

// The import of the owner's own sign-ins from a browser of his into the one of Alex.
// Listing and taking run on the device that has his browser; the box is made and opened
// on the device whose browser receives it, so what crosses the Hub is shut to it.
const (
	MethodBrowserSources = "browser.sources" // his browsers on the device
	MethodBrowserSites   = "browser.sites"   // of whom one of them keeps something
	MethodBrowserKey     = "browser.key"     // the receiving device opens a box
	MethodBrowserTake    = "browser.take"    // the giving device fills and seals it
	MethodBrowserBring   = "browser.bring"   // the receiving device opens and puts it in
)

type BrowserSitesParams struct {
	Source string `json:"source"`
}

type BrowserTakeParams struct {
	Want json.RawMessage `json:"want"` // browser.Want
	To   []byte          `json:"to"`   // the receiving device's public key
}

type BrowserTakeResult struct {
	Sealed []byte `json:"sealed"`
}

type BrowserBringParams struct {
	Key    []byte `json:"key"`    // the public key the box was made for
	Sealed []byte `json:"sealed"` // what the giving device shut
}
