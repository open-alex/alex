package hub

import (
	"context"
	"encoding/json"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"
	"github.com/open-alex/alex/internal/store"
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
		switch p.ID {
		case protocol.RetryLimit:
			p.Text = say.T("模型那边限流了，正在重试（第 %s 次）", p.Text)
		case protocol.RetryLink:
			p.Text = say.T("和模型的连接断了，正在重连（第 %s 次）", p.Text)
		default:
			p.Text = say.T("模型没有回应，正在重试（第 %s 次）", p.Text)
		}
		noteSign(ctx, h, sess.ID, p.Kind, p.Text)
	case protocol.ActivityBackground:
		p.Text = say.T("在等后台的「%s」跑完", p.Text)
		noteSign(ctx, h, sess.ID, p.Kind, p.Text)
	case protocol.ActivityThinking:
		noteSign(ctx, h, sess.ID, p.Kind, "")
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

// noteSign keeps what a page opened now has to know of a turn: what it is at, and
// since when nothing has come.
func noteSign(ctx context.Context, h *Hub, sid domain.SessionID, kind, text string) {
	_ = h.store.NoteSign(ctx, sid, store.Sign{At: time.Now().UTC(), Kind: kind, Text: text})
}
