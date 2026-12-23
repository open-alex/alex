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
	Overall = "overall"
	Unclear = "unclear" // something is to stop, but not what
	Which   = "which"   // it is about one conversation, but not which
)

// Just is what the owner said last, within the hour. "No, I meant the other
// one" can only be understood by who knows it.
type Just struct {
	In   string `json:"in"`   // the conversation, or Overall after a look at the progress
	User string `json:"user"` // what the owner asked then; for a conversation its LastUser counts
}

// Route asks what to do with a sentence that does not say itself which
// conversation it belongs to. The wording is measured with cases.json: change
// one only together with the other.
func Route(talks []Talk, just Just, message string) Question {
	return route(talks, just, "", message)
}

type heard struct {
	Talks   []Talk `json:"conversations"`
	Open    string `json:"open_conversation"`
	Before  any    `json:"just_before"`
	Message string `json:"new_message"`
}

type before struct {
	User      string `json:"user"`
	Assistant string `json:"assistant"`
	In        string `json:"conversation"`
}

func route(talks []Talk, just Just, open, message string) Question {
	said := heard{talks, cmp.Or(open, "none (home page)"), "nothing in the last hour", message}
	if just.In == Overall {
		said.Before = before{just.User, "(showed its overall progress: what runs, what waits for the user, what ended lately)", "none"}
	}
	var stops, says []Option
	for _, t := range talks {
		if t.Running {
			stops = append(stops, Option{Stop + "_" + t.ID, fmt.Sprintf("user wants the assistant to stop working on the running task %s: %s", t.ID, t.Title)})
		}
		about := fmt.Sprintf("question, answer, correction or added requirement for %s: %s", t.ID, t.Title)
		switch {
		case t.ID == just.In:
			said.Before = before{t.LastUser, t.LastAssistant, t.ID}
			turn := "a correction or a change of mind"
			if t.Running {
				turn = "or a correction" // to drop what runs is to stop it
			}
			about += " (the user was talking here just now: also a reaction, a follow-up, a go-on, " + turn + " that only makes sense after just_before)"
		case just.In == Overall && len(says) == 0:
			about += " (the conversation the user was in before looking at the overall progress: also to go on with it)"
		}
		says = append(says, Option{Say + "_" + t.ID, about})
	}
	if len(stops) == 1 {
		stops[0].Means += ". Nothing else runs, so an order to stop, pause or drop it that names nothing means this one. Not when the user asks whether or why it stopped"
	} else if len(stops) > 1 {
		stops = append(stops,
			Option{StopAll, "user wants every running task stopped"},
			Option{Unclear, "user wants something stopped but it is unclear which running task"})
	}
	if len(talks) > 1 {
		says = append(says, Option{Which, "user asks about one piece of work (is it finished, why was it done so, where is it stuck, what comes next) or wants it taken further but does not say which one, and several listed conversations could be meant"})
	}
	options := slices.Concat(stops, says, []Option{
		{Overall, "user asks what the assistant itself is working on, how all of its work is going or what it got done lately, and names no repository, project, person or topic. Not when the user wants work to go on"},
		{Chat, "small talk, a question about the assistant itself, or a quick general question that has nothing to do with the user's work"},
		{New, "a separate request unrelated to the listed conversations, including asking what is going on in some repository, project or service, asking to stop some other service, program or schedule, or asking the assistant to take over and push forward everything unfinished"},
	})
	return Question{
		Ask:     "What should be done with new_message?",
		Options: options,
		State:   said,
	}
}

// none is offered when only stopping is asked about, so that a sentence that
// means something else has somewhere to go.
const none = "none"

// Ask puts a question to a model. It may ask twice: that something is to stop
// can be certain while what is not, because the odds were split between two
// conversations of the same name, or between the running work and some other
// program. Then only the running work is shown and on offer. What is still
// unsure after that is asked of the owner, as before.
func Ask(ctx context.Context, q Question, put func(context.Context, Question) (Answer, error)) (Answer, error) {
	a, err := put(ctx, q)
	if err != nil || Settled(a, false) {
		return a, err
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
	if verb, _ := Target(a.Choice); !ok || sum < SureToStop || verb != Stop && verb != StopAll && verb != Unclear {
		return a, nil
	}
	said.Talks = slices.DeleteFunc(slices.Clone(said.Talks), func(t Talk) bool { return !t.Running })
	again.State = said
	again.Options = append(again.Options, Option{none, "what the user wants stopped is none of the running tasks, or the user wants nothing stopped"})
	b, err := put(ctx, again)
	a.Input, a.Cached, a.Output = a.Input+b.Input, a.Cached+b.Cached, a.Output+b.Output
	if err == nil && b.Choice != none && Settled(b, false) {
		a.Choice, a.Sure, a.Odds = b.Choice, b.Sure, b.Odds
	}
	return a, nil
}

func (a Answer) oddsOf(choice string) float64 {
	if len(a.Odds) == 0 && a.Choice == choice {
		return a.Sure
	}
	return a.Odds[choice]
}

// Target splits a routing choice into what to do and with which conversation.
// The conversation is empty for the choices that name none.
func Target(choice string) (verb, talk string) {
	switch choice {
	case New, Chat, StopAll, Overall, Unclear, Which:
		return choice, ""
	}
	verb, talk, _ = strings.Cut(choice, "_")
	return verb, talk
}
