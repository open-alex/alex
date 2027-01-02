package decide

import (
	_ "embed"
	"encoding/json"
)

const (
	through = "until_done"
	once    = "once"
)

// SeenThrough asks whether the owner wants something pursued by Alex itself until it is
// reached, over as many turns as that takes, and not only worked on or answered. An order is
// not one because it is urgent or has several parts. The wording is measured with
// through_cases.json: change one only together with the other.
func SeenThrough(message string) Question {
	return Question{
		Name: "through",
		Ask:  "Does the user explicitly make the assistant responsible for pursuing this by itself until the result is reached?",
		State: struct {
			Message string `json:"new_message"`
		}{message},
		Options: []Option{
			{through, "the user explicitly says so: take full responsibility for the outcome, keep going round after round, do not stop or come back until it is done, see it through to the end, own this goal"},
			{once, "an ordinary request, however large, urgent or detailed, also with steps such as fix, test and release; a question; an answer or correction; an order to go on, take over unfinished work, or stop; words that only mention, quote or discuss such responsibility or goals; or the user says to do just a part or not to start yet"},
		},
	}
}

// Through tells whether he surely wants that.
func Through(a Answer) bool { return a.Choice == through && a.Sure >= SureEnough }

//go:embed through_cases.json
var throughJSON []byte

// SeenThroughCases are single sentences, all of them invented.
func SeenThroughCases() []Case {
	var out []Case
	if err := json.Unmarshal(throughJSON, &out); err != nil {
		panic(err)
	}
	for i, c := range out {
		out[i].Question = SeenThrough(c.Say)
	}
	return out
}
