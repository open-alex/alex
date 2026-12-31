package hub

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/feishu"
)

// The outbox worker read the pending list just before the device came back.
// After the Hub has recorded why it stopped this turn, replay that exact read.
// The owner's private card must give the same reason as the domain page.
func TestFeishuRestartDoesNotReplaceTheReasonWithAnOldRead(t *testing.T) {
	for _, show := range []bool{true, false} {
		t.Run(map[bool]string{true: "card", false: "reply"}[show], func(t *testing.T) {
			ctx := t.Context()
			h, mac, mock, _ := ownerPhone(t)
			inSettings(t, h, "auto")
			showProcess(t, h, show)
			tellFeishu(t, h, "om_first", "整理本周的巡检记录")
			cmd := mac.dispatched(1)
			waitForCondition(t, 3*time.Second, func() bool {
				return keepsMark(t, h, "om_first") && (!show || keepsCard(t, h, "om_first"))
			}, "the owner to see the work")
			var row domain.OutboxEntry
			var p OutboxPayload
			rows, err := h.store.ListOutbox(ctx, "pending")
			if err != nil {
				t.Fatal(err)
			}
			for _, r := range rows {
				if r.IdempotencyKey == "feishu-reply-om_first" {
					row = r
					if err := json.Unmarshal([]byte(r.PayloadJSON), &p); err != nil {
						t.Fatal(err)
					}
				}
			}
			if p.Shown.Turn == "" || p.Text != "" {
				t.Fatal("expected a pending private reply")
			}
			h = cutThere(t, h, mac, cmd, true, func(h *Hub) {
				if w := webCall(t, h, "PUT", "/api/v1/settings/instructions", map[string]any{"revision": 0, "markdown": "先给三条要点", "on": true}, nil); w.Code != 200 {
					t.Fatal(w.Code, w.Body)
				}
			})
			const reason = "和它开始时对不上了，所以没有自动接着做"
			waitForCondition(t, 3*time.Second, func() bool {
				told, _ := readRow(ctx, h, row.ID)
				return told && h.AtRest(ctx, cmd.ThreadID)
			}, "the device to report its interrupted turn")
			has(t, openThread(t, h, cmd.ThreadID).said(), reason)
			// A card being reopened while the device reports the interruption
			// can miss the live terminal event. The saved turn must suffice.
			recovered, state := howItEnded(ctx, h, domain.Message{ID: p.Shown.Turn, ThreadID: cmd.ThreadID})
			if state != feishu.TurnStateFailed || !strings.Contains(recovered, reason) {
				t.Errorf("reconstructed a different outcome: %s %q", state, recovered)
			}
			if err := takeUpReply(ctx, h, row, p); err != nil {
				t.Fatal(err)
			}
			if _, err := h.DrainOutboxOnce(ctx); err != nil {
				t.Fatal(err)
			}
			if got := mock.under("om_first"); !strings.Contains(got, reason) || cardsUnder(mock, "om_first") != 1 {
				t.Fatalf("expected one reply with the recorded reason, got %q", got)
			}
			mac.noMore(1)
		})
	}
}
