package protocol

import "github.com/open-alex/alex/internal/domain"

// MethodTurnChanges asks a device which files the work of a conversation
// changed there. The device knows the directory; the Hub cannot name one.
const MethodTurnChanges = "hub.turn_changes"

// MethodTurnUndo asks a device to put the files back that the last turn of a
// conversation changed, or what that would come to.
const MethodTurnUndo = "hub.turn_undo"

type TurnChangesRequest struct {
	SessionID domain.SessionID `json:"session_id"`
}

// TurnUndoRequest without a turn only asks. Going ahead takes the turn from the
// answer, so that nothing is undone the owner has not seen.
type TurnUndoRequest struct {
	SessionID domain.SessionID `json:"session_id"`
	Turn      string           `json:"turn,omitempty"`
	Leave     bool             `json:"leave,omitempty"` // an undo that broke off, where it got stuck
}

// Nothing is removed from the disk: what an undo takes out of the way goes to
// Aside, or to a new directory in there as long as it is only asked about.
type TurnUndone struct {
	Turn      string   `json:"turn"`
	Back      []string `json:"back,omitempty"`      // get what they held before the turn
	Removed   []string `json:"removed,omitempty"`   // were not there before it
	Kept      []string `json:"kept,omitempty"`      // neither, but Git was not to see them
	Index     bool     `json:"index,omitempty"`     // the files are done, what is staged of them is left
	Committed bool     `json:"committed,omitempty"` // the changes are in a commit, which stays
	Done      bool     `json:"done,omitempty"`

	Aside      string   `json:"aside,omitempty"`
	AsideFiles int      `json:"aside_files,omitempty"`
	AsideBytes int64    `json:"aside_bytes,omitempty"`
	Stuck      []string `json:"stuck,omitempty"` // an undo before this one could not give these back; they are aside
}
