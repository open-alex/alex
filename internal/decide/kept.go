package decide

const (
	Kept     = "kept"
	wait     = "wait"
	goesAway = "commit"

	// LikelyKept is how likely it has to be that he wants to see a change first for it
	// to stay uncommitted. It is low on purpose: kept back by mistake, it takes him one
	// press of a button. Committed by mistake, it cannot be taken back.
	LikelyKept = 0.3

	Let      = "let_go"
	approved = "approved"
	notYet   = "not_yet"

	// LikelyGone is how likely it has to be that he lets go what was kept back. If it is
	// not taken for that, he is told so and presses the button.
	LikelyGone = 0.7
)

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
func Keeps(a Answer) bool { return likely(a, wait) >= LikelyKept }

// likely is how likely one of two options is, by an answer.
func likely(a Answer, option string) float64 {
	if odds, told := a.Odds[option]; told {
		return odds
	}
	if a.Choice == option {
		return a.Sure
	}
	return 1 - a.Sure
}

// LetGo asks whether he has let the change go that is kept back, by what he has said
// since he was told so. Whoever asks KeepBack again takes a mere "no problem" for an
// answer to something else. This too is measured, with let_go_cases.json.
func LetGo(files []string, since []Told) Question {
	return Question{Name: Let,
		State: struct {
			Files []string `json:"changed_files,omitempty"`
			Now   string   `json:"state_of_the_change"`
			Said  []Told   `json:"messages_in_order"`
		}{files, "finished and checked, but not committed to git: the user wanted to see it first, and has been told that it waits for their word", since},
		Ask: "messages_in_order is what the user has said since they were told that the change waits for their word. Do they approve of it by now, so that it is committed?",
		Options: []Option{
			{approved, "yes: the user approves in any words, however short: that they have seen it, that it is fine, good, OK, all right or no problem, that it can stay like this, to go on or go ahead, or to commit it. It is approval as well when they say so and then ask for a different piece of work, but not when they say so and still want this one corrected"},
			{notYet, "no: the user has not approved, or takes it back in a later message: they ask or remark something, turn to something else without a word on whether this change is fine, report a mistake, want this change to be different first, even if they call it fine otherwise, are still looking, will look later, or say to wait or to leave it for now"},
		}}
}

// LetsGo tells whether a change that was kept back is committed after an answer, and
// whether it is sure that he has let it go or has not.
func LetsGo(a Answer) (goes, sure bool) {
	p := likely(a, approved)
	return p >= LikelyGone, p >= LikelyGone || p <= 1-LikelyGone
}
