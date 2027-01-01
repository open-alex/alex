package protocol

import (
	"fmt"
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
	// Among asks which of these name a file that can be fetched, instead of
	// fetching one. A device with an older Alex refuses it: there is no path.
	Among []string `json:"among,omitempty"`
	// Have is the Version the reader has. While the file is still that, it comes without
	// its data. An older Alex sends that all the same.
	Have string `json:"have,omitempty"`
	// OnPage is for the owner's own page, which shows it to him and keeps nothing.
	OnPage bool `json:"on_page,omitempty"`
}

type TurnFileResult struct {
	Name     string    `json:"name"`
	Size     int64     `json:"size"`
	Modified time.Time `json:"modified"`
	// How long ago that was. The clocks of two devices differ. Nothing from an older Alex.
	Age   time.Duration `json:"age,omitempty"`
	Data  []byte        `json:"data,omitempty"`
	There []string      `json:"there,omitempty"`
}

// Version is another one as soon as the file is written anew.
func (r TurnFileResult) Version() string {
	return fmt.Sprintf("%x-%x", r.Size, r.Modified.UnixNano())
}
