package domain

import (
	"strings"
	"time"
)

// Group is a Feishu group that one of the owner's bots is in. Bot tells the bot
// and is empty for the main one.
type Group struct {
	Bot       string
	ChatID    string
	ProfileID string
	Name      string
	AddedBy   string // as that bot numbers accounts
	JoinedAt  time.Time
	GreetedAt time.Time
	ClosedAt  time.Time // by the owner, who may open it again
	Unasked   bool      // the owner lets it answer there without a mention, see hearUnasked
	LeftAt    time.Time
}

// AskState is how far a question from a group has come.
type AskState string

const (
	AskWaiting   AskState = "waiting"
	AskWorking   AskState = "working"
	AskAnswered  AskState = "answered"
	AskUnsure    AskState = "unsure"    // the draft waits for the owner, the group only knows that it is his turn
	AskFailed    AskState = "failed"    // why is for the owner, too
	AskTooMany   AskState = "too_many"  // of them came in this hour
	AskWithdrawn AskState = "withdrawn" // by whoever asked
	AskStopped   AskState = "stopped"   // the bot is out of the group, or was silenced there
	AskSettled   AskState = "settled"   // the owner wants no answer
	AskHeard     AskState = "heard"     // said to nobody in particular, others may answer it first
	AskPassed    AskState = "passed"    // it was none, or not for the bot, or somebody else saw to it
)

// GroupAsk is one question from a group. Topic is the message or the Feishu
// topic it all began with, and has one conversation of Alex to itself.
type GroupAsk struct {
	Shared    string // only a platform message in a verified tenant
	Voice     string // immutable bot connection at admission
	ID        string
	Key       string // the message as its bot knows it; asked only once
	Bot       string
	ChatID    string
	Topic     string
	MessageID string // what the answer goes under
	InTopic   bool   // of a group that has topics
	QuotedID  string
	Asker     string
	Question  string
	Unasked   bool // nobody mentioned the bot

	ThreadID  ThreadID
	SessionID SessionID // who works on it, or worked on it last
	Try       int

	State  AskState
	Why    string // for the owner alone, and so is what follows
	Draft  string
	Found  []AskFinding
	Posted string // the number of what stands in the group
	Mark   string // the emoji under the question
	Tokens int64

	CreatedAt time.Time
	StartedAt time.Time
	EndedAt   time.Time
}

// AskFinding is what kept a draft out of the group.
type AskFinding struct {
	Kind string `json:"kind"`
	Text string `json:"text"`
}

const (
	externalPrefix = "ext:"
	privatePrefix  = "ext:dm:"
)

// PrivateTrustDomain is for a private chat in which the bot cannot tell that it
// has the owner in front of it.
func PrivateTrustDomain(chat string) string { return privatePrefix + chat }

// InGroup tells whether a conversation belongs to a group. Whatever is not known
// to be private is taken for one.
func InGroup(externalChatID string) bool {
	return strings.HasPrefix(externalChatID, externalPrefix) && !strings.HasPrefix(externalChatID, privatePrefix)
}
