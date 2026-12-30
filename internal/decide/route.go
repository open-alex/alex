package decide

import (
	"cmp"
	"context"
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
	Chat    = "chat" // small talk, which needs no conversation of its own
	StopAll = "stop_all"
	Overall = "overall" // how everything stands at this moment
	Recap   = "recap"   // what was done over some time
	Unclear = "unclear" // something is to stop, but not what
	Which   = "which"   // it is about one conversation, but not which
)

// Just is what the owner said last, within the hour. "No, I meant the other
// one" can only be understood by who knows it.
type Just struct {
	In        string `json:"in"`        // the conversation, Overall after a look at the progress, or Which while Alex waits to hear which one was meant
	User      string `json:"user"`      // if empty, as in the conversation
	Assistant string `json:"assistant"` // likewise. It may be longer there: "the second one" is about its middle, "yes" about its end
	Stopped   bool   `json:"stopped"`   // it was the order that stopped In, which settles In. What follows is likely about what is left

	Offered []string `json:"offered"` // with Which: the conversations Alex named
}

// Route asks what to do with a sentence that does not say itself which
// conversation it belongs to. The wording is measured with cases.json: change
// one only together with the other.
func Route(talks []Talk, just Just, message string) Question {
	return route(talks, just, "", message)
}

// DeskRoute keeps the stop checks but needs no second opinion about
// progress. Both a question and a request for work go to the desk.
func DeskRoute(talks []Talk, just Just, message string) Question {
	q := Route(talks, just, message)
	state := q.State.(heard)
	state.desk = true
	q.State = state
	return q
}

type heard struct {
	Talks   []Talk `json:"conversations"`
	Open    string `json:"open_conversation"`
	Before  any    `json:"just_before"`
	Message string `json:"new_message"`
	stopped bool   // see Just
	desk    bool   // the desk itself answers progress questions
}

type before struct {
	User      string `json:"user"`
	Assistant string `json:"assistant"`
	In        string `json:"conversation"`
}

func route(talks []Talk, just Just, open, message string) Question {
	said := heard{talks, cmp.Or(open, "none (home page)"), "nothing in the last hour", message, just.Stopped, false}
	switch just.In {
	case Overall:
		said.Before = before{just.User, "(showed its overall progress: what runs, what waits for the user, what ended lately)", "none"}
	case Which:
		var offered strings.Builder
		for i, id := range just.Offered {
			fmt.Fprintf(&offered, "%d. %s, ", i+1, id)
		}
		said.Before = before{just.User, "(could not tell which conversation this was about and asked: " + offered.String() + "or something else? No answer yet)", "none"}
	}
	var stops, says []Option
	for _, t := range talks {
		if t.Running {
			stops = append(stops, Option{Stop + "_" + t.ID, fmt.Sprintf("user wants the assistant to stop working on the running task %s: %s", t.ID, t.Title)})
		}
		about := fmt.Sprintf("question, answer, correction or added requirement for %s: %s", t.ID, t.Title)
		switch {
		case t.ID == just.In && just.Stopped:
			said.Before = before{cmp.Or(just.User, t.LastUser), "(stopped " + t.ID + " as the user ordered)", t.ID}
			about += " (just stopped on the user's order, which settles it: only for words that name it, ask about it, confirm that it alone was to stop, or want it resumed"
			if !slices.ContainsFunc(talks, func(t Talk) bool { return t.Running }) {
				about += ". Nothing runs now, so an order to go on that names nothing means this one"
			}
			about += ")"
		case t.ID == just.In:
			said.Before = before{cmp.Or(just.User, t.LastUser), cmp.Or(just.Assistant, t.LastAssistant), t.ID}
			turn := "a correction or a change of mind"
			if t.Running {
				turn = "or a correction" // to drop what runs is to stop it
			}
			about += " (the user was talking here just now: also a reaction, a follow-up, a go-on, " + turn + " that only makes sense after just_before)"
		case just.In == Overall && len(says) == 0:
			about += " (the conversation the user was in before looking at the overall progress: also to go on with it)"
		case just.In == Which && slices.Contains(just.Offered, t.ID):
			about += fmt.Sprintf(" (number %d of those offered in just_before: also to pick it there)", slices.Index(just.Offered, t.ID)+1)
		}
		says = append(says, Option{Say + "_" + t.ID, about})
	}
	if len(stops) == 1 {
		stops[0].Means += ". Nothing else runs, so an order to stop, pause or drop it that names nothing means this one. Not when the user asks whether or why it stopped"
		if just.Stopped {
			stops[0].Means += ". As " + just.In + " is stopped already, to drop another one too means this one. Not when the user says that only " + just.In + " was to stop"
		}
	} else if len(stops) > 1 {
		stops = append(stops,
			Option{StopAll, "user wants every running task stopped"},
			Option{Unclear, "user wants something stopped but it is unclear which running task"})
	}
	if len(talks) > 1 {
		several := "several listed conversations could be meant"
		if just.Stopped {
			several += ". Not for a mere go-on: that is about the one just stopped"
		}
		says = append(says, Option{Which, "user asks about one piece of work (is it finished, why was it done so, where is it stuck, what comes next) or wants it taken further but does not say which one, and " + several})
	}
	also := []Question{Itself(message)}
	if len(stops) > 0 {
		also = append(also, isOrder(talks, just, said))
	}
	small := "small talk, or a general question about the assistant or unrelated to current work and just_before"
	stands := "a current list of tasks across conversations: running, blocked or waiting for the user, or what the assistant is busy with. Not UI feedback, continuation or a specific task or project"
	switch just.In {
	case Overall:
		small += "; or merely that the user has seen the overall progress"
		stands += " (just shown in just_before: also to see it again or ask what has changed since)"
	case Which:
		small += "; or that what the user meant is none of those offered in just_before"
	}
	options := slices.Concat(stops, says, []Option{
		{Overall, stands},
		{Recap, "user asks to look back: what was done, finished or not finished over some time (today, yesterday, the last days, this week, lately), or what came of something older than all listed conversations, and names no repository, project, person or topic"},
		{Chat, small},
		{New, "a separate request unrelated to the listed conversations, asking what is going on in some repository, project or service, asking to stop some other service, program or schedule, or asking the assistant to take over and push forward everything unfinished. Includes what the user likes, dislikes or wants different in a product or its interface; the user asking what they can or should do, how to plan or prioritize their day, and requests to check their calendar or messages."},
	})
	return Question{
		Ask:     "What should be done with new_message?",
		Options: options,
		State:   said,
		Also:    also,
	}
}

// ReviewOverall limits a second question to borderline decisions which would
// otherwise return a progress card. Settled can also combine overall + recap.
func ReviewOverall(a Answer) bool {
	return a.Choice == Overall && a.Sure < SureEnough && Settled(a, false)
}

// What a sentence that sounds like a look at the progress can come to.
const (
	look   = "look"
	change = "change"
	act    = "act"
)

// LookOrChange asks whether a sentence wants to be shown how the tasks stand, or
// wants the product that shows them to be different. "Put a count there, so that
// I know how many run" names all that a progress card has, and both Route and
// ReplyKind take it for one with a certainty of 0.99. The wording is measured with
// the sentences under "look_or_change" in cases.json: change one only together
// with the other.
func LookOrChange(message string) Question {
	return Question{
		Name: "look_or_change",
		Ask:  "Is new_message a question about the tasks, or feedback on the product that shows them?",
		State: struct {
			Message string `json:"new_message"`
		}{message},
		Options: []Option{
			{look, "a question: the user asks to be told or shown now how the tasks stand, how many run or wait, or to refresh that"},
			{change, "feedback or a feature request: what some part of the product (page, sidebar, group, list, card, title, icon, notification) should show, contain or look like, or what is wrong with it. Also when the reason given is to know how many tasks run or wait"},
		},
	}
}

// LookOrAct asks whether a sentence wants to be told how the tasks stand, or wants
// something done about them. "Several releases are failing, coordinate them" fits
// neither option of LookOrChange, which then leans to look. It is a question of its
// own: as a third option there it drew a wish for the product to look. The wording
// is measured with the sentences under "look_or_act" and "look_or_change" in
// cases.json: change one only together with the others.
func LookOrAct(message string) Question {
	return Question{
		Name: "look_or_act",
		Ask:  "Does new_message only ask to be told how the tasks stand, or does it order something to be done about them?",
		State: struct {
			Message string `json:"new_message"`
		}{message},
		Options: []Option{
			{look, "only to be told or shown: how the tasks stand, how many run or wait, which are stuck, or to refresh that"},
			{act, "an order to work on the tasks: handle, fix, coordinate, push forward or rearrange them, or find out why they fail, even if the message first says how they stand"},
		},
	}
}

// ReplyKind separates the requested answer from the routing inventory. Device
// names, conversation titles and other questions are deliberately absent.
func ReplyKind(message string) Question {
	return Question{
		Ask: "What kind of answer does the user explicitly request in new_message?",
		State: struct {
			Message string `json:"new_message"`
		}{message},
		Options: []Option{
			{"assessment", "an opinion, judgement or critique of the assistant or a product, such as its strengths and shortcomings"},
			{Overall, "a current inventory of the assistant's tasks across conversations, including work in progress and items waiting for the user"},
			{Recap, "a retrospective of what the assistant did or delivered over a period of time"},
			{none, "a different request, a request to take action, or insufficient information to tell"},
		},
	}
}

// A review can narrow the reply type, never choose a task, tool or device.
func ReviewedReply(a Answer) string {
	if a.Sure >= SureEnough && a.Sure <= 1 {
		switch a.Choice {
		case "assessment":
			return Chat
		case Overall, Recap:
			return a.Choice
		}
	}
	return ""
}

// none is offered when only stopping is asked about, so that a sentence that
// means something else has somewhere to go.
const none = "none"

// order is asked beside the choice while something runs: whether the sentence
// is an order to stop, whatever that is about. An earlier conversation that
// itself began with "stop" would otherwise draw the next "stop" to itself.
const (
	order    = "order"
	orderAsk = "Is new_message an order to stop the work under way?"
)

var orderOptions = []Option{
	{Stop, "the user wants the assistant to stop, pause or drop the work it is doing now, and nothing else"},
	{none, "anything else: a question, also about whether or why it stopped; an addition, a correction or a limit to the work; an order to stop some other service, program or schedule; stopping only a part of the work; or something else to do instead"},
}

// isOrder also shows what was said last. "Drop it" right after something else
// was finished or failed is about that, and leaves alone what runs.
func isOrder(talks []Talk, just Just, said heard) Question {
	work := slices.DeleteFunc(slices.Clone(talks), func(t Talk) bool { return !t.Running })
	q := Question{Name: order, Ask: orderAsk, Options: orderOptions, State: struct {
		Work    []Talk `json:"work_under_way"`
		Before  any    `json:"just_before"`
		Message string `json:"new_message"`
	}{work, said.Before, said.Message}}
	if k := slices.IndexFunc(talks, func(t Talk) bool { return t.ID == just.In && !t.Running }); k >= 0 {
		q.Options = slices.Clone(q.Options)
		about := "the user turns down, drops or cancels what just_before is about, which is not under way any more: " + talks[k].Title
		if just.Stopped { // that is over, so another order to stop is about what is left
			about = "the user confirms or comments on the stop in just_before, or wants only that one stopped and the rest left alone"
		}
		q.Options[1].Means = about + "; or " + q.Options[1].Means
	}
	return q
}

// where is asked beside the choice, too: whether the sentence says itself where it
// is to go. It is shown alone. An earlier conversation that began with the same
// words would otherwise draw it to itself.
const (
	where = "where"
	apart = "apart"
	rest  = "rest"

	// SureOfWhere is high because the choice beside it has seen more. Taken wrongly
	// the sentence only starts afresh, which is shown and can be changed.
	SureOfWhere = 0.95
)

// Itself asks about one sentence. The wording is measured with the sentences under
// "itself" in cases.json: change one only together with the other.
func Itself(message string) Question {
	return Question{Name: where,
		State: struct {
			Message string `json:"new_message"`
		}{message},
		Ask: "Does new_message itself say where it is to go?",
		Options: []Option{
			{apart, "into a conversation of its own: the user says outright to open, start or use a new, another or a separate conversation, thread or topic for this"},
			{rest, "to all the unfinished work: the user wants everything that is left undone, no particular piece of it, carried on or finished by the assistant"},
			{none, "it does not say: a request that is merely new, more or something else to do for the work at hand, going on with one piece of work, asking what is unfinished, opening something else that is new, such as a branch, a file or a page, or work on a program that has conversations of its own"},
		}}
}

// SaysNew tells whether a sentence said for sure that it starts a conversation of
// its own, whatever the others are about. Handing over the unfinished work is only
// told apart from that here: "do the rest of it" sounds the same, and is mostly
// about the work at hand.
func SaysNew(a Answer) bool {
	return a.Also[where].Choice == apart && a.Also[where].Sure >= SureOfWhere
}

// Ask puts a question to a model. It may ask twice: that something is to stop
// can be certain while what is not, because the odds were split between two
// conversations of the same name, or between the running work and some other
// program. Then only the running work is shown and on offer. What is still
// unsure after that is asked of the owner, as before, and so is what two certain
// answers disagree on, and a stop that the question beside it takes for none.
//
// It also asks twice before a progress card, however sure the model is of that:
// see LookOrChange and LookOrAct. Without a sure answer to either the card stays.
func Ask(ctx context.Context, q Question, put func(context.Context, Question) (Answer, error)) (Answer, error) {
	a, err := put(ctx, q)
	verb, _ := Target(a.Choice)
	stopping := verb == Stop || verb == StopAll || verb == Unclear
	if err == nil && verb == Stop && noOrder(q, a) {
		if Settled(a, false) {
			a.Choice = Unclear
		}
		return a, nil // asking again would leave out what it may be about instead
	}
	if err != nil || stopping && Settled(a, false) {
		return a, err
	}
	if !stopping && SaysNew(a) {
		a.Choice, a.Sure = New, a.Also[where].Sure
		return a, nil
	}
	said, ok := q.State.(heard)
	again, sum := q, a.oddsOf(New) // which stands for stopping something else, too
	again.Also, again.Options = nil, nil
	for _, o := range q.Options {
		switch verb, _ := Target(o.ID); verb {
		case Stop, StopAll, Unclear:
			again.Options = append(again.Options, o)
			sum += a.oddsOf(o.ID)
		}
	}
	told := a.Also[order].Choice == Stop && a.Also[order].Sure >= SureToStop
	if !ok || said.stopped || len(again.Options) == 0 || !told && (sum < SureToStop || !stopping) {
		if ok && !said.desk && a.Choice == Overall && Settled(a, false) {
			for _, q := range []Question{LookOrChange(said.Message), LookOrAct(said.Message)} {
				b, err := put(ctx, q)
				a.Input, a.Cached, a.Output = a.Input+b.Input, a.Cached+b.Cached, a.Output+b.Output
				if err == nil && (b.Choice == change || b.Choice == act) && b.Sure >= SureEnough {
					a.Choice, a.Sure, a.Odds = New, b.Sure, nil
					break
				}
			}
		}
		return a, nil
	}
	said.Talks = slices.DeleteFunc(slices.Clone(said.Talks), func(t Talk) bool { return !t.Running })
	again.State = said
	again.Options = append(again.Options, Option{none, "what the user wants stopped is none of the running tasks, or the user wants nothing stopped"})
	b, err := put(ctx, again)
	a.Input, a.Cached, a.Output = a.Input+b.Input, a.Cached+b.Cached, a.Output+b.Output
	switch {
	case !stopping && a.Sure >= SureToStop && err == nil && b.Choice != none:
		a.Choice = Unclear
	case err == nil && b.Choice != none && Settled(b, false):
		a.Choice, a.Sure, a.Odds = b.Choice, b.Sure, b.Odds
	case !stopping && (err != nil || b.Choice != none):
		a.Choice = Unclear // no answer to an order to stop may come from an executor
	}
	return a, nil
}

func (a Answer) oddsOf(choice string) float64 {
	if len(a.Odds) == 0 && a.Choice == choice {
		return a.Sure
	}
	return a.Odds[choice]
}

// noOrder tells whether the question beside the choice found no order to stop.
// While a single task runs both ask the same, so a stop needs them to agree:
// "cancel" right after something else was finished is about that. With several,
// to stop one is to stop only a part, which is no order there. Right after a
// stop, "that one too" is not told well from a comment on it.
func noOrder(q Question, a Answer) bool {
	said, ok := q.State.(heard)
	if !ok || said.stopped || a.Also[order].Choice != none {
		return false
	}
	running := 0
	for _, t := range said.Talks {
		if t.Running {
			running++
		}
	}
	return running == 1
}

// Halt asks only whether a sentence is an order to stop. That is all there is
// to ask in a conversation that is at work: where it goes is certain there.
func Halt(message string, work ...Talk) Question {
	return Question{Ask: orderAsk, Options: orderOptions, State: struct {
		Work    []Talk `json:"work_under_way"`
		Message string `json:"new_message"`
	}{work, message}}
}

// Earlier asks whether a sentence that fits none of the latest conversations is
// about one further back. Those that share a word with it were looked up. Which
// of them it is about, if any, is for the model to say.
func Earlier(talks []Talk, message string) Question {
	q := Question{Name: "earlier", Ask: "Which earlier conversation does new_message go on with?", State: struct {
		Talks   []Talk `json:"earlier_conversations"`
		Message string `json:"new_message"`
	}{talks, message}}
	for _, t := range talks {
		q.Options = append(q.Options, Option{Say + "_" + t.ID, fmt.Sprintf("the user takes up %s again: asks about it, corrects it, adds to it or wants something done with its result: %s", t.ID, t.Title)})
	}
	q.Options = append(q.Options, Option{none, "none of them: a request of its own, small talk or a general question, even if it shares a word or a topic with one of them"})
	return q
}

// Target splits a routing choice into what to do and with which conversation.
// The conversation is empty for the choices that name none.
func Target(choice string) (verb, talk string) {
	switch choice {
	case New, Chat, StopAll, Overall, Recap, Unclear, Which:
		return choice, ""
	}
	verb, talk, _ = strings.Cut(choice, "_")
	return verb, talk
}
