package hub

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

// A device can reconnect while the old connection is settling its pending
// work. No heartbeat will rescue this test. The first register must suffice.
func TestAnImmediateReconnectKeepsFollowupsBehindAnApproval(t *testing.T) {
	h := newTestHub(t)
	mac := newStopDevice(t, h, "mac")
	res := chat(t, h, "整理值班手册", map[string]string{"harness": "cc"})
	first := mac.dispatched(1)
	mac.event(first.SessionID, protocol.EventSessionStarted, map[string]any{"command_id": first.CommandID, "cli_session_ref": "cli-1"})
	mac.event(first.SessionID, protocol.EventToolStarted, map[string]any{"command_id": first.CommandID, "id": "npm install", "kind": "command", "tool": "Bash", "target": "npm install", "status": "running"})
	mac.event(first.SessionID, protocol.EventApprovalRequested, map[string]any{"command_id": first.CommandID, "approval_id": "apr_wait", "kind": "tool_permission", "payload": `{"tool":"Bash","args":{"command":"npm install"}}`})
	tell(t, h, res.ThreadID, "改用 pnpm", nil)
	done := t.Context().Done()
	h.nodes.mu.RLock()
	old, reconcile := h.nodes.onNodeChange, h.nodes.onReconcile
	h.nodes.mu.RUnlock()
	entered, release, back := make(chan struct{}), make(chan struct{}), make(chan struct{})
	var firstDrop, firstReturn sync.Once
	h.nodes.SetOnNodeChange(func(ctx context.Context, id domain.NodeID, online bool) {
		if id == mac.id && !online {
			firstDrop.Do(func() {
				close(entered)
				select {
				case <-release:
				case <-done:
				}
			})
		}
		old(ctx, id, online)
	})
	h.nodes.SetOnReconcile(func(ctx context.Context, id domain.NodeID, live []domain.SessionID) {
		reconcile(ctx, id, live)
		if id == mac.id {
			firstReturn.Do(func() { close(back) })
		}
	})
	mac.drop()
	select {
	case <-entered:
	case <-time.After(4 * time.Second):
		t.Fatal("device was not disconnected")
	}
	// Let the second socket register before the first has saved its recovery
	// set if it can. The new register must wait for that save.
	go func() {
		select {
		case <-back:
		case <-time.After(350 * time.Millisecond):
		}
		close(release)
	}()
	mac.connect()
	next := mac.dispatched(2)
	if next.UserPrompt != "改用 pnpm" || next.SessionID != first.SessionID || next.ResumeRef != "cli-1" {
		t.Fatalf("%+v", next)
	}
	wantWaiting(t, h, res.ThreadID, "", "")
	mac.done(next)
	mac.noMore(2)
}
