package hub

import (
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/store"
)

// An answer is saved before its turn is marked finished. Whoever opens the
// conversation in between may still see it at work, never finished without the
// answer: the page has nothing left to wait for and would stay like that.
// The long conversation makes reading it take as long as finishing does.
func TestAFinishedConversationShowsItsAnswer(t *testing.T) {
	h, ctx := newTestHub(t), t.Context()
	ag, _, err := h.EnsureDefaults(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := h.store.UpsertNode(ctx, domain.Node{ID: "nod_detail", Name: "detail", Status: domain.NodeOnline}); err != nil {
		t.Fatal(err)
	}
	th, err := h.store.CreateThread(ctx, domain.Thread{AgentID: ag.ID, Title: "端口"}, store.ByOwner)
	if err != nil {
		t.Fatal(err)
	}
	add := func(sid domain.SessionID, text string) error {
		_, err := h.store.AppendMessage(ctx, domain.Message{ThreadID: th.ID, SessionID: sid, SenderType: "assistant", SenderID: "codex", Direction: "outbound", Content: text})
		return err
	}
	for range 60 {
		if err := add("", strings.Repeat("长回答", 10_000)); err != nil {
			t.Fatal(err)
		}
	}
	for i := range 40 {
		sess, err := h.store.CreateSession(ctx, domain.Session{ThreadID: th.ID, NodeID: "nod_detail", Harness: domain.HarnessCodex, Status: domain.SessionRunning})
		if err != nil {
			t.Fatal(err)
		}
		done := make(chan error, 1)
		go func() {
			time.Sleep(time.Duration(i) * 200 * time.Microsecond) // finish at another point of the reading each time
			err := add(sess.ID, "用 8080")
			if err == nil {
				err = h.store.UpdateSessionStatus(ctx, sess.ID, domain.SessionCompleted, "", "", "")
			}
			done <- err
		}()
		v := openThread(t, h, th.ID)
		for limit := time.Now().Add(30 * time.Second); v.Session.Status != domain.SessionCompleted && time.Now().Before(limit); {
			v = openThread(t, h, th.ID)
		}
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		if last := v.Messages[len(v.Messages)-1]; last.SessionID != sess.ID {
			t.Fatal("finished, and the answer is not there")
		}
	}
}
