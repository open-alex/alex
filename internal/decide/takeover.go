package decide

import (
	"context"
	"slices"

	"github.com/open-alex/alex/internal/say"
)

// SureToTake is how sure every step has to be before an assistant answers a
// question in a group that nobody asked it. Below it, it keeps quiet. This is a
// first guess: how often it is right has not been examined.
const SureToTake = 0.80

// maxLooks bounds how many messages of one lot are gone into.
const maxLooks = 3

// Line is one message in a group.
type Line struct {
	ID   string `json:"id"`
	Ago  int    `json:"minutes_ago"`
	From string `json:"from"`
	Text string `json:"text"`
	Old  bool   `json:"-"` // judged before, or already in hand: read along, but not picked
}

// GroupTalk is what an assistant sees of a group it was not addressed in.
type GroupTalk struct {
	Group  string
	About  string // how the group describes itself
	Lines  []Line // the latest, the oldest first
	Name   string // of the assistant
	Job    string // what its profile says it answers, and what it leaves to others
	InHand []string
}

type talkState struct {
	Group     string   `json:"group"`
	About     string   `json:"about"`
	Lines     []Line   `json:"messages"`
	Question  *asked   `json:"question,omitempty"`
	Assistant *forWhom `json:"assistant,omitempty"`
	InHand    []string `json:"in_hand,omitempty"`
	Newest    *asked   `json:"newest,omitempty"`
}

type asked struct {
	ID   string `json:"id"`
	From string `json:"from"`
	Text string `json:"text"`
}

type forWhom struct {
	Name string `json:"name"`
	Job  string `json:"job"`
}

// Pick finds the first message that asks for help, that nobody has taken up and
// that is for this assistant. It is empty if there is none or if it is not sure.
// How long to wait before answering is up to whoever calls it; Open tells
// whether it still is worth answering then.
func (t GroupTalk) Pick(ctx context.Context, ask AskAll) (string, error) {
	t.Lines = slices.Clone(t.Lines)
	for range maxLooks {
		q := t.which()
		if len(q.Options) == 2 {
			return "", nil
		}
		a, err := ask(ctx, []Question{q})
		if err != nil {
			return "", err
		}
		// Two open questions share the odds, and either will do.
		found := a.Also[q.Name]
		sure := 1 - found.oddsOf(none) - found.oddsOf(unsure)
		if len(found.Odds) == 0 {
			sure = found.Sure
		}
		if found.Choice == none || found.Choice == unsure || sure < SureToTake {
			return "", nil
		}
		rest := t.mine(found.Choice)
		if a, err = ask(ctx, rest); err != nil {
			return "", err
		}
		if !slices.ContainsFunc(rest, func(q Question) bool { return !a.Also[q.Name].surely(q.Options[0].ID) }) {
			return found.Choice, nil
		}
		t.Lines[t.at(found.Choice)].Old = true
	}
	return "", nil
}

// Open tells whether a question still waits for somebody. It is asked when the
// waiting is over, and again before the answer is posted.
func (t GroupTalk) Open(ctx context.Context, id string, ask AskAll) (bool, error) {
	if t.at(id) < 0 {
		return false, say.Errorf("这条消息不在材料里")
	}
	q := t.taken(id)
	a, err := ask(ctx, []Question{q})
	return err == nil && a.Also[q.Name].surely(no), err
}

// What a colleague means who speaks up while the assistant is looking into a
// question.
const (
	TakesItOver = "takes_over"
	AddsToIt    = "adds"
	Unsure      = unsure // finish, and ask Open before posting
)

// Joined asks what the newest message means for a question in hand.
func (t GroupTalk) Joined(ctx context.Context, id, newest string, ask AskAll) (string, error) {
	if t.at(id) < 0 || t.at(newest) < 0 {
		return Unsure, say.Errorf("这条消息不在材料里")
	}
	state := t.state(id)
	state.Newest = t.quote(newest)
	q := Question{Name: "joined", State: state,
		Ask: "assistant said that it is looking into question. What does newest mean for that?",
		Options: []Option{
			{TakesItOver, "its writer takes over or has the answer: says what to do, that they will look or are looking, or that assistant can stop; or the problem is solved"},
			{AddsToIt, "it helps to find the cause, such as when it happened, what the page shows or that others have it too, but nobody takes over"},
			{"apart", "it has nothing to do with question"},
			{unsure, "cannot tell"},
		}}
	a, err := ask(ctx, []Question{q})
	if err != nil || !a.Also[q.Name].surely(a.Also[q.Name].Choice) {
		return Unsure, err
	}
	return a.Also[q.Name].Choice, nil
}

func (a Answer) surely(choice string) bool { return a.Choice == choice && a.Sure >= SureToTake }

func (t GroupTalk) at(id string) int {
	return slices.IndexFunc(t.Lines, func(l Line) bool { return l.ID == id })
}

func (t GroupTalk) quote(id string) *asked {
	l := t.Lines[t.at(id)]
	return &asked{l.ID, l.From, l.Text}
}

func (t GroupTalk) state(id string) talkState {
	s := talkState{Group: t.Group, About: t.About, Lines: t.Lines, InHand: t.InHand}
	if id != "" {
		s.Question, s.Assistant = t.quote(id), &forWhom{t.Name, t.Job}
	}
	return s
}

// The wording below was found with takeover_cases.json. TestLiveTakeover shows
// what a change does to those; whether it is good takes talks that whoever
// changed it has not seen.

func (t GroupTalk) which() Question {
	known := ""
	if len(t.InHand) > 0 {
		known = "problems that are in in_hand already, "
	}
	q := Question{Name: "which", State: t.state(""),
		Ask: "These are the latest messages in a group of colleagues. Which one first brings up a problem that its writer still needs help with and that nobody has taken up?"}
	for _, l := range t.Lines {
		if !l.Old {
			q.Options = append(q.Options, Option{l.ID, l.From + ": " + l.Text})
		}
	}
	q.Options = append(q.Options,
		Option{none, "none: only " + known + "small talk, announcements, things already settled, or something somebody is already taking care of"},
		Option{unsure, "cannot tell"})
	return q
}

func (t GroupTalk) taken(id string) Question {
	return Question{Name: "taken", State: t.state(id),
		Ask: "Has somebody taken care of question by now? Look at the messages after it.",
		Options: []Option{
			{no, "no: nobody reacted, or others only say that they have the same problem, joke, complain, sympathize, calm down whoever is affected, cannot help, do something else meanwhile, or talk about another matter"},
			{yes, "yes: somebody explains what to do, says that they are finding out or will look, asks back to find the cause, moves it to a private chat or calls in someone who can help, or the writer says that it is solved or no longer matters"},
			{unsure, "cannot tell"},
		}}
}

// mine asks whether a message is for this assistant. The first option of each
// has to be the answer.
func (t GroupTalk) mine(id string) []Question {
	state := t.state(id)
	all := []Question{
		{Name: "aimed", State: state, Ask: "Whom does question address?", Options: []Option{
			{"anyone", "whoever in the group can help"},
			{"one_person", "one particular colleague, named in it or meant by it, whose own answer is wanted"},
			{"nobody", "nobody: it is a remark, a joke, small talk or an announcement and expects no help"},
			{unsure, "cannot tell"},
		}},
		t.taken(id),
		{Name: "mine", State: state, Ask: "Is question something assistant is there for, going by assistant.job?", Options: []Option{
			{yes, "yes: it is one of the things the job names, or trouble with the very same thing"},
			{no, "no: it is about something the job does not touch, or something the job leaves to others"},
			{unsure, "cannot tell"},
		}},
	}
	if len(t.InHand) > 0 {
		all = append(all, Question{Name: "same", State: state, Ask: "Is question the same problem as one of in_hand, which assistant is already working on?", Options: []Option{
			{no, "no: a different problem"},
			{yes, "yes: the same problem, perhaps from someone else"},
			{unsure, "cannot tell"},
		}})
	}
	return all
}
