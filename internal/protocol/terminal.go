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

// EventTerminalEnded is in the journal of the device if the terminal had a conversation, so
// that the Hub hears of it also if it was away when the program there ended.
const EventTerminalEnded = "terminal.ended"

const (
	// TerminalChunk is the most that one frame carries, so that other messages on the
	// same connection never wait for long.
	TerminalChunk = 16 << 10
	// TerminalWindow is how much may be on its way to a page before that says it has
	// drawn it. The program in the terminal waits then.
	TerminalWindow = 256 << 10
)

// What a terminal went with while the program of its device was not there.
const (
	LostWithService  = "service"
	LostWithComputer = "computer"
)

type LeaveSession struct {
	SessionID domain.SessionID `json:"session_id"`
}

// TerminalInfo is a terminal on a device. One without Shell runs the program that goes on
// with a conversation, which is then out of Alex's hands: see TakesOver.
type TerminalInfo struct {
	ID        string           `json:"id"`
	SessionID domain.SessionID `json:"session_id,omitempty"` // of the conversation it was opened from, if any
	Shell     bool             `json:"shell,omitempty"`      // a command line
	Name      string           `json:"name,omitempty"`       // what the owner calls it
	Dir       string           `json:"dir,omitempty"`        // where it began
	Running   string           `json:"running,omitempty"`    // the program in front, if it is not the shell itself. Never what that was given
	StartedAt time.Time        `json:"started_at"`
}

func (t TerminalInfo) TakesOver() bool { return !t.Shell && t.SessionID != "" }

type TerminalOpen struct {
	TerminalInfo
	Cols int `json:"cols"`
	Rows int `json:"rows"`
}

// TerminalFrame belongs to one page that shows a terminal, the Viewer. A device
// serves the last one that attached.
type TerminalFrame struct {
	ID     string `json:"id"`
	Viewer string `json:"viewer,omitempty"`

	// to the device
	Attach bool    `json:"attach,omitempty"`
	Detach bool    `json:"detach,omitempty"`
	End    bool    `json:"end,omitempty"`
	Name   *string `json:"name,omitempty"` // the owner calls it something else now
	Cols   int     `json:"cols,omitempty"`
	Rows   int     `json:"rows,omitempty"`
	Ack    int64   `json:"ack,omitempty"`

	// from it. Replay comes first: so many bytes were written before.
	Replay *int64         `json:"replay,omitempty"`
	Ended  *TerminalEnded `json:"ended,omitempty"`
	Info   *TerminalInfo  `json:"info,omitempty"` // something about it has changed. This and Ended also come without a Viewer

	Data []byte `json:"data,omitempty"` // in both directions
}

type TerminalEnded struct {
	ID    string `json:"id"`
	Shell bool   `json:"shell,omitempty"`
	Code  int    `json:"code"`
	Cut   bool   `json:"cut,omitempty"` // it was ended from outside, or went with the computer
}
