package hub

import (
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

// A device may come back with fewer records than Alex has of it, for instance when
// its disk was put back to an earlier day.
func TestOlderRecordsOfADeviceUndoNothing(t *testing.T) {
	h := newTestHub(t)
	mac := newStopDevice(t, h, "mac")
	// back signs in with records up to seq, and sends again those the Hub asks for.
	back := func(seq int64, records ...func()) {
		t.Helper()
		mac.drop()
		mac.seq = seq
		mac.connect()
		mac.seq = mac.from
		for _, record := range records[mac.from:] {
			record()
		}
		mac.heartbeat()
	}

	done := chat(t, h, "整理目录", nil)
	cmd := mac.dispatched(1)
	began := func() {
		mac.emit(cmd.SessionID, protocol.EventSessionStarted, ending(cmd, map[string]any{"cli_session_ref": "ref-1"}))
	}
	began()
	mac.event(cmd.SessionID, protocol.EventAssistantMessage, ending(cmd, map[string]any{"text": "整理好了"}))
	mac.event(cmd.SessionID, protocol.EventSessionCompleted, ending(cmd, map[string]any{}))
	said := openThread(t, h, done.ThreadID).said()
	back(1, began)
	for end := time.Now().Add(700 * time.Millisecond); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		if now := openThread(t, h, done.ThreadID).Session.Status; now != domain.SessionCompleted {
			t.Fatalf("a finished conversation is %s again", now)
		}
	}
	if now := openThread(t, h, done.ThreadID).said(); now != said {
		t.Errorf("something was added to a finished conversation:\n%s", now)
	}

	// Its next record has a number Alex has seen before.
	next := chat(t, h, "再看一遍", map[string]string{"thread_id": string(done.ThreadID)})
	cmd = mac.dispatched(2)
	mac.event(cmd.SessionID, protocol.EventAssistantMessage, ending(cmd, map[string]any{"text": "没有问题"}))
	mac.event(cmd.SessionID, protocol.EventSessionCompleted, ending(cmd, map[string]any{}))
	waitForCondition(t, 3*time.Second, func() bool { return strings.Contains(openThread(t, h, next.ThreadID).said(), "没有问题") }, "the answer after that")
}

// The power goes in the middle of a turn, and takes the last record along.
func TestATurnTheDeviceLostWithItsLastRecordsEnds(t *testing.T) {
	h := newTestHub(t)
	mac := newStopDevice(t, h, "mac")
	job := chat(t, h, "跑一遍测试", nil)
	cmd := mac.dispatched(1)
	mac.event(cmd.SessionID, protocol.EventSessionStarted, ending(cmd, map[string]any{"cli_session_ref": "ref-1"}))
	mac.event(cmd.SessionID, protocol.EventAssistantMessage, ending(cmd, map[string]any{"text": "正在跑"}))
	mac.drop()
	mac.seq = 1
	mac.connect() // the Hub had confirmed what is left, so nothing is sent again
	mac.heartbeat()
	waitForCondition(t, 5*time.Second, func() bool {
		return openThread(t, h, job.ThreadID).Session.Status != domain.SessionRunning
	}, "the end of a turn nobody runs any more")
}
