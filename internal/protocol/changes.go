package protocol

import "github.com/open-alex/alex/internal/domain"

// MethodTurnChanges asks a device which files the work of a conversation
// changed there. The device knows the directory; the Hub cannot name one.
const MethodTurnChanges = "hub.turn_changes"

// MethodTurnUndo asks a device to put the files back that the last turn of a
// conversation changed, or what that would come to.
const MethodTurnUndo = "hub.turn_undo"

// MethodPutBack asks a device to bring what a conversation did in a copy of the
// owner's directory back there. MethodDropCopy asks to remove the copy.
const (
	MethodPutBack  = "hub.put_back"
	MethodDropCopy = "hub.drop_copy"
)

// What to show of a conversation's changes. A device of an older version, and
// one that is not told, shows those of the last turn.
const (
	AllTurns = "all"
	LastTurn = "turn"
)

type TurnChangesRequest struct {
	SessionID domain.SessionID `json:"session_id"`
}

// TurnUndoRequest without a turn only asks. Going ahead takes the turn from the
// answer, so that nothing is undone the owner has not seen.
type TurnUndoRequest struct {
	SessionID domain.SessionID `json:"session_id"`
	Turn      string           `json:"turn,omitempty"`

	Copy   string `json:"copy,omitempty"`   // where the conversation has its own, whichever of its sessions made it
	Of     string `json:"of,omitempty"`     // of the changes to show
	Keep   bool   `json:"keep,omitempty"`   // the copy, once all of it is back
	Force  bool   `json:"force,omitempty"`  // drops what is only in the copy
	Agreed string `json:"agreed,omitempty"` // the key of what goes with it, as it was shown
}

// Nothing is removed from the disk: what an undo takes out of the way goes to
// Aside, or to a new directory in there as long as it is only asked about.
type TurnUndone struct {
	Turn      string   `json:"turn"`
	Dir       string   `json:"dir,omitempty"`       // where it worked, the owner's directory or a copy
	Back      []string `json:"back,omitempty"`      // get what they held before the turn
	Removed   []string `json:"removed,omitempty"`   // were not there before it
	Kept      []string `json:"kept,omitempty"`      // neither, but Git was not to see them
	Committed bool     `json:"committed,omitempty"` // the changes are in a commit, which stays
	InCommit  []string `json:"in_commit,omitempty"` // which of them
	Done      bool     `json:"done,omitempty"`

	Aside      string `json:"aside,omitempty"`
	AsideFiles int    `json:"aside_files,omitempty"`
	AsideBytes int64  `json:"aside_bytes,omitempty"`
}

// TurnFile is a file that a turn left different from how it found it. Where nobody
// can count lines, as in a picture, there is only its name.
type TurnFile struct {
	Path    string `json:"path"`
	Added   int    `json:"added,omitempty"`
	Removed int    `json:"removed,omitempty"`
}
