package feishu

import "github.com/open-alex/alex/internal/domain"

// Stop is something the owner stopped with a sentence, for the card under
// that sentence.
type Stop struct {
	Thread domain.ThreadID `json:"thread"`
	Name   string          `json:"name"`
	Rest   string          `json:"rest,omitempty"`  // what becomes of its reminders, and of what was handed over there
	Alone  string          `json:"alone,omitempty"` // what else runs and was left alone
	Idle   bool            `json:"idle,omitempty"`  // nothing ran there itself, so Rest says it all
}

func TextCard(client RichClient, target ReplyTarget, text string) map[string]any {
	return InstantCards(client, target, TurnStateCompleted, text)[0]
}
