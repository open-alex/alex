package protocol

import (
	"time"

	"github.com/open-alex/alex/internal/domain"
)

// MethodTurnFile fetches a piece of a file that an answer mentions.
const MethodTurnFile = "hub.turn_file"

// TurnFileParams names the file the way the answer does, so it may be relative
// to where the turn worked. Only the device knows where that was, and which
// directories it may hand out from.
type TurnFileParams struct {
	SessionID domain.SessionID `json:"session_id"`
	Path      string           `json:"path"`
	Offset    int64            `json:"offset,omitempty"`
}

type TurnFileResult struct {
	Name     string    `json:"name"`
	Size     int64     `json:"size"`
	Modified time.Time `json:"modified"`
	Data     []byte    `json:"data,omitempty"`
}
