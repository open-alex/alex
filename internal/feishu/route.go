package feishu

import (
	"slices"
	"strings"

	"github.com/open-alex/alex/internal/domain"
)

const NewTopicKey = "feishu-new-topic:"

// Quote is what a reply points at, as far as Alex can tell.
type Quote struct {
	Thread  domain.ThreadID   `json:"thread,omitempty"`
	Message domain.MessageID  `json:"message,omitempty"` // whose words were quoted: an answer of Alex, or the owner's own
	About   []domain.ThreadID `json:"about,omitempty"`   // the conversations those words list, when they are about several
	Text    string            `json:"-"`                 // those words, as the model got them
}

func (q *Quote) AboutThreads() []domain.ThreadID {
	if q == nil {
		return nil
	}
	return slices.Clone(q.About)
}

func (q *Quote) Words() string {
	if q == nil {
		return ""
	}
	return q.Text
}

func (q *Quote) ThreadID() domain.ThreadID {
	if q == nil {
		return ""
	}
	return q.Thread
}

// WholeAnswer is what stands above the next words of a turn: its answers before
// the owner cut in or somebody else took it over. Who goes on after a half one
// says it anew.
func WholeAnswer(said []domain.Message) string {
	var parts []string
	for _, m := range said {
		if !m.Unfinished {
			parts = append(parts, m.Content)
		}
	}
	return strings.Join(parts, "\n\n")
}
