package node

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

// slowEar is an executor that takes its time to say whether it heard.
type slowEar struct {
	protocol.HarnessAdapter
	files  chan []protocol.StagedAttachment
	asked  chan string
	answer chan error
}

func (e slowEar) Steer(_ context.Context, _ domain.SessionID, words string, files ...protocol.StagedAttachment) error {
	e.files <- files
	e.asked <- words
	return <-e.answer
}

func listening(t *testing.T) (*stopHub, slowEar) {
	t.Helper()
	d, hub := connectStandIn(t, t.Context(), `echo '{"type":"system","subtype":"init","session_id":"native"}'; sleep 60`)
	d.mu.Lock()
	ear := slowEar{d.cfg.Adapters[domain.HarnessCC], make(chan []protocol.StagedAttachment, 4), make(chan string, 4), make(chan error)}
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

// Words about a picture are only said together with it.
func TestWordsBringTheirFiles(t *testing.T) {
	t.Parallel()
	files := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/ast_here") {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte("周一 甲"))
	}))
	defer files.Close()
	d, hub := connectStandIn(t, t.Context(), `echo '{"type":"system","subtype":"init","session_id":"native"}'; sleep 60`)
	hub.say("cmd_running")
	hub.event(protocol.EventSessionStarted)
	ear := slowEar{nil, make(chan []protocol.StagedAttachment, 4), make(chan string, 4), make(chan error, 1)}
	d.mu.Lock() // the other one has a lock of its own
	from := &Daemon{cfg: d.cfg, access: maps.Clone(d.access)}
	d.mu.Unlock()
	from.cfg.HubWSURL = "ws" + strings.TrimPrefix(files.URL, "http")
	say := func(id string) error {
		return from.steer(t.Context(), ear, protocol.SteerTurnParams{SessionID: "ses", Prompt: "照这份改", Attachments: []protocol.AttachmentRef{{ID: id, Name: "值班表.txt", ContentType: "text/plain"}}})
	}
	if err := say("ast_gone"); !errors.Is(err, errNoFiles) || len(ear.asked) != 0 {
		t.Fatalf("said without its file: %v", err)
	}
	ear.answer <- nil
	if err := say("ast_here"); err != nil {
		t.Fatal(err)
	}
	got := <-ear.files
	if words := <-ear.asked; words != "照这份改" || len(got) != 1 {
		t.Fatalf("heard %q with %+v", words, got)
	}
	if raw, err := os.ReadFile(got[0].LocalPath); err != nil || string(raw) != "周一 甲" {
		t.Fatalf("the file holds %q (%v)", raw, err)
	}
}
