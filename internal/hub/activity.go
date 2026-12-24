package hub

import (
	"encoding/json"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"
)

// takeNote shows what an executor is at right now. Nothing of it is kept.
func takeNote(h *Hub, ev protocol.NodeEventParams, th domain.Thread, sess domain.Session, payload map[string]any) {
	var p struct {
		ID   string `json:"id"`
		Kind string `json:"kind"`
		Text string `json:"text"`
	}
	_ = json.Unmarshal(ev.Payload, &p)
	if p.Kind == protocol.ActivityRetry {
		p.Text = say.T("模型没有回应，正在重试（第 %s 次）", p.Text)
	}
	payload["activity_id"], payload["activity_kind"], payload["text"] = p.ID, p.Kind, p.Text
	if h.feishuLive != nil {
		h.feishuLive.OnActivityNote(th.ID, sess.ID, p.Kind, p.Text)
	}
}
