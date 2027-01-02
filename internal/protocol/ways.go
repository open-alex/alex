package protocol

// The ways in which the owner can connect to a device from his page.
const (
	WayTerminal = "terminal"
	WayBrowser  = "browser"
	WayDesktop  = "desktop"
	// WayTakeover is a terminal that belongs to a conversation. Devices offered that first.
	WayTakeover = "takeover"
	// WayConsents is not one of them. It says whether the system of a device has consents to
	// give, see MethodConsents.
	WayConsents = "consents"
)

// What a device says of each when it registers. Older ones say nothing of what came after
// them, which the Hub calls old, and of one that is not connected it says away.
const (
	WayOpen   = "open"
	WayClosed = "closed" // its grant holds the owner's work to some directories
	WayNone   = "none"   // it has nothing that will do
	WayOff    = "off"    // the owner has not turned it on there
	WayAsks   = "asks"   // its system wants his consent first, which he gives there
	WayUnfit  = "unfit"  // not on a system like this yet
	WayDark   = "dark"   // it has a desktop, but no display now that would show it
	WayOld    = "old"
	WayAway   = "away"
)
