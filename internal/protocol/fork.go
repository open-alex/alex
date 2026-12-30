package protocol

import (
	"strings"

	"github.com/open-alex/alex/internal/domain"
)

// Fork begins a session with all that another one on the same device knew after one
// of its turns. That other one stays as it is and may go on by itself.
type Fork struct {
	Session domain.SessionID `json:"session_id"`
	Ref     string           `json:"ref"`            // what its executor calls it
	At      string           `json:"at,omitempty"`   // the last turn it keeps, as AdapterEvent.Turn has it. Empty keeps all of them
	Note    string           `json:"note,omitempty"` // told instead if the executor cannot open that
}

// Afresh is what a turn is told that begins without the fork it was to have.
func (f *Fork) Afresh(ledger string) string {
	if f == nil || f.Note == "" {
		return ledger
	}
	return strings.TrimSpace(ledger + "\n\n<alex_delta>\n" + f.Note + "\n</alex_delta>")
}
