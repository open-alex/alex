package protocol

import (
	"time"

	"github.com/open-alex/alex/internal/domain"
)

const (
	// MethodTerminalOpen starts a terminal on a device. MethodTerminalFrame carries what
	// goes on in one, in both directions and without an answer.
	MethodTerminalOpen  = "hub.terminal_open"
	MethodTerminalFrame = "terminal.frame"
	// MethodLeaveSession has a device end what it keeps ready for the next words of a
	// session. Another program goes on with that now, and an executor may let only one.
	MethodLeaveSession = "hub.leave_session"
)

// EventTerminalEnded is in the journal of the device, so that the Hub hears of it
// also if it was away when the program in the terminal ended.
const EventTerminalEnded = "terminal.ended"

// What a device says of terminals when it registers. Older ones say nothing.
const (
	TerminalsOpen   = "open"
	TerminalsClosed = "closed" // its grant holds the owner's work to some directories
)

const (
	// TerminalChunk is the most that one frame carries, so that other messages on the
	// same connection never wait for long.
	TerminalChunk = 16 << 10
	// TerminalWindow is how much may be on its way to a page before that says it has
	// drawn it. The program in the terminal waits then.
	TerminalWindow = 256 << 10
)

type LeaveSession struct {
	SessionID domain.SessionID `json:"session_id"`
}

type TerminalInfo struct {
	ID        string           `json:"id"`
	SessionID domain.SessionID `json:"session_id"`
	Shell     bool             `json:"shell,omitempty"` // only a command line, the conversation goes on without it
	StartedAt time.Time        `json:"started_at"`
}

type TerminalOpen struct {
	TerminalInfo
	Dir  string `json:"dir,omitempty"` // for a shell, if the record of the session names none
	Cols int    `json:"cols"`
	Rows int    `json:"rows"`
}

// TerminalFrame belongs to one page that shows a terminal, the Viewer. A device
// serves the last one that attached.
type TerminalFrame struct {
	ID     string `json:"id"`
	Viewer string `json:"viewer,omitempty"`

	// to the device
	Attach bool  `json:"attach,omitempty"`
	Detach bool  `json:"detach,omitempty"`
	End    bool  `json:"end,omitempty"`
	Cols   int   `json:"cols,omitempty"`
	Rows   int   `json:"rows,omitempty"`
	Ack    int64 `json:"ack,omitempty"`

	// from it. Replay comes first: so many bytes were written before.
	Replay *int64         `json:"replay,omitempty"`
	Ended  *TerminalEnded `json:"ended,omitempty"`

	Data []byte `json:"data,omitempty"` // in both directions
}

type TerminalEnded struct {
	ID    string `json:"id"`
	Shell bool   `json:"shell,omitempty"`
	Code  int    `json:"code"`
	Cut   bool   `json:"cut,omitempty"` // it was ended from outside, or went with the computer
}
