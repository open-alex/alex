package decide

import (
	_ "embed"
	"encoding/json"
)

const (
	together = "together"
	separate = "separate"
)

// GoesWith asks whether a sentence belongs to what the owner said moments before it. People
// pass something on and say in a second message what to do with it, and nothing in "approve
// this one" tells which. Route shows only the beginning of what was said last, beside seven
// other conversations, and Earlier none of it, so a word in common draws the sentence to an old
// one. Here it is shown in full and alone. An order to stop and a wish for a conversation of its
// own are for Route, which knows what runs. The wording is measured with
// goes_with_cases.json: change one only together with the other.
func GoesWith(before []string, message string) Question {
	return Question{
		Name: "goes_with",
		Ask:  "The user sent previous_messages and, seconds later, new_message. Does new_message belong with them?",
		State: struct {
			Before  []string `json:"previous_messages"`
			Message string   `json:"new_message"`
		}{before, message},
		Options: []Option{
			{together, "it adds to, corrects, comments on, asks about or says what to do with previous_messages or something in them"},
			{separate, "a request of its own about something else, which is complete without previous_messages; or an order to stop or cancel work; or the user says outright to do it in a new or separate conversation"},
		},
	}
}

// Together tells whether it surely does. If not, it is sorted like any other.
func Together(a Answer) bool { return a.Choice == together && a.Sure >= SureEnough }

//go:embed goes_with_cases.json
var goesWithJSON []byte

// GoesWithCases are two or more messages in a row, all of them invented.
func GoesWithCases() []Case {
	var set []struct {
		Case
		Before []string `json:"before"`
	}
	if err := json.Unmarshal(goesWithJSON, &set); err != nil {
		panic(err)
	}
	out := make([]Case, len(set))
	for i, c := range set {
		out[i] = c.Case
		out[i].Question = GoesWith(c.Before, c.Say)
	}
	return out
}
