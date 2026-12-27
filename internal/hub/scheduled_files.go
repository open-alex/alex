package hub

import (
	"context"
	"strings"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/store"
)

// scheduledAnswer ties a notice to the run that made its files. The original
// conversation, the run and the recipient need not have the same thread.
type scheduledAnswer struct {
	Trigger domain.TriggerID `json:"trigger"`
	Turn    domain.MessageID `json:"turn"`
	Reply   domain.MessageID `json:"reply"`
	Route   OutboxPayload    `json:"route"`
}

func outputOf(ctx context.Context, h *Hub, tr domain.Trigger, r store.TriggerRun) *scheduledAnswer {
	if r.Status != "done" || r.Reply == "" || tr.Action == domain.Remind {
		return nil
	}
	return &scheduledAnswer{Trigger: tr.ID, Turn: r.Message, Reply: r.Reply, Route: OutboxPayload{OwnerScope: feishuOwnerBinding(h.GetFeishuConfig(ctx))}}
}

// Recheck the actual instruction and its receipt, including after takeover.
// A reminder, a title or a later reply in the same conversation cannot add links.
func (f *scheduledAnswer) run(ctx context.Context, h *Hub) (it store.MissionMailboxItem, text string, ok bool) {
	d, _, err := h.store.TurnFor(ctx, takenOverAs(ctx, h, f.Turn))
	it = d.Item
	if err != nil || it.Firing == nil || it.Firing.Trigger != f.Trigger || it.Firing.Message != f.Turn || it.Others ||
		it.Status != "done" || it.ReplyID != f.Reply || d.State != "done" {
		return it, "", false
	}
	th, err := h.store.GetThread(ctx, it.ThreadID)
	if err != nil || !h.localProfileAllowed(ctx, th) {
		return it, "", false
	}
	err = h.store.Reader().QueryRowContext(ctx, `SELECT content FROM messages WHERE id=? AND thread_id=? AND session_id=? AND sender_type='assistant' AND recalled=0 AND unfinished=0`, f.Reply, it.ThreadID, it.SessionID).Scan(&text)
	return it, text, err == nil && strings.TrimSpace(text) != ""
}

// A queued file can outlive a change of Feishu account or reporting settings.
// Only the current owner's verified private route may take delivery.
func (f *scheduledAnswer) allowed(ctx context.Context, h *Hub) bool {
	p := f.Route
	cfg := h.GetFeishuConfig(ctx)
	if p.ChatType != "p2p" || p.BotScope != "" || p.OwnerScope == "" || p.OwnerScope != feishuOwnerBinding(cfg) {
		return false
	}
	tr, err := h.store.GetTrigger(ctx, f.Trigger)
	if err != nil || tr.Action == domain.Remind || tr.Report != entryFeishu && tr.Report != domain.ReportBack {
		return false
	}
	if tr.Thread != "" {
		th, err := h.store.GetThread(ctx, tr.Thread)
		if err != nil || !h.localProfileAllowed(ctx, th) {
			return false
		}
	}
	if tr.AskedIn != "" {
		entry, account, err := h.store.OwnerWordSource(ctx, tr.AskedIn)
		if err != nil || entry == "" || entry == entryFeishu && account != p.OwnerScope {
			return false
		}
		if tr.Report == domain.ReportBack && entry != entryFeishu && !noticesOn(cfg) {
			return false
		}
	}
	if tr.Report == entryFeishu && !noticesOn(cfg) {
		return false
	}
	if p.ChatID == "open_id:"+cfg.OwnerOpenID && p.ReplyTo == "" {
		return true
	}
	route, ok := privateRoute(ctx, h, tr.Thread)
	return ok && route.OwnerScope == p.OwnerScope && route.ChatID == p.ChatID && route.BotScope == "" && p.ReplyTo != ""
}
