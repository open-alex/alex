package protocol

import "github.com/open-alex/alex/internal/domain"

// MethodTurnChanges asks a device which files the work of a conversation
// changed there. The device knows the directory; the Hub cannot name one.
const MethodTurnChanges = "hub.turn_changes"

// MethodTurnUndo asks a device to put the files back that the last turn of a
// conversation changed. An answer without an error names at least one file.
const MethodTurnUndo = "hub.turn_undo"

type TurnChangesRequest struct {
	SessionID domain.SessionID `json:"session_id"`
}

type TurnUndone struct {
	Files     []string `json:"files"`
	Committed bool     `json:"committed,omitempty"` // the changes are in a commit, which stays
}
