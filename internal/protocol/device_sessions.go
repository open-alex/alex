package protocol

import "time"

// MethodDeviceSessions asks which conversations the owner has had in the coding
// tools of a device by themselves.
const MethodDeviceSessions = "hub.device_sessions"

// DeviceSession is one of them, without what was said in it.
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

// MethodSessionWords asks what was said in one of them.
const MethodSessionWords = "hub.device_session_words"

type SessionWordsParams struct {
	Source string `json:"source"`
	ID     string `json:"id"`
	From   int    `json:"from"` // how many lines the Hub has already
}

// SpokenLine is one thing that the owner or the tool said. Keys are masked on the
// device. Not every tool notes the time.
type SpokenLine struct {
	Mine bool      `json:"mine,omitempty"`
	At   time.Time `json:"at,omitzero"`
	Text string    `json:"text"`
}

// SessionWords is a part of a conversation, as much as fits into an answer.
type SessionWords struct {
	Lines []SpokenLine `json:"lines"`
	More  bool         `json:"more,omitempty"`
	Note  string       `json:"note,omitempty"` // what the tool did not keep
}
