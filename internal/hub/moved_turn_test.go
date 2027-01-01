package hub

import (
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/store"
)

// hasMoved has the executor go on at another device with what the owner said on the home
// page, and returns the turn there and the sentence.
func hasMoved(t *testing.T, desk bool) (h *Hub, far *stopDevice, next protocol.DispatchCommandParams, said *timelineRow) {
	t.Helper()
	h, mac := ownerDesk(t)
	if err := h.store.DeleteNode(t.Context(), "nod_test"); err != nil {
		t.Fatal(err)
	}
	far = newStopDevice(t, h, "far", func(d *stopDevice, _ *domain.Node) { d.dirs = []string{"/work/todo-cli"} })
	onRecord(t, h, map[*stopDevice][]protocol.RepositoryIdentity{far: {checkout("/work/todo-cli", "")}})
	if _, err := h.UpdateRuntimeConfig(t.Context(), domain.RuntimeConfig{DefaultNode: "mac"}); err != nil {
		t.Fatal(err)
	}
	if desk {
		if w := webCall(t, h, "PUT", "/api/v1/desk", map[string]any{"on": true}, viaLocal); w.Code != 200 {
			t.Fatal(w.Body)
		}
	}
	w := webCall(t, h, "POST", "/api/v1/intake/send", map[string]any{"prompt": "todo-cli 补归项目", "tier": "workhorse", "external_msg_id": "web_moves"}, viaDomain)
	if w.Code != 200 {
		t.Fatal(w.Body)
	}
	first := mac.dispatched(1)
	said = timelineOf(t, h, "").Rows[0]
	goesTo(t, h, first, "todo-cli")
	mac.ran(first, "已换到 far 接着做。")
	next = far.dispatched(1)
	far.opens(next)
	return h, far, next, said
}

// The device that goes on is asked with the same words once more. The home page knows
// only the ones the owner said, and stopped at the first device's last line.
func TestHomeFollowsATurnToTheOtherDevice(t *testing.T) {
	for name, desk := range map[string]bool{"desk": true, "no desk": false} {
		t.Run(name, func(t *testing.T) {
			h, far, next, said := hasMoved(t, desk)
			far.says(next, "at 1", "先看两个项目。")
			far.event(next.SessionID, protocol.EventAssistantMessage, ending(next, map[string]any{"text": "先看两个项目。", "goes_on": true, "unfinished": true}))
			rows := timelineOf(t, h, "").Rows
			if len(rows) != 1 || rows[0].ID != said.ID || rows[0].State != "running" {
				t.Fatalf("while it goes on: %s", reads(rows))
			}
			// The page takes what it shows of a turn by the same number.
			window := func() store.ThreadWindow {
				snap, err := h.store.ThreadSnapshot(t.Context(), next.ThreadID, 100, "")
				if err != nil {
					t.Fatal(err)
				}
				return snap.Window
			}
			waitForCondition(t, 5*time.Second, func() bool { return len(window().ReplyInputs) == 2 }, "both devices' words")
			if w := window(); w.CurrentInput != said.Turn {
				t.Fatalf("at work on %q, want %q", w.CurrentInput, said.Turn)
			}
			for reply, input := range window().ReplyInputs {
				if input != said.Turn {
					t.Fatalf("%s answers %q, want %q", reply, input, said.Turn)
				}
			}
			if desk {
				events, err := h.store.DeskEvents(t.Context(), store.DeskOpen)
				if err != nil || len(events) != 1 {
					t.Fatal(events, err)
				}
				if _, why := calls(t, h, next, protocol.DeskSettleTool, map[string]any{"items": []map[string]any{{"event_id": events[0].ID, "as": "done"}}}); why != "" {
					t.Fatal(why)
				}
			}
			far.ran(next, "归好了。")
			waitForCondition(t, 5*time.Second, func() bool { return h.AtRest(t.Context(), next.ThreadID) }, "the turn to be over")
			rows = timelineOf(t, h, "").Rows
			if len(rows) != 2 || rows[0].State != "done" || rows[1].Text != "归好了。" || rows[1].Turn != said.Turn {
				t.Fatalf("once it is done: %s", reads(rows))
			}
		})
	}
}

func TestHomeCanPutAwayAMovedTurnThatFailed(t *testing.T) {
	h, far, next, said := hasMoved(t, false)
	far.event(next.SessionID, protocol.EventSessionError, ending(next, map[string]any{"error_class": "protocol_error", "message": "boom"}))
	waitForCondition(t, 5*time.Second, func() bool { return h.AtRest(t.Context(), next.ThreadID) }, "the turn to be over")
	rows := timelineOf(t, h, "").Rows
	if len(rows) != 2 || rows[1].Kind != "failed" || rows[1].Turn != said.Turn || rows[1].Open == "" {
		t.Fatalf("%s: %+v", reads(rows), rows[len(rows)-1])
	}
	if w := webCall(t, h, "POST", "/api/v1/progress/seen", map[string]any{"message_id": rows[1].Open}, viaDomain); w.Code != 200 {
		t.Fatal(w.Body)
	}
	if rows = timelineOf(t, h, "").Rows; rows[1].Open != "" {
		t.Fatal("it cannot be put away")
	}
}

// One sentence is one thing in the inbox, wherever it is worked on, and a turn that works
// on it there leaves the desk free like any other.
func TestInboxHasAMovedSentenceOnce(t *testing.T) {
	h, far, next, _ := hasMoved(t, true)
	events, err := h.store.DeskEvents(t.Context(), store.DeskOpen)
	if err != nil || len(events) != 1 || events[0].Kind != store.DeskSaid || events[0].Turn != next.CommandID {
		t.Fatalf("%+v %v", events, err)
	}
	if !strings.Contains(next.LedgerBlock, events[0].ID) {
		t.Fatalf("the other device is not told of it:\n%s", next.LedgerBlock)
	}
	if err := leaveForWork(t.Context(), h, next.ThreadID, next.SessionID, next.CommandID, true); err != nil {
		t.Fatal(err)
	}
	if isDesk(t.Context(), h, next.ThreadID) {
		t.Fatal("long work still keeps the desk")
	}
	far.ran(next, "归好了。")
	waitForCondition(t, 5*time.Second, func() bool { return h.AtRest(t.Context(), next.ThreadID) }, "the turn to be over")
	deskTurnsOver(t.Context(), h, next.ThreadID)
	if events, err = h.store.DeskEvents(t.Context(), store.DeskOpen); err != nil || len(events) != 0 {
		t.Fatalf("the next one is asked to do it again: %+v %v", events, err)
	}
}
