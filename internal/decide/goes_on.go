package decide

const (
	Finish  = "finish"
	goesOn  = "goes_on"
	notSaid = "not_said"

	// LikelyOn is how likely it has to be that he has had something unfinished gone on with
	// for it to be taken for done. If it is not, he is asked and presses a button.
	LikelyOn = 0.7
)

// GoesOn asks whether the owner has had work finished that broke off halfway, going by what
// he has said since. The turn after that ended well, but that says only that it did what it
// was asked. The wording goes with goes_on_cases.json: change one only together with the
// other.
func GoesOn(unfinished []string, since []Told) Question {
	return Question{Name: Finish,
		State: struct {
			Unfinished []string `json:"unfinished_requests"`
			Said       []Told   `json:"messages_in_order"`
		}{unfinished, onlyForShort(since)},
		Ask: "The assistant broke off halfway through unfinished_requests, because of an error or a limit and not because the user wanted that. After that it did what the user asked for in messages_in_order. Does any of these messages have it go on with unfinished_requests, or do that work over, so that nothing of it is left half done? " +
			"Go by the user's own words. assistant_had_said only tells what a short answer refers to.",
		Options: []Option{
			{goesOn, "yes: in some message the user tells the assistant to go on, continue, resume, retry, pick up where it stopped or finish the rest, in any words and however short, or asks for the same work again, also if they want it done another way, correct it or ask for more in the same message"},
			{notSaid, "no: the messages only ask for other work, for one more thing on top, for a detail to be different, or for an answer, and none says that the work that broke off is to be finished. The same holds when the user drops that work or puts it off, and when it is not clear"},
		}}
}

// OnWithIt tells whether he has, after an answer.
func OnWithIt(a Answer) bool { return likely(a, goesOn) >= LikelyOn }

// NotOnWithIt tells whether he surely has not. In between nobody can say.
func NotOnWithIt(a Answer) bool { return likely(a, goesOn) <= 1-LikelyOn }
