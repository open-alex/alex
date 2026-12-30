package protocol

import "time"

// MethodDeviceSessions asks which conversations the owner has had in the coding
// tools of a device by themselves. What was said in them stays there.
const MethodDeviceSessions = "hub.device_sessions"

// DeviceSession is all that leaves the device of one conversation.
type DeviceSession struct {
	Source  string    `json:"source"` // cc, codex, agy, cursor or opencode
	ID      string    `json:"id"`
	Title   string    `json:"title"`
	Started time.Time `json:"started,omitzero"`
	Updated time.Time `json:"updated,omitzero"`
	Dir     string    `json:"-"`                 // stays on the device
	Repo    string    `json:"repo,omitempty"`    // address of the repository it was in, without credentials
	RepoID  string    `json:"repo_id,omitempty"` // the same as in the list of repositories
}

// SessionSource tells how reading one tool went. Without a Problem the list has
// everything of it, so what is missing there is gone from the device.
type SessionSource struct {
	Source  string `json:"source"`
	Count   int    `json:"count"`
	Problem string `json:"problem,omitempty"`
}

type DeviceSessions struct {
	Sessions []DeviceSession `json:"sessions"`
	Sources  []SessionSource `json:"sources"`
}
