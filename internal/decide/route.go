package decide

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
)

// Talk is a conversation a sentence may belong to.
type Talk struct {
	ID            string `json:"id"`
	Title         string `json:"title"`
	Status        string `json:"status"`
	LastUser      string `json:"last_user"`
	LastAssistant string `json:"last_assistant"`
	Running       bool   `json:"-"`
}

// What a routing choice can come to. A verb with a conversation reads "say_T1".
const (
	Say     = "say"
	Stop    = "stop"
	New     = "say_new"
	StopAll = "stop_all"
	Overall = "overall"
	Unclear = "unclear" // something is to stop, but not what
)

// Route asks what to do with a sentence that does not say itself which
// conversation it belongs to. The wording is measured with cases.json: change
// one only together with the other.
func Route(talks []Talk, message string) Question {
	return route(talks, "", message)
}

func route(talks []Talk, open, message string) Question {
	var stops, says []Option
	for _, t := range talks {
		if t.Running {
			stops = append(stops, Option{Stop + "_" + t.ID, fmt.Sprintf("user wants the assistant to stop working on the running task %s: %s", t.ID, t.Title)})
		}
		says = append(says, Option{Say + "_" + t.ID, fmt.Sprintf("question, answer, correction or added requirement for %s: %s", t.ID, t.Title)})
	}
	if len(stops) > 1 {
		stops = append(stops,
			Option{StopAll, "user wants every running task stopped"},
			Option{Unclear, "user wants something stopped but it is unclear which running task"})
	}
	options := slices.Concat(stops, says, []Option{
		{Overall, "user asks how all of the work is going, not about one conversation"},
		{New, "a separate request unrelated to the listed conversations, including asking to stop some other service, program or schedule"},
	})
	return Question{
		Ask:     "What should be done with new_message?",
		Options: options,
		State: struct {
			Talks   []Talk `json:"conversations"`
			Open    string `json:"open_conversation"`
			Message string `json:"new_message"`
		}{talks, cmp.Or(open, "none (home page)"), message},
	}
}

// Target splits a routing choice into what to do and with which conversation.
// The conversation is empty for the choices that name none.
func Target(choice string) (verb, talk string) {
	if choice == New || choice == StopAll || choice == Overall || choice == Unclear {
		return choice, ""
	}
	verb, talk, _ = strings.Cut(choice, "_")
	return verb, talk
}
