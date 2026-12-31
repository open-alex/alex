package feishu

import (
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/say"
)

// Shown is what became of a message from Feishu so far: enough for a Hub
// that has just started to bring it to an end.
type Shown struct {
	Answer   string           `json:"answer,omitempty"`   // the static reply or the last relay card
	Turn     domain.MessageID `json:"turn,omitempty"`     // the message that began the turn which answers this one
	Card     string           `json:"card,omitempty"`     // the card with the process, as CardKit numbers it
	Message  string           `json:"message,omitempty"`  // the message that shows the card
	Reaction string           `json:"reaction,omitempty"` // Alex's mark on the message
	State    TurnState        `json:"state,omitempty"`    // how it ended, unless it went well
	Again    int              `json:"again,omitempty"`    // how often it was to be answered once more
	Anew     bool             `json:"anew,omitempty"`     // the answer came as a message of its own although there was a card
}

func (s Shown) Visible() bool { return s.Message != "" || s.Reaction != "" || s.State != "" }

var Merged = say.Later("你又补了一句，结果回在后一句下面。")

// ReplyKey names the row that answers m, the sentence a turn was asked
// with. What was said on the page has none.
const ReplyKey = `'feishu-reply-'||(SELECT CASE WHEN f.sender_id='feishu' THEN f.external_msg_id END FROM messages f
  WHERE f.thread_id=m.thread_id AND f.sender_type='user' AND f.sender_id<>'handoff' AND f.rowid<=m.rowid ORDER BY f.rowid DESC LIMIT 1)`

type WaitingReply struct {
	domain.OutboxEntry
	Shown Shown
}
