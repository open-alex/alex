package hub

import (
	"context"
	"encoding/json"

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
		sign := store.Sign{At: h.now().UTC(), Kind: protocol.ActivityThinking}
		if p.Text = askedAgain(ev); p.Text != "" {
			sign.Kind, sign.Text = p.Kind, p.Text
			if last, err := h.store.LastSign(ctx, th.ID, sess.ID); err == nil && !last.At.IsZero() {
				sign.At = last.At // asking once more is no sign of the model
			}
		}
		_ = h.store.NoteSign(ctx, sess.ID, sign)
	case protocol.ActivityBackground:
		p.Text = say.T("在等后台的「%s」跑完", p.Text)
		_ = h.store.NoteSign(ctx, sess.ID, store.Sign{At: h.now().UTC(), Kind: p.Kind, Text: p.Text})
	case protocol.ActivityThinking:
		_ = h.store.NoteSign(ctx, sess.ID, store.Sign{At: h.now().UTC(), Kind: p.Kind})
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

// askedAgain is what the owner reads while the model does not answer, and nothing
// if ev is anything else.
func askedAgain(ev protocol.NodeEventParams) string {
	var p struct{ ID, Kind, Text string }
	if ev.EventType != protocol.EventActivityNote || json.Unmarshal(ev.Payload, &p) != nil || p.Kind != protocol.ActivityRetry || p.Text == "0" {
		return ""
	}
	switch p.ID {
	case protocol.RetryLimit:
		return say.T("模型那边限流了，正在重试（第 %s 次）", p.Text)
	case protocol.RetryLink:
		return say.T("和模型的连接断了，正在重连（第 %s 次）", p.Text)
	}
	return say.T("模型没有回应，正在重试（第 %s 次）", p.Text)
}

// noteAskedAgain is for a page opened in the middle of it. Whatever else a turn does
// shows that the model was heard.
func noteAskedAgain(h *Hub, ev protocol.NodeEventParams) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if text := askedAgain(ev); text != "" {
		h.askedAgain[ev.SessionID] = text
	} else {
		delete(h.askedAgain, ev.SessionID)
	}
}

func askingAgain(h *Hub, sess *domain.Session) string {
	if sess == nil || sess.Status != domain.SessionRunning {
		return ""
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.askedAgain[sess.ID]
}
