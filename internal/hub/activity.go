package hub

import (
	"encoding/json"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"
)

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
	text, now := askedAgain(ev), h.now()
	h.mu.Lock()
	defer h.mu.Unlock()
	if text != "" {
		var p struct{ Text string }
		_ = json.Unmarshal(ev.Payload, &p)
		w, waits := h.askedAgain[ev.SessionID]
		if !waits {
			w.since = now
		}
		w.text, w.times = text, p.Text
		h.askedAgain[ev.SessionID] = w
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
	return h.askedAgain[sess.ID].text
}
