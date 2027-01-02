package hub

import (
	"context"
	"encoding/json"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/feishu"
)

// Use the existing Feishu message for new passive events over the next ten
// minutes. Never replace approval or choice buttons, or fold a requested reply.
// Only identifiers are saved. A fresh read supplies what still needs attention.
const digestKey = "owner_notice_digest"

type noticeDigest struct {
	Owner   string
	Message string
	IDs     []string
	Until   time.Time
}

func currentDigest(ctx context.Context, h *Hub, cfg domain.FeishuConfig) (d noticeDigest) {
	raw, err := h.store.GetSystemState(ctx, digestKey)
	if err != nil || json.Unmarshal([]byte(raw), &d) != nil || !h.now().Before(d.Until) || d.Owner != feishuOwnerBinding(cfg) || d.Message == "" {
		return noticeDigest{}
	}
	return d
}

func (d noticeDigest) active(all map[string]notice, p *domain.NoticePreferences) (kept []notice) {
	for _, id := range d.IDs {
		if c, ok := all[id]; ok && c.known == "" && !noticeMuted(p, c.kind) {
			kept = append(kept, c)
		}
	}
	return kept
}

func (g noticeGroup) passive() bool {
	for _, c := range g.cases {
		if c.kind == "" || c.kind == noticeBatch || c.kind == noticeDone || c.kind == noticeMessage || c.approval != nil || c.choice != nil {
			return false
		}
	}
	return len(g.cases) > 0
}

func stillWanted(ctx context.Context, h *Hub, cfg domain.FeishuConfig, g noticeGroup) bool {
	for _, c := range g.cases {
		if c.kind == "" {
			continue
		}
		if !noticesOn(cfg) || noticeMuted(cfg.NoticePreferences, c.kind) || noticeQuiet(cfg.NoticePreferences, h.now()) ||
			c.state.Owner != "" && c.state.Owner != feishuOwnerBinding(cfg) {
			return false
		}
		// A previous card may have taken long enough for the owner to
		// answer on the page. The next scan will rebuild a smaller group.
		if c.approval != nil {
			var pending bool
			err := h.store.Reader().QueryRowContext(ctx, "SELECT status='pending' FROM approvals WHERE id=?", c.approval.ID).Scan(&pending)
			if err != nil || !pending || !h.now().Before(c.approval.ExpiresAt) {
				return false
			}
		}
		if c.choice != nil {
			if q, err := h.store.GetChoice(ctx, c.choice.ID); err != nil || q.State != "open" {
				return false
			}
		}
	}
	return true
}

func dispatchNotice(ctx context.Context, h *Hub, client *feishu.OpenLarkClient, cfg domain.FeishuConfig, target feishu.ReplyTarget, g noticeGroup, previous []notice) (string, error) {
	if !g.passive() {
		return sendNotice(ctx, h, client, target, g)
	}
	d := currentDigest(ctx, h, cfg)
	var err error
	if d.Message != "" && len(previous) > 0 {
		updated := noticeGroup{cases: append(previous, g.cases...)}
		patch, cancel := context.WithTimeout(ctx, 15*time.Second)
		err = client.PatchCard(patch, target, d.Message, privateNoticeCard(updated, target, client))
		cancel()
		if err == nil {
			g = updated
		} else if !turnedDown(err) {
			return "", err
		}
	} else {
		d = noticeDigest{}
	}
	if d.Message == "" || err != nil {
		d = noticeDigest{Until: h.now().Add(10 * time.Minute), Owner: feishuOwnerBinding(cfg)}
		if d.Message, err = sendNotice(ctx, h, client, target, g); err != nil {
			return "", err
		}
	}
	d.IDs = nil
	for _, c := range g.cases {
		d.IDs = append(d.IDs, c.id)
	}
	data, _ := json.Marshal(d)
	_ = h.store.SetSystemState(context.WithoutCancel(ctx), digestKey, string(data))
	return d.Message, nil
}
