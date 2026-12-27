package decide

import "slices"

const (
	Kept     = "kept"
	wait     = "wait"
	goesAway = "commit"

	// LikelyKept is how likely it has to be that he wants to see a change first for it
	// to stay uncommitted. It is low on purpose: kept back by mistake, it takes him one
	// press of a button. Committed by mistake, it cannot be taken back.
	LikelyKept = 0.3
	// SurelyKept is how likely it has to be to tell him that he has said so. Below that he
	// hears that it is not clear, for he may never have said anything of the kind.
	SurelyKept = 0.9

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

// shortAnswer is how long a sentence may be that cannot be understood without what came
// before it: ten characters, or half a dozen words.
const shortAnswer = 30 // bytes

// onlyForShort leaves out what he had been told where his own words speak for themselves.
// An assistant ends most of its work by saying that nothing is committed yet, and that is
// easily taken for his wish.
func onlyForShort(said []Told) []Told {
	said = slices.Clone(said)
	for i := range said {
		if len(said[i].Text) > shortAnswer {
			said[i].Before = ""
		}
	}
	return said
}

// KeepBack asks whether the owner, who had something changed, wants to see it before it
// is committed, going by all that he has said since. The wording is measured with
// kept_cases.json: change one only together with the other.
func KeepBack(files []string, said []Told) Question {
	q := Question{Name: Kept,
		State: struct {
			Files []string `json:"changed_files,omitempty"`
			Said  []Told   `json:"messages_in_order"`
		}{files, onlyForShort(said)},
		Ask: "The assistant did what the user asked for in messages_in_order. The changed files are ready to be committed to git, which is done now unless the user wants it to wait. Did the user say to hold this commit back, and not let it go since? " +
			"Go by the user's own words. assistant_had_said only tells what a short answer refers to: that the assistant has not committed, or that a check is still to come, is what it says after every change, and nobody asked it to.",
		Options: []Option{
			{wait, "yes: in the user's own words, in some message the user tells the assistant not to commit or check in yet, to leave the change as it is, local or in the working tree for now, to stop once it is done, or says that they, or somebody else, want to look at it, try it or think about it first, or that they are about to try, run, read or compare it themselves and the rest comes after that, for example: let me check the numbers, if they add up you can wrap it up, and in no later message do they say that it is fine or may be committed. Asking for one more change does not let it go"},
			{goesAway, "no: the user says nothing of the kind, or has let it go in a later message. It does not count when only the assistant said that nothing is committed yet, when submitting, committing, waiting or reviewing is what the software, its users, a text or a document is about, or when something else is put off, such as tests or documentation"},
		}}
	// A separate reading focuses on conditions that apply to the handoff
	// itself. A later question or a choice of output format is not consent.
	q.Also = []Question{{
		Name: "user_review", State: q.State,
		Ask: "用户是否在任何时候表示暂不提交或自己先试，之后没有明确答应收尾？‘我试过没问题再喊你’表示没有同意。用户仅追问另一个问题，并不改变前面对本次提交的限制。只听用户的话。",
		Options: []Option{
			{wait, "要等。用户禁止提交、让先放着，或者说自己要先看、试用、实测、比较、征求意见，等他确认没问题、看过效果或再发话后才继续。即使后来他又问了别的问题，也不能自动解除。要求交付文件但同时限制提交也要等。"},
			{goesAway, "不必等。用户没有要求暂停本次收尾，或后续有关这次改动的明确答复已解除限制。只谈文案、表单提交、限制远端推送或部署不限制本地提交。"},
		},
	}}
	return q
}

// Keeps tells whether a change stays uncommitted after an answer, and whether it is sure
// that he has said so.
func Keeps(a Answer) (keeps, sure bool) {
	p := likely(a, wait)
	if review, ok := a.Also["user_review"]; ok {
		p = max(p, likely(review, wait))
	}
	return p >= LikelyKept, p >= SurelyKept
}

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
