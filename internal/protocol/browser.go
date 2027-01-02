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
