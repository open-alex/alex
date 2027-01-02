package node

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

// scripted is an executor that says what a test wants it to.
type scripted struct{ events chan protocol.AdapterEvent }

func (*scripted) Kind() domain.HarnessKind { return domain.HarnessFake }
func (*scripted) StartOrResume(context.Context, protocol.AdapterStartRequest) error {
	return nil
}
func (*scripted) Steer(context.Context, domain.SessionID, string, ...protocol.StagedAttachment) error {
	return nil
}
func (*scripted) Interrupt(context.Context, domain.SessionID) error { return nil }
func (*scripted) ResolveApproval(context.Context, domain.SessionID, domain.ApprovalID, bool) error {
	return nil
}
func (s *scripted) Events() <-chan protocol.AdapterEvent { return s.events }
func (*scripted) Close(context.Context) error            { return nil }

func (s *scripted) say(sid domain.SessionID, kind, text string) {
	s.events <- protocol.AdapterEvent{SessionID: sid, Kind: kind, Text: text, Part: "1"}
}

func scriptedDevice(t *testing.T, ctx context.Context) (*Daemon, *stopHub, *scripted) {
	t.Helper()
	s := &scripted{events: make(chan protocol.AdapterEvent, 256)}
	d, hub := connectStandIn(t, ctx, "exit 1", func(d *Daemon) { d.cfg.Adapters[domain.HarnessFake] = s })
	if err := d.WaitConnected(ctx); err != nil {
		t.Fatal(err)
	}
	return d, hub, s
}

// kept is what the journal of a device has of a conversation.
func kept(t *testing.T, j *Journal, sid domain.SessionID) (types []string, text string) {
	t.Helper()
	all, err := j.ListUnackedEvents(context.WithoutCancel(t.Context()), 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, ev := range all {
		if ev.SessionID != string(sid) {
			continue
		}
		types = append(types, ev.EventType)
		if ev.EventType == protocol.EventAssistantDelta {
			var said struct{ Text string }
			_ = json.Unmarshal([]byte(ev.Payload), &said)
			text += said.Text
		}
	}
	return types, text
}

// At the end of a turn Git looks through the changes, for up to ten seconds. The other
// conversations of the same executor go on meanwhile, and its own keeps its order.
func TestOneConversationSettlesWhileAnotherGoesOn(t *testing.T) {
	t.Parallel()
	d, hub, s := scriptedDevice(t, t.Context())
	repo, _ := repository(t)
	if err := d.changesBegin(t.Context(), "ses_a", repo); err != nil {
		t.Fatal(err)
	}
	index := d.turnIndex("ses_a") // Git waits here until somebody writes
	if err := os.Remove(index); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(index, 0o600); err != nil {
		t.Fatal(err)
	}
	began := time.Now()
	s.say("ses_a", "delta", "好")
	s.say("ses_a", "delta", "了")
	s.say("ses_a", "completed", "")
	s.say("ses_a", "activity", "还有")
	s.say("ses_a", "compacted", "")
	for i := range 20 {
		s.say("ses_b", "tool_started", fmt.Sprint(i))
	}
	for range 20 {
		hub.event(protocol.EventToolStarted)
	}
	if took := time.Since(began); took > 3*time.Second {
		t.Fatalf("the other conversation waited %s", took)
	}
	if types, text := kept(t, d.journal, "ses_a"); slices.Contains(types, protocol.EventSessionCompleted) || text != "好了" {
		t.Fatalf("the first conversation did not wait for Git: %v %q", types, text)
	}
	git, err := os.OpenFile(index, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	_ = os.Remove(index) // whatever Git does next does not wait again
	_ = git.Close()
	hub.event(protocol.EventContextCompacted)
	if types, _ := kept(t, d.journal, "ses_a"); !strings.HasSuffix(strings.Join(types, " "), "assistant.delta session.completed session.activity context.compacted") {
		t.Fatalf("out of order: %v", types)
	}
}

func TestReplyInSmallPiecesIsFewEvents(t *testing.T) {
	t.Parallel()
	d, hub, s := scriptedDevice(t, t.Context())
	want := ""
	for i := range 100 {
		piece := fmt.Sprintf("%d,", i)
		want += piece
		s.say("ses", "delta", piece)
		time.Sleep(2 * time.Millisecond)
	}
	s.say("ses", "message", want)
	s.say("ses", "completed", "")
	hub.event(protocol.EventSessionCompleted)
	types, text := kept(t, d.journal, "ses")
	if text != want {
		t.Fatalf("the text changed: %q", text)
	}
	if len(types) > 40 || !slices.Equal(types[len(types)-3:], []string{protocol.EventAssistantDelta, protocol.EventAssistantMessage, protocol.EventSessionCompleted}) {
		t.Fatalf("%d events: %v", len(types), types)
	}
}

// Whatever holds up what a turn tells, its executor has shown that it is alive.
func TestAnExecutorIsHeardBeforeItsTurnComes(t *testing.T) {
	t.Parallel()
	d, _, s := scriptedDevice(t, t.Context())
	d.watchdog.Track("ses_b", time.Nanosecond)
	d.eventMu.Lock()
	defer d.eventMu.Unlock()
	s.say("ses_a", "delta", "a")
	s.say("ses_b", "delta", "b")
	soon(t, "the second conversation is taken for silent", func() bool { return len(d.watchdog.PollExpired()) == 0 })
}

// A stop loses none of the text that was being gathered. The end of a turn that comes
// after it is none: the turn goes on when the device is back.
func TestTextIsKeptWhenTheDeviceStops(t *testing.T) {
	t.Parallel()
	for name, restart := range map[string]bool{"stopped": false, "restarted from the page": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx, stop := context.WithCancel(t.Context())
			d, hub, s := scriptedDevice(t, ctx)
			s.say("ses", "delta", "一")
			hub.event(protocol.EventAssistantDelta)
			d.mu.Lock()
			d.closed = restart
			d.mu.Unlock()
			for _, text := range []string{"二", "三"} {
				s.say("ses", "delta", text)
			}
			want := "一二三"
			if restart {
				s.say("ses", "completed", "")
				s.say("ses", "delta", "四")
				want += "四"
			}
			soon(t, "nobody took it", func() bool { return len(s.events) == 0 })
			time.Sleep(time.Millisecond) // from there to its line
			stop()
			if err := d.Close(t.Context()); err != nil {
				t.Fatal(err)
			}
			j, err := OpenJournal(t.Context(), d.cfg.NodeDir+"/journal.db")
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = j.Close() }()
			if types, text := kept(t, j, "ses"); text != want || slices.Contains(types, protocol.EventSessionCompleted) {
				t.Fatalf("kept %v %q", types, text)
			}
		})
	}
}
