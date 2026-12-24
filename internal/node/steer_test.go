package node

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

// slowEar is an executor that takes its time to say whether it heard.
type slowEar struct {
	protocol.HarnessAdapter
	asked  chan string
	answer chan error
}

func (e slowEar) Steer(_ context.Context, _ domain.SessionID, words string) error {
	e.asked <- words
	return <-e.answer
}

func listening(t *testing.T) (*stopHub, slowEar) {
	t.Helper()
	d, hub := connectStandIn(t, t.Context(), `echo '{"type":"system","subtype":"init","session_id":"native"}'; sleep 60`)
	d.mu.Lock()
	ear := slowEar{d.cfg.Adapters[domain.HarnessCC], make(chan string, 4), make(chan error)}
	d.cfg.Adapters[domain.HarnessCC] = ear
	d.mu.Unlock()
	hub.say("cmd_running")
	hub.event(protocol.EventSessionStarted)
	return hub, ear
}

// An executor answers through the same program that has to take a stop. While
// it thinks, everything else has to go on.
func TestDeviceStillStopsWhileWordsWaitForAnAnswer(t *testing.T) {
	t.Parallel()
	hub, ear := listening(t)
	words := hub.send(protocol.MethodSteerTurn, protocol.SteerTurnParams{CommandID: "cmd_words", SessionID: "ses", Prompt: "再加一个日期"})
	<-ear.asked
	begun := time.Now()
	if msg := hub.reply(hub.stop("ses")); msg.Error != nil || time.Since(begun) > 3*time.Second {
		t.Fatalf("stop came back after %s with %+v", time.Since(begun), msg.Error)
	}
	ear.answer <- errors.New("no active turn to steer")
	if msg := hub.reply(words); msg.Error == nil || msg.Error.Message != "no active turn to steer" {
		t.Fatalf("the refusal became %+v", msg)
	}
}

// The Hub asks again when no answer came. The words must not be said twice, and
// the second question must not be answered before the first one is.
func TestDeviceSaysTheSameWordsOnlyOnce(t *testing.T) {
	t.Parallel()
	hub, ear := listening(t)
	ask := func() string {
		return hub.send(protocol.MethodSteerTurn, protocol.SteerTurnParams{CommandID: "cmd_words", SessionID: "ses", Prompt: "再加一个日期"})
	}
	first, again := ask(), ask()
	<-ear.asked
	select {
	case msg := <-hub.in:
		raw, _ := json.Marshal(msg)
		t.Fatalf("answered before anybody knew: %s", raw)
	case <-time.After(300 * time.Millisecond):
	}
	ear.answer <- nil
	replies := map[string]protocol.WireMessage{}
	for len(replies) < 2 {
		msg := hub.wait("both answers", func(m protocol.WireMessage) bool { return m.ID == first || m.ID == again })
		replies[msg.ID] = msg
	}
	if replies[first].Error != nil || replies[again].Error != nil || len(ear.asked) != 0 {
		t.Fatalf("got %+v, and the words were said %d more times", replies, len(ear.asked))
	}
}

// deaf is an executor that hangs: it takes no answer to what it asked.
type deaf struct {
	protocol.HarnessAdapter
	hung chan struct{}
}

func (e deaf) ResolveApproval(context.Context, domain.SessionID, domain.ApprovalID, bool) error {
	<-e.hung
	return errors.New("gone")
}

func TestAStopPassesAnApprovalThatNobodyTakes(t *testing.T) {
	t.Parallel()
	d, hub := connectStandIn(t, t.Context(), `echo '{"type":"system","subtype":"init","session_id":"native"}'; sleep 60`)
	d.mu.Lock()
	ear := deaf{d.cfg.Adapters[domain.HarnessCC], make(chan struct{})}
	d.cfg.Adapters[domain.HarnessCC] = ear
	d.mu.Unlock()
	hub.say("cmd_running")
	hub.event(protocol.EventSessionStarted)
	answer := hub.send(protocol.MethodResolveApproval, protocol.ResolveApprovalParams{ApprovalID: "apr", SessionID: "ses", Approved: true})
	if msg := hub.reply(hub.stop("ses")); msg.Error != nil {
		t.Fatal(msg.Error)
	}
	close(ear.hung)
	if msg := hub.reply(answer); msg.Error == nil || msg.Error.Message != "gone" {
		t.Fatalf("the answer that was not taken became %+v", msg)
	}
}
