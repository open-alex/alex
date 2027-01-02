package protocol

// The ways in which the owner can connect to a device from his page.
const (
	WayTerminal = "terminal"
	WayBrowser  = "browser"
	// WayTakeover is a terminal that belongs to a conversation. Devices offered that first.
	WayTakeover = "takeover"
)

// What a device says of each when it registers. Older ones say nothing of what came after
// them, which the Hub calls old, and of one that is not connected it says away.
const (
	WayOpen   = "open"
	WayClosed = "closed" // its grant holds the owner's work to some directories
	WayNone   = "none"   // it has nothing that will do
	WayOld    = "old"
	WayAway   = "away"
)
