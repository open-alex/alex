package protocol

// MethodConsents says what the system of a device lets Alex do there, and has it ask the
// owner for one thing more. Only he can say yes, in front of that device.
const MethodConsents = "system.consents"

// What Alex has a use for on a Mac.
const (
	ConsentFiles   = "files"   // all files of his account, for the program of the device
	ConsentScreen  = "screen"  // these two are for the program that shows the screen
	ConsentHands   = "hands"   // mouse and keyboard, when he is there from afar
	ConsentControl = "control" // the same for the program of the device, and so for the executors
)

const (
	ConsentGiven   = "given"
	ConsentMissing = "missing"
	ConsentUnknown = "unknown" // the system gives no way to tell
)

type ConsentsParams struct {
	Ask string `json:"ask,omitempty"`
}

type Consent struct {
	Name    string `json:"name"`
	State   string `json:"state"`
	Program string `json:"program"` // what he lets do it there
}

type Consents struct {
	Consents []Consent `json:"consents"`
	System   string    `json:"system,omitempty"`  // the version of macOS
	Desktop  string    `json:"desktop,omitempty"` // for the Hub: how its screen stands by now, if that is turned on
}
