package e2e

import (
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/hub"
)

// Two real devices. The conversation starts on one and moves to the other
// before the owner stops it.
func TestStopFollowsTheConversationToItsDevice(t *testing.T) {
	sb := NewSandbox(t, 2, false)
	send := func(node, prompt string, tid domain.ThreadID) hub.SendResult {
		t.Helper()
		r, err := sb.Hub.Send(sb.Ctx, hub.SendRequest{NodeName: node, Harness: domain.HarnessFake, ThreadID: tid, Prompt: prompt})
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	first := send("host-a", "先在这台看看", "")
	sb.WaitThreadStatus(first.ThreadID, "completed")
	long := send("devbox", "[FAKE:SLOW] 整理日志", first.ThreadID)
	for limit := time.Now().Add(20 * time.Second); ; time.Sleep(10 * time.Millisecond) { // a stop before its executor begins says so
		if now, err := sb.Store.GetSession(sb.Ctx, long.SessionID); err == nil && now.CLISessionRef != "" {
			break
		} else if time.Now().After(limit) {
			t.Fatalf("never began: %+v %v", now, err)
		}
	}
	began := time.Now()
	note, err := sb.Hub.InterruptThread(sb.Ctx, first.ThreadID, "test")
	if err != nil || !strings.Contains(note, "停止") {
		t.Fatalf("%q %v", note, err)
	}
	// Words said while it is still stopping are kept, and open the next turn
	// once it has stopped.
	next := send("devbox", "换个做法", first.ThreadID)
	if took := time.Since(began); took > 5*time.Second || next.Steered {
		t.Fatalf("after %s: %+v", took, next)
	}
	sb.WaitThreadStatus(first.ThreadID, "completed")
	last, err := sb.Store.GetLatestSessionByThread(sb.Ctx, first.ThreadID)
	if err != nil || last.ID != long.SessionID {
		t.Errorf("a new session took over: %+v, want %s (%v)", last, long.SessionID, err)
	}
	// The stop may get there before the executor has begun, and says so then.
	msgs, err := sb.Store.ListMessages(sb.Ctx, first.ThreadID, 20)
	if err != nil || len(msgs) != 7 || !strings.HasPrefix(msgs[3].Content, "已换新会话，原因是换了设备。") || !strings.HasPrefix(msgs[4].Content, "已停止") || !strings.Contains(msgs[6].Content, "换个做法") {
		t.Fatalf("%+v %v", msgs, err)
	}
}
