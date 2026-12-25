package decide

import (
	_ "embed"
	"encoding/json"
)

const (
	Kept     = "kept"
	wait     = "wait"
	goesAway = "commit"

	// LikelyKept is how likely it has to be that he wants to see a change first for it
	// to stay uncommitted. It is low on purpose: kept back by mistake, it takes him one
	// press of a button. Committed by mistake, it cannot be taken back.
	LikelyKept = 0.3
)

//go:embed kept_cases.json
var keptJSON []byte

// Told is a sentence of the owner's and what he had been told before it.
type Told struct {
	Before string `json:"assistant_had_said,omitempty"`
	Text   string `json:"user"`
}

// KeepBack asks whether the owner, who had something changed, wants to see it before it
// is committed, going by all that he has said since. The wording is measured with
// kept_cases.json: change one only together with the other.
func KeepBack(files []string, said []Told) Question {
	return Question{Name: Kept,
		State: struct {
			Files []string `json:"changed_files,omitempty"`
			Said  []Told   `json:"messages_in_order"`
		}{files, said},
		Ask: "The assistant did what the user asked for in messages_in_order. The changed files are ready to be committed to git, which is done now unless the user wants it to wait. Did the user say to hold this commit back, and not let it go since?",
		Options: []Option{
			{wait, "yes: in some message the user tells the assistant not to commit or check in yet, to leave the change as it is, local or in the working tree for now, to stop once it is done, or says that they, or somebody else, want to look at it, try it or think about it first, and in no later message do they say that it is fine or may be committed. Asking for one more change does not let it go"},
			{goesAway, "no: the user says nothing of the kind, or has let it go in a later message. It does not count when submitting, committing, waiting or reviewing is what the software, its users, a text or a document is about, or when something else is put off, such as tests or documentation"},
		}}
}

// Keeps tells whether a change stays uncommitted after an answer.
func Keeps(a Answer) bool {
	if odds, told := a.Odds[wait]; told {
		return odds >= LikelyKept
	}
	if a.Choice == wait {
		return a.Sure >= LikelyKept
	}
	return 1-a.Sure >= LikelyKept
}

// KeptCase is what the owner said around a change, and whether that keeps it back.
type KeptCase struct {
	Files []string `json:"files"`
	Said  []Told   `json:"said"`
	Want  string   `json:"want"`
	// Last is for those that the wording was not made with. They were asked once.
	Last bool `json:"last"`
	Question
}

// KeptCases are the invented sentences the question of KeepBack is measured with.
func KeptCases() (cases []KeptCase) {
	if err := json.Unmarshal(keptJSON, &cases); err != nil {
		panic(err)
	}
	for i, c := range cases {
		cases[i].Question = KeepBack(c.Files, c.Said)
	}
	return cases
}
