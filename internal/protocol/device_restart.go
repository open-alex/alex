package protocol

// MethodRestart has a device program end its work cleanly and start itself anew, with the
// arguments it was started with. It carries no command. Only a program that registered with
// Restarts is asked.
const MethodRestart = "hub.restart_program"

type DeviceRestart struct {
	// Interrupt says that the owner agreed to cut off the turns that run there, as in DeviceUpdate.
	Interrupt bool `json:"interrupt,omitempty"`
}

// What keeps a device program running, as it says itself when it registers. A program from
// before that says nothing.
const (
	ServiceSystemd = "systemd"
	ServiceLaunchd = "launchd"
	ServiceGuard   = "guard" // Alex's own background process, which a reboot ends
	ServiceNone    = "none"  // it ends with its terminal
)
