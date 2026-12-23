package protocol

import "github.com/open-alex/alex/internal/domain"

// MethodTurnChanges asks a device which files the work of a conversation
// changed there. The device knows the directory; the Hub cannot name one.
const MethodTurnChanges = "hub.turn_changes"

type TurnChangesRequest struct {
	SessionID domain.SessionID `json:"session_id"`
}
