package store

import (
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
)

// RFC3339Nano uses variable precision. In ordinary string order, .12Z
// appears after .123Z and a whole second appears after both.
func TestThreadChronologyWithinOneSecond(t *testing.T) {
	s, _ := openTestStore(t)
	ctx := t.Context()
	base := time.Date(2026, 12, 20, 7, 0, 0, 0, time.UTC)
	for i, offset := range []time.Duration{0, 120 * time.Millisecond, 123 * time.Millisecond, 123 * time.Millisecond} {
		id := string(rune('a' + i))
		at := base.Add(offset)
		sess, e := s.CreateSession(ctx, domain.Session{ID: domain.SessionID("ses_" + id), ThreadID: "thread", NodeID: "node", CreatedAt: at, UpdatedAt: at})
		if e != nil {
			t.Fatal(e)
		}
		if _, e = s.AppendMessage(ctx, domain.Message{ThreadID: "thread", SessionID: sess.ID, ChatID: "chat", Content: id, CreatedAt: at}); e != nil {
			t.Fatal(e)
		}
		if _, e = s.UpsertToolRun(ctx, domain.ToolRun{ID: id, ThreadID: "thread", SessionID: sess.ID, StartedAt: at}); e != nil {
			t.Fatal(e)
		}
	}
	got, e := s.GetLatestSessionByThread(ctx, "thread")
	if e != nil || got.ID != "ses_d" {
		t.Errorf("wrong session %q %v", got.ID, e)
	}
	msgs, e := s.ListMessages(ctx, "thread", 4)
	if e != nil || len(msgs) != 4 {
		t.Fatal(e, len(msgs))
	}
	if got := msgs[0].Content + msgs[1].Content + msgs[2].Content + msgs[3].Content; got != "abcd" {
		t.Errorf("message order %s", got)
	}
	calls, e := s.ListToolRunsByThread(ctx, "thread", 3)
	if e != nil || len(calls) != 3 {
		t.Fatal(e, len(calls))
	}
	if got := calls[0].ID + calls[1].ID + calls[2].ID; got != "bcd" {
		t.Errorf("tool order %s", got)
	}
}
