package hub

import (
	"context"
	"encoding/json"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"
)

// takeNote shows what an executor is at right now. Nothing of it is kept, but
// what a turn had to begin without.
func takeNote(ctx context.Context, h *Hub, ev protocol.NodeEventParams, th domain.Thread, sess domain.Session, payload map[string]any) {
	var p struct {
		ID   string `json:"id"`
		Kind string `json:"kind"`
		Text string `json:"text"`
	}
	_ = json.Unmarshal(ev.Payload, &p)
	switch p.Kind {
	case protocol.ActivityRetry:
		p.Text = say.T("模型没有回应，正在重试（第 %s 次）", p.Text)
	case protocol.ActivityUnfetched:
		_, _ = h.store.AppendMessage(ctx, domain.Message{ChatID: th.ChatID, ThreadID: th.ID, SessionID: sess.ID, SenderType: "system", SenderID: "hub", Direction: "internal",
			Content: say.T("之前的附件 %s 没有取到，这一轮没有带。用得上的话请重新发一次。", p.Text)})
		h.bus.Publish("thread.updated", map[string]any{"thread_id": th.ID})
		return
	}
	payload["activity_id"], payload["activity_kind"], payload["text"] = p.ID, p.Kind, p.Text
	if h.feishuLive != nil {
		h.feishuLive.OnActivityNote(th.ID, sess.ID, p.Kind, p.Text)
	}
}
